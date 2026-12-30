// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/mounts"
)

// writeAddedMarker creates the marker of the Filesystem an add committed
// when the top of its mount held none, and records that the Filesystem
// requires it. The add's row is committed first; then a second write
// transaction reads the Filesystem again, requires it to be still at the
// place the add read and to have no other volume recorded, creates the file and records the requirement, so no
// move or other write of the record runs between the check and the record.
// Whatever fails between the two transactions, the next request recovers:
// a crash before the file leaves a Filesystem that requires no marker,
// which a repeat with write_marker or writeStorageMarker gives one; a
// failed commit after the file leaves the Filesystem's own marker in
// place, which the next add, move or marker write finds and records. The
// other order could leave a marker naming an ID the record never
// committed, which every later add refuses as unknown_id until a person
// removes the file. A file that cannot be created, or a Filesystem moved
// away meanwhile, leaves the Filesystem as the add committed it, and the
// answer says why.
func (s *Service) writeAddedMarker(ctx context.Context, added FilesystemAdded, mounted mountedFolder) (FilesystemAdded, error) {
	if mounted.top.State != MarkerAbsent {
		// The judge admitted only the recorded Filesystem's own marker,
		// whose requirement the add's transaction recorded.
		added.Marker = &MarkerWrite{Path: markerPath(mounted.top.Directory), Outcome: MarkerPresent}
		return added, nil
	}

	var write MarkerWrite
	id := added.Resource.ID()
	resource, err := s.repository.UpdateStorage(ctx, StorageRef{ID: &id}, Instant(s.now()), func(current Resource, record RecordLookup) (Resource, error) {
		write = s.markAddedPlace(ctx, current, mounted, record.Filesystem)
		if write.Outcome == MarkerWriteFailed {
			return Resource{}, errMarkerNotCreated
		}

		filesystem := *current.Filesystem
		filesystem.MarkerExpected = true
		if filesystem.VolumeID == nil {
			filesystem.VolumeID = mounted.top.VolumeID
		}
		current.Filesystem = &filesystem
		return current, nil
	}, UpdateStorageOptions{})
	added.Marker = &write
	if errors.Is(err, errMarkerNotCreated) {
		return added, nil
	}
	if err != nil {
		return FilesystemAdded{}, err
	}

	added.Resource = resource
	return added, nil
}

// syncOwnMarker makes the Filesystem's own marker found at top last, its
// contents and its name, before the record is made to require it: one
// another call published and did not sync could otherwise vanish in a
// power loss and leave the record requiring a marker that is not there. A
// marker that cannot be synced is UNAVAILABLE.
func (s *Service) syncOwnMarker(ctx context.Context, top TopMarker) error {
	if err := s.markers.SyncMarker(ctx, top.Directory, top.ID); err != nil {
		return apierr.Wrap(apierr.CodeUnavailable, fmt.Sprintf("the marker %s could not be synced", markerPath(top.Directory)), nil, err)
	}

	return nil
}

// errMarkerNotCreated rolls back the transaction of an added Filesystem's
// marker that was not created.
var errMarkerNotCreated = errors.New("the added Filesystem's marker was not created")

// markAddedPlace creates the marker of the Filesystem current, read again
// after its add, at the top the add read, unless it is no longer recorded
// there.
func (s *Service) markAddedPlace(ctx context.Context, current Resource, mounted mountedFolder, named FilesystemByID) MarkerWrite {
	if current.Filesystem == nil || current.Filesystem.CurrentLocator != mounted.locator() {
		return MarkerWrite{
			Path:    markerPath(mounted.top.Directory),
			Outcome: MarkerWriteFailed,
			Err:     MarkerNotWritable(mounted.top, errors.New("the Filesystem was moved from there while it was added")),
		}
	}

	if DifferentVolumeID(current.Filesystem.VolumeID, mounted.top.VolumeID) {
		return MarkerWrite{
			Path:    markerPath(mounted.top.Directory),
			Outcome: MarkerWriteFailed,
			Err:     MarkerNotWritable(mounted.top, errors.New("another volume was recorded for the Filesystem while it was added")),
		}
	}

	return s.createMarker(ctx, *current.Filesystem, mounted.top, named)
}

// refuseMarkerOnOtherVolume is INVALID_REQUEST, naming field when it is not
// empty, where the volume at top is not the one recorded for record. A
// marker created there would make another disk the Filesystem's: the next
// add would find the marker and record that disk's volume. Only a marker
// that was on the disk before a request says that the disk replaces the
// recorded one.
func refuseMarkerOnOtherVolume(record FilesystemRecord, top TopMarker, field string) error {
	if !DifferentVolumeID(record.VolumeID, top.VolumeID) {
		return nil
	}

	var details map[string]any
	if field != "" {
		details = map[string]any{"field": field}
	}
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(
		"no marker is written at %s: the volume mounted there is %s, and the one recorded for the Filesystem %s is %s. Mount that disk; or, to use this one in its place, write the line %s alone into the file %s, then add it again at the same path",
		top.Directory, volumeName(*top.VolumeID), filesystemName(record), volumeName(*record.VolumeID), filesystemStorageID(record.ID), markerPath(top.Directory)), details)
}

// volumeName is a volume ID as a message shows it.
func volumeName(id VolumeID) string { return string(id.Kind) + " " + id.Value }

// createMarker creates the marker of record at top, exclusively, on the
// mount top was read on. A file that is there first, whatever it is, is
// never replaced: one that is the record's own marker is present, and any
// other is the refusal it would have been had it been there when top was
// read. named reads the Filesystem a found marker names, through the
// transaction the caller holds, if any.
func (s *Service) createMarker(ctx context.Context, record FilesystemRecord, top TopMarker, named FilesystemByID) MarkerWrite {
	id := filesystemStorageID(record.ID).String()
	write := MarkerWrite{Path: markerPath(top.Directory), Outcome: MarkerWritten}

	found, err := s.markers.CreateMarker(ctx, top.Directory, top.Location.Mount, id)
	switch {
	case err == nil:
		return write
	case errors.Is(err, ErrMarkerExists) && found.State == MarkerNamed && found.ID == id:
		if err := s.markers.SyncMarker(ctx, top.Directory, id); err != nil {
			write.Outcome = MarkerWriteFailed
			write.Err = MarkerNotWritable(top, err)
			return write
		}
		write.Outcome = MarkerPresent
		return write
	case errors.Is(err, ErrMarkerExists):
		write.Outcome = MarkerWriteFailed
		write.Err = foundMarkerRefusal(found, record, named)
		return write
	}

	write.Outcome = MarkerWriteFailed
	write.Err = MarkerNotWritable(top, err)
	return write
}

// foundMarkerRefusal is MARKER_CONFLICT for a file that another writer
// created at top before this call could.
func foundMarkerRefusal(found TopMarker, record FilesystemRecord, named FilesystemByID) *apierr.Error {
	if found.State != MarkerNamed {
		return markerConflict(reasonUnreadable, found, nil, nil)
	}
	_, err := markerJudge{top: found, about: &record, named: named}.own()

	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		return refusal
	}

	return MarkerNotWritable(found, ErrMarkerExists)
}

// WriteStorageMarker writes the marker of the Filesystem ref names at the
// top of its mount, in one write transaction in which the storage is
// found, its place and marker are read and judged, the file is created,
// and the Filesystem is recorded as requiring it. A Bucket is
// INVALID_REQUEST; a Filesystem of another machine is ON_OTHER_MACHINE
// before any disk is read; a place that is not the top of a mount is
// STORAGE_UNREACHABLE (not_a_mount); then the marker there decides, as for
// a move, but for a Filesystem that requires its marker and whose place
// holds none: that is STORAGE_UNREACHABLE (marker_missing) unless force.
// A known volume that is not the recorded one is INVALID_REQUEST, force or
// not, and nothing is written (refuseMarkerOnOtherVolume).
// A file that cannot be created is MARKER_CONFLICT (not_writable) and
// leaves the Filesystem as it was. The file is created before the
// transaction commits; a commit that then fails leaves the Filesystem's own
// marker in place, which the next call finds and records.
func (s *Service) WriteStorageMarker(ctx context.Context, ref StorageRef, force bool) (Resource, MarkerWrite, error) {
	var write MarkerWrite
	resource, err := s.repository.UpdateStorage(ctx, ref, Instant(s.now()), func(current Resource, record RecordLookup) (Resource, error) {
		var err error
		write, err = s.markRecordedPlace(ctx, current, record, force)
		if err != nil {
			return Resource{}, err
		}

		filesystem := *current.Filesystem
		filesystem.MarkerExpected = true
		current.Filesystem = &filesystem
		return current, nil
	}, UpdateStorageOptions{})
	if err != nil {
		return Resource{}, MarkerWrite{}, err
	}

	return resource, write, nil
}

// markRecordedPlace finds or creates current's marker at its recorded place,
// in the order WriteStorageMarker gives.
func (s *Service) markRecordedPlace(ctx context.Context, current Resource, record RecordLookup, force bool) (MarkerWrite, error) {
	if current.Filesystem == nil {
		return MarkerWrite{}, apierr.New(apierr.CodeInvalidRequest, "a Bucket has no marker; only a Filesystem does", nil)
	}
	filesystem := *current.Filesystem
	if filesystem.IsRemote() {
		return MarkerWrite{}, apierr.New(apierr.CodeInvalidRequest, "a remote or imported Filesystem has no local disk marker", nil)
	}
	if !filesystem.OnRecordMachine {
		return MarkerWrite{}, filesystemOnOtherMachine(filesystem)
	}
	if s.markers == nil {
		return MarkerWrite{}, errNoMountLookup()
	}
	directory, err := locatorDirectory(filesystem.CurrentLocator)
	if err != nil {
		return MarkerWrite{}, err
	}

	top, err := s.markers.ReadTop(ctx, directory)
	switch {
	case errors.Is(err, mounts.ErrNoLookup):
		return MarkerWrite{}, errNoMountLookup()
	case errors.Is(err, ErrDirectoryUnreachable) || err == nil && !top.Top():
		return MarkerWrite{}, placeNotAMount(filesystem)
	case errors.Is(err, ErrDirectoryNotInspected):
		return MarkerWrite{}, apierr.Wrap(apierr.CodeUnavailable, fmt.Sprintf("%s could not be opened", directory), nil, err)
	case err != nil:
		return MarkerWrite{}, errMountsUnreadable(err)
	}

	own, err := markerJudge{top: top, about: &filesystem, named: record.Filesystem}.own()
	if err != nil {
		return MarkerWrite{}, err
	}
	if own {
		if err := s.markers.SyncMarker(ctx, top.Directory, top.ID); err != nil {
			return MarkerWrite{}, MarkerNotWritable(top, err)
		}
		return MarkerWrite{Path: markerPath(top.Directory), Outcome: MarkerPresent}, nil
	}
	if filesystem.MarkerExpected && !force {
		return MarkerWrite{}, markerMissingUnreachable(top, filesystem)
	}
	if err := refuseMarkerOnOtherVolume(filesystem, top, ""); err != nil {
		return MarkerWrite{}, err
	}

	write := s.createMarker(ctx, filesystem, top, record.Filesystem)
	if write.Outcome == MarkerWriteFailed {
		return MarkerWrite{}, write.Err
	}

	return write, nil
}

// placeNotAMount is STORAGE_UNREACHABLE (not_a_mount) for a Filesystem
// whose recorded place is not the top of a mount now.
func placeNotAMount(record FilesystemRecord) error {
	return apierr.New(apierr.CodeStorageUnreachable, fmt.Sprintf("nothing is mounted at %s, where the Filesystem %s is recorded", recordedPath(record), filesystemName(record)), map[string]any{
		"storage_id": filesystemStorageID(record.ID).String(),
		"reason":     "not_a_mount",
	})
}
