// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storagepath"
)

// OtherMachineFilesystem is a Filesystem to add at the top of a mount of a
// machine the server does not run on. A nil member was not stated: a new
// Filesystem takes its default, and a repeat does not compare it.
type OtherMachineFilesystem struct {
	// Machine is the machine the Filesystem is on, never the record's own.
	Machine extid.Payload
	// Path is the absolute path of the top of the mount on Machine, in a form
	// storagepath.MachinePathLocators takes.
	Path string
	// BootVolumeGroup is the group read on Machine when Path is the top of a
	// Mac's boot disk. With none, a repeat keeps the recorded one.
	BootVolumeGroup *BootVolumeGroup
	// FoundMarker is the Filesystem that the marker names which the client read
	// at Path, nil when it says of none.
	FoundMarker *extid.Payload

	Slug        *string
	Description *string
	// Tags are written on the Filesystem's root; nil and empty state none.
	Tags map[string]string
	// Attributes are container attributes on the Filesystem itself; nil and empty state none.
	Attributes  map[string]AttributeValue
	LiveListing *bool
	// InventoryRetention is the new Filesystem's; nil takes RetentionTwo.
	InventoryRetention *InventoryRetention
}

// addOtherMachineFilesystemRequest refuses the NewFilesystem members that a
// Filesystem of another machine does not take, in contract order, and adds the
// Filesystem on machine.
func (s *Service) addOtherMachineFilesystemRequest(ctx context.Context, machine extid.Payload, request NewFilesystem) (FilesystemAdded, error) {
	switch {
	case request.RefreshStated:
		return FilesystemAdded{}, invalidStorageMember("refresh", "is not taken by a Filesystem of another machine, which registers nothing when it is added")
	case request.MountOnlyFalse:
		return FilesystemAdded{}, invalidStorageMember("filesystem.mount_only", "is false; a Filesystem of another machine is added by the top of its mount")
	case request.WriteMarker:
		return FilesystemAdded{}, invalidStorageMember("filesystem.write_marker", "is true; the server does not reach the disk of another machine, whose client writes the marker")
	}

	return s.AddOtherMachineFilesystem(ctx, OtherMachineFilesystem{
		Machine:            machine,
		Path:               request.Folder,
		BootVolumeGroup:    request.BootVolumeGroup,
		FoundMarker:        request.FoundMarker,
		Slug:               request.Slug,
		Description:        request.Description,
		Tags:               request.Tags,
		Attributes:         request.Attributes,
		LiveListing:        request.LiveListing,
		InventoryRetention: request.InventoryRetention,
	})
}

// AddOtherMachineFilesystem adds a Filesystem of another machine, or finds the
// one recorded there and compares the request with it, in one write transaction
// (api/v1/spec/api/addStorage.md, A Filesystem of another machine). It reads no
// disk, no mount table and no marker, and registers nothing but the new
// Filesystem's root. A Filesystem whose own marker the client found requires it
// from then on.
//
// A path outside the accepted forms is refused before the other members are
// checked. A machine the record does not hold is ErrMachineNotFound.
func (s *Service) AddOtherMachineFilesystem(ctx context.Context, request OtherMachineFilesystem) (FilesystemAdded, error) {
	current, declared, ok := storagepath.MachinePathLocators(request.Path)
	if !ok {
		return FilesystemAdded{}, invalidStorageMember("filesystem.path", `is not an absolute path as that machine spells it: /mnt/work, D:\data or \\server\share, with no component that is empty, . or .. or that Windows reserves, and no / at the end of a path that begins with one`)
	}
	if group := request.BootVolumeGroup; group != nil && (len(group.Firmlinks) > maxFirmlinks || fileuri.HasWindowsVolume(request.Path) || !ValidBootVolumeGroup(*group)) {
		return FilesystemAdded{}, invalidStorageMember("filesystem.boot_volume_group", fmt.Sprintf("is not the group of a Mac's boot disk: at most %d firmlinks in the order of machine_path, each an absolute path other than / and a path inside the Filesystem, that agree with one another", maxFirmlinks))
	}
	description, tags, err := newMetadata(request.Description, request.Tags)
	if err != nil {
		return FilesystemAdded{}, err
	}
	attributes, err := storageAttributes(request.Attributes)
	if err != nil {
		return FilesystemAdded{}, err
	}
	if request.Slug != nil {
		if err := CheckSlug(*request.Slug); err != nil {
			return FilesystemAdded{}, err
		}
	}
	if err := checkRetention(request.InventoryRetention); err != nil {
		return FilesystemAdded{}, err
	}

	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return FilesystemAdded{}, fmt.Errorf("generate filesystem ID: %w", err)
	}
	record := FilesystemRecord{
		ID:                 id,
		Slug:               request.Slug,
		DeclaredLocator:    declared,
		CurrentLocator:     current,
		LiveListing:        request.LiveListing == nil || *request.LiveListing,
		InventoryRetention: RetentionOrDefault(request.InventoryRetention),
		BootVolumeGroup:    request.BootVolumeGroup,
		Attributes:         attributes,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	stated := NewFilesystem{Slug: request.Slug, LiveListing: request.LiveListing, InventoryRetention: request.InventoryRetention}
	machine := request.Machine

	added, err := s.repository.AddFilesystem(ctx, FilesystemAddition{
		Record:      record,
		Machine:     &machine,
		Description: description,
		Tags:        tags,
		Attributes:  attributes,
		Check:       placementCheck(current, request.BootVolumeGroup, false),
		Now:         now,
		Judge: func(recorded *Resource, named FilesystemByID) (bool, error) {
			own, err := request.ownMarker(recorded, named)
			if err != nil || recorded == nil {
				return false, err
			}
			return own, stated.repeatConflict(record, description, tags, attributes, *recorded)
		},
		Recheck: func(context.Context) error { return nil },
	})
	if err != nil {
		return FilesystemAdded{}, addFilesystemError(err, "", "")
	}

	return added, nil
}

// ownMarker judges the marker the client found: true when it names the
// Filesystem recorded at Path, false with no error when it found none, and
// MARKER_CONFLICT otherwise.
func (request OtherMachineFilesystem) ownMarker(recorded *Resource, named FilesystemByID) (bool, error) {
	if request.FoundMarker == nil {
		return false, nil
	}
	found := *request.FoundMarker
	if recorded != nil && recorded.Filesystem.ID == found {
		return true, nil
	}

	id := filesystemStorageID(found).ID
	top := TopMarker{Directory: request.Path, State: MarkerNamed, ID: id.String()}
	filesystem, err := named(found)
	switch {
	case errors.Is(err, ErrFilesystemNotFound):
		return false, markerConflict(reasonUnknownID, top, &id, nil)
	case err != nil:
		return false, err
	case filesystem.Machine.ID != request.Machine:
		return false, markerConflict(reasonOtherMachine, top, &id, &filesystem)
	}
	return false, markerConflict(reasonRecordedElsewhere, top, &id, &filesystem)
}
