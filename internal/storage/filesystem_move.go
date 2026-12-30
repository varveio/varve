// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
)

// move is changed, the storage current with the rest of its patch applied,
// with the Filesystem moved to target: the same disk, now mounted at another
// path of its machine. It runs inside the update's transaction, and the
// first check that fails decides the answer:
//
//  1. a Filesystem of another machine is ON_OTHER_MACHINE, before any disk
//     of the server's is looked at;
//  2. target is refused as add refuses it: the sealed macOS system, or
//     the boot Data volume under another spelling (refuseBootDataSpelling);
//     and it must be the top of a mount (NOT_A_MOUNT);
//  3. the Filesystem's own place is no move, and nothing more is checked;
//  4. a place where another Filesystem of the machine is recorded is
//     STORAGE_CONFLICT, whatever marker is there;
//  5. the marker at the top of the mount decides the rest: the
//     Filesystem's own, synced first, moves it and makes it require its
//     marker; any other marker or an unusable file is MARKER_CONFLICT; no
//     marker refuses a Filesystem that requires one (missing) and moves
//     any other on the caller's word;
//  6. a volume whose ID is known and is not the Filesystem's known one is
//     another disk, whatever marker is on it (otherVolume).
//
// It reads target, the mount table and the marker at target, and writes
// nothing to the disk.
func (s *Service) move(ctx context.Context, current, changed Resource, target string, record RecordLookup) (Resource, error) {
	moving := *current.Filesystem
	if moving.IsRemote() {
		return Resource{}, invalidStorageMember("filesystem.path", "is not taken by a remote or imported Filesystem")
	}
	if !moving.OnRecordMachine {
		return Resource{}, filesystemOnOtherMachine(moving)
	}

	mounted, err := s.mountedFolder(ctx, target, "filesystem.path")
	if err != nil {
		return Resource{}, err
	}
	places := filesystemPlaces{locators: record.FilesystemLocators, at: record.FilesystemAt}
	if err := s.refuseBootDataSpelling(ctx, mounted.folder, mounted.location, false, false, places); err != nil {
		return Resource{}, err
	}
	if !mounted.location.Top() {
		return Resource{}, NotAMount(mounted.folder, mounted.location)
	}
	locator := mounted.locator()
	if locator == moving.CurrentLocator {
		return changed, nil
	}
	other, found, err := record.FilesystemAt(locator)
	if err != nil {
		return Resource{}, err
	}
	if found {
		return Resource{}, placeTaken(other)
	}

	if err := s.readMountTop(ctx, &mounted); err != nil {
		return Resource{}, err
	}
	own, err := markerJudge{top: mounted.top, about: &moving, named: record.Filesystem}.own()
	if err != nil {
		return Resource{}, err
	}
	if !own && moving.MarkerExpected {
		return Resource{}, markerMissingConflict(mounted.top, moving)
	}
	if DifferentVolumeID(moving.VolumeID, mounted.top.VolumeID) {
		return Resource{}, otherVolume(moving, mounted.folder)
	}
	if own {
		if err := s.syncOwnMarker(ctx, mounted.top); err != nil {
			return Resource{}, err
		}
	}

	filesystem := *changed.Filesystem
	filesystem.DeclaredLocator = locator
	filesystem.CurrentLocator = locator
	filesystem.BootVolumeGroup = mounted.group
	filesystem.MarkerExpected = filesystem.MarkerExpected || own
	if filesystem.VolumeID == nil {
		filesystem.VolumeID = mounted.top.VolumeID
	}
	changed.Filesystem = &filesystem

	return changed, nil
}

// otherVolume is INVALID_REQUEST for a move of the Filesystem moving to
// folder, the top of a volume that is not its own. A repeat of its add, at the
// place it is recorded at, records another volume that has its marker.
func otherVolume(moving FilesystemRecord, folder string) error {
	return invalidStorageMember("filesystem.path", fmt.Sprintf("is %s, whose volume is not the one recorded for the Filesystem %s: a volume that replaces it is mounted at %s with its marker and added there again", folder, filesystemName(moving), recordedPath(moving)))
}

// placeTaken is STORAGE_CONFLICT for a move to the place where other is
// recorded.
func placeTaken(other FilesystemRecord) error {
	return apierr.New(apierr.CodeStorageConflict, fmt.Sprintf("the Filesystem %s is recorded at %s; move or remove it first", filesystemName(other), recordedPath(other)), map[string]any{
		"storage_id": filesystemStorageID(other.ID).String(),
		"slug":       optionalSlug(other.Slug),
		"field":      "filesystem.path",
	})
}
