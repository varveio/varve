// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

// ErrFolderSymlink means the selected folder itself is a symbolic link.
var ErrFolderSymlink = errors.New("the selected folder is a symbolic link")

// NewFilesystem is a Filesystem that addStorage adds, as the request
// states it: a folder on the server's machine, whose mount is the
// Filesystem, or with Machine naming another machine, the top of a mount
// on that machine. A nil member was not stated: a new Filesystem takes its
// default for it, and a repeat does not compare it.
type NewFilesystem struct {
	// Folder is the absolute path of an existing folder on the server's
	// machine, reached through no symbolic link, or the top of a mount on
	// Machine when Machine names another machine.
	Folder string
	// Machine is the machine the Filesystem is on, nil for the record's own.
	// Passing the ID of the record's own machine behaves identically to nil.
	Machine *extid.Payload
	// MountOnly refuses a folder that is not the top of its mount.
	MountOnly bool
	// MountOnlyFalse records that mount_only was explicitly set to false,
	// which a Filesystem of another machine refuses.
	MountOnlyFalse bool
	// WriteMarker asks for the marker at the top of the mount when it holds
	// none; a Filesystem of another machine refuses true.
	WriteMarker bool
	// RefreshStated records that refresh was explicitly set in the request,
	// which a Filesystem of another machine refuses.
	RefreshStated bool
	// BootVolumeGroup is the group read on another machine; the server reads
	// its own machine's disk and refuses a caller-supplied group there.
	BootVolumeGroup *BootVolumeGroup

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

// FilesystemAddition is one Filesystem for the repository to add at the
// top of a mount, or to find recorded there already, with the folder to
// register in it, all in one write transaction. On a repeat, a non-nil
// BootVolumeGroup in Record replaces any recorded group (and moves the
// update time to Now when it differs); a nil BootVolumeGroup clears the
// recorded group on the record's own machine, whose mount table was read,
// while on another machine nobody looked and the recorded group is kept.
// A repeat that finds the Filesystem's own marker replaces the recorded volume
// ID with Record's, when that is known. A repeat that changes none of the
// group, the volume ID and whether the marker is expected leaves the Filesystem row and its update time unchanged (though
// it may still register Folder).
type FilesystemAddition struct {
	// Record is the new Filesystem, its ID, slug, place and times set.
	Record FilesystemRecord
	// Machine is another machine that the Filesystem is on, never the record's
	// own. nil is the record's own, created from Own when the record has none.
	Machine     *extid.Payload
	Own         OwnMachine
	Description *string
	Tags        map[string]string
	Attributes  map[string]AttributeValue

	// Folder is the folder's path inside the Filesystem, "" for its top;
	// it is registered, as a new path with no metadata, when it is not yet.
	Folder string
	// Check runs over the other Filesystems of the addition's machine before the
	// first write. It does not run for a repeat on another machine that gives no
	// boot volume group.
	Check PlacementCheck
	// Now is the time of what a repeat writes.
	Now time.Time

	// Judge decides on the Filesystem recorded at Record's place, nil when
	// none is, before anything is written: its refusal writes nothing, and
	// otherwise it reports whether the marker found at the place is the
	// recorded Filesystem's own, which then requires it. named reads any
	// Filesystem of the record by its ID. Judge runs inside the
	// repository's transaction and must not call the repository.
	Judge func(recorded *Resource, named FilesystemByID) (ownMarker bool, err error)
	// Recheck looks the folder's mount up again after Judge and before the
	// first write, inside the transaction, and refuses when it changed
	// since the disk was read: its refusal writes nothing.
	Recheck func(context.Context) error
}

// Places lists the locators the Filesystem at Record's place can be recorded
// at, in the order the repository looks for it. Those of another machine's
// drive differ in the letter's case.
func (addition FilesystemAddition) Places() []string {
	if addition.Machine == nil {
		return []string{addition.Record.CurrentLocator}
	}

	return storagepath.LocatorSpellings(addition.Record.CurrentLocator)
}

// FilesystemAdded is what adding a Filesystem committed, and what was done
// with its marker.
type FilesystemAdded struct {
	Resource Resource
	// Created is true when the call added the Filesystem.
	Created bool
	// Folder is the folder's path inside the Filesystem, "" for its top,
	// and FolderCreated whether the call registered it.
	Folder        string
	FolderCreated bool
	// FolderState is the folder's state as the add's transaction left it,
	// its registration and RegistrationKey included; empty for the top.
	// The answer is that registration, and its first observation claims
	// it by key, whatever another call has registered at the folder since.
	FolderState MetadataState
	// Marker is what was done with the marker, nil unless it was asked for.
	Marker *MarkerWrite
}

// MarkerWrite is what one call did with a Filesystem's marker.
type MarkerWrite struct {
	// Path is the absolute path of the marker file.
	Path    string
	Outcome MarkerWriteOutcome
	// Err is why the file could not be created, for MarkerWriteFailed.
	Err *apierr.Error
}

// MarkerWriteOutcome is what a call did with a Filesystem's marker.
type MarkerWriteOutcome string

const (
	// MarkerWritten is a marker the call created.
	MarkerWritten MarkerWriteOutcome = "written"
	// MarkerPresent is the Filesystem's own marker, found in place.
	MarkerPresent MarkerWriteOutcome = "present"
	// MarkerWriteFailed is a marker the call could not create.
	MarkerWriteFailed MarkerWriteOutcome = "failed"
)

// mountedFolder is a folder on the server's machine as the disk showed it:
// the mount that holds it, and that mount's top with its marker, read on
// the same mount.
type mountedFolder struct {
	folder   string
	location mounts.Location
	top      TopMarker
	group    *BootVolumeGroup
}

// locator is the place of the Filesystem the folder is on.
func (mounted mountedFolder) locator() string {
	return fileLocator(filepath.ToSlash(mounted.location.Point))
}

// AddFilesystem adds the Filesystem that is the mount holding a folder on
// the server's machine and registers the folder in it, or finds that
// Filesystem recorded already and registers the folder there. The disk
// is read first: the folder, the mount table, the marker at the top of
// the mount, and the places of recorded Filesystems the folder or its mount
// top may be another spelling of (refuseBootDataSpelling). Then one write
// transaction finds the Filesystem recorded at that mount, judges the
// marker, compares a repeat, looks the folder's mount up again and writes;
// a refusal writes nothing.
// With WriteMarker a mount whose top holds no marker gets one, after that
// transaction has committed (see writeAddedMarker).
func (s *Service) AddFilesystem(ctx context.Context, request NewFilesystem) (FilesystemAdded, error) {
	if request.Machine != nil {
		machine, err := s.repository.GetMachineByID(ctx, *request.Machine)
		if err != nil {
			return FilesystemAdded{}, err
		}
		own, err := s.repository.GetRecordMachine(ctx)
		if err != nil {
			return FilesystemAdded{}, err
		}
		if own == nil || own.ID != machine.ID {
			return s.addOtherMachineFilesystemRequest(ctx, machine.ID, request)
		}
	}
	if request.BootVolumeGroup != nil {
		return FilesystemAdded{}, invalidStorageMember("filesystem.boot_volume_group", "is taken only for a Filesystem of another machine; the server reads its own machine's")
	}

	description, tags, err := storageRoot(request.Description, request.Tags)
	if err != nil {
		return FilesystemAdded{}, err
	}
	attributes, err := storageAttributes(request.Attributes)
	if err != nil {
		return FilesystemAdded{}, err
	}
	if request.Slug != nil {
		if reason := slugRefusal(*request.Slug); reason != "" {
			return FilesystemAdded{}, invalidStorageMember("slug", slugProblem(*request.Slug, reason))
		}
	}
	if err := checkRetention(request.InventoryRetention); err != nil {
		return FilesystemAdded{}, err
	}

	mounted, err := s.mountedFolder(ctx, request.Folder, "filesystem.path")
	if err != nil {
		return FilesystemAdded{}, filesystemAddMountError(err)
	}
	if err := s.refuseBootDataSpelling(ctx, mounted.folder, mounted.location, false, !request.MountOnly, s.repositoryPlaces(ctx)); err != nil {
		return FilesystemAdded{}, err
	}
	if request.MountOnly && !mounted.location.Top() {
		return FilesystemAdded{}, NotAMount(mounted.folder, mounted.location)
	}
	if err := s.readMountTop(ctx, &mounted); err != nil {
		return FilesystemAdded{}, filesystemAddMountError(err)
	}

	addition, err := s.filesystemAddition(ctx, request, mounted, description, tags, attributes)
	if err != nil {
		return FilesystemAdded{}, err
	}

	// The transaction uses the candidate only if it has to create the machine.
	candidate := s.hostSlugCandidate()
	reason := machineSlugProblem(candidate)
	if reason == "" {
		addition.Own.Name = candidate
	}

	committed, err := s.repository.AddFilesystem(ctx, addition)
	if err != nil {
		return FilesystemAdded{}, addFilesystemError(err, candidate, reason)
	}
	committed.Folder = mounted.location.Path

	if request.WriteMarker {
		return s.writeAddedMarker(ctx, committed, mounted)
	}

	return committed, nil
}

// filesystemAddition is the repository's part of an add: the new
// Filesystem at the mount, and the judgment of what is recorded there,
// which syncs the recorded Filesystem's own marker found there before the
// add records that it requires it.
func (s *Service) filesystemAddition(ctx context.Context, request NewFilesystem, mounted mountedFolder, description *string, tags map[string]string, attributes map[string]AttributeValue) (FilesystemAddition, error) {
	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return FilesystemAddition{}, fmt.Errorf("generate filesystem ID: %w", err)
	}
	machineID, err := extid.NewPayload(now, s.random)
	if err != nil {
		return FilesystemAddition{}, fmt.Errorf("generate machine ID: %w", err)
	}

	locator := mounted.locator()
	record := FilesystemRecord{
		ID:                 id,
		Slug:               request.Slug,
		DeclaredLocator:    locator,
		CurrentLocator:     locator,
		LiveListing:        request.LiveListing == nil || *request.LiveListing,
		InventoryRetention: RetentionOrDefault(request.InventoryRetention),
		BootVolumeGroup:    mounted.group,
		VolumeID:           mounted.top.VolumeID,
		Attributes:         attributes,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	return FilesystemAddition{
		Record:      record,
		Own:         OwnMachine{ID: machineID},
		Description: description,
		Tags:        tags,
		Attributes:  attributes,
		Folder:      mounted.location.Path,
		Check:       placementCheck(locator, mounted.group, true),
		Now:         now,
		Judge: func(recorded *Resource, named FilesystemByID) (bool, error) {
			own, err := request.judge(record, mounted.top, recorded, named, description, tags, attributes)
			if err != nil || !own {
				return own, err
			}
			return true, s.syncOwnMarker(ctx, mounted.top)
		},
		Recheck: func(ctx context.Context) error {
			if err := s.mountUnchanged(fileLocator(filepath.ToSlash(mounted.folder)), mounted.location)(ctx); err != nil {
				return err
			}
			if mounted.top.VolumeID == nil {
				return nil
			}

			again, err := s.markers.ReadTop(ctx, mounted.location.Point)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil && again.Top() && DifferentVolumeID(again.VolumeID, mounted.top.VolumeID) {
				return MountsChanged()
			}
			return nil
		},
	}, nil
}

// judge is the order in which an add decides on the mount it found: a
// marker that is not the recorded Filesystem's own is MARKER_CONFLICT,
// whether or not one is recorded; then a recorded Filesystem that requires
// its marker and whose mount holds none is STORAGE_UNREACHABLE; then a
// marker to be written on another volume is INVALID_REQUEST; then a repeat
// is compared member by member. A new Filesystem has a slug only
// when the request states one.
func (request NewFilesystem) judge(given FilesystemRecord, top TopMarker, recorded *Resource, named FilesystemByID, description *string, tags map[string]string, attributes map[string]AttributeValue) (bool, error) {
	var at *FilesystemRecord
	if recorded != nil {
		at = recorded.Filesystem
	}
	own, err := markerJudge{top: top, about: at, named: named}.own()
	if err != nil {
		return false, err
	}
	if at == nil {
		return false, nil
	}

	if top.State == MarkerAbsent && at.MarkerExpected {
		return false, markerMissingUnreachable(top, *at)
	}
	if request.WriteMarker && top.State == MarkerAbsent {
		if err := refuseMarkerOnOtherVolume(*at, top, "filesystem.write_marker"); err != nil {
			return false, err
		}
	}
	if err := request.repeatConflict(given, description, tags, attributes, *recorded); err != nil {
		return false, err
	}

	return own, nil
}

// repeatConflict is STORAGE_CONFLICT for the first member the request
// states that differs from the Filesystem recorded, nil when none does, in
// the contract's order: slug, description, live_listing,
// inventory_retention, then tags and attributes in ascending order of their
// keys' bytes. The members of filesystem are instructions and are never compared.
func (request NewFilesystem) repeatConflict(given FilesystemRecord, description *string, tags map[string]string, attributes map[string]AttributeValue, recorded Resource) error {
	stored := *recorded.Filesystem
	members := []storageMember{
		{"slug", request.Slug != nil, sameValue(given.Slug, stored.Slug)},
		{"description", description != nil, sameValue(description, recorded.Description)},
		{"live_listing", request.LiveListing != nil, given.LiveListing == stored.LiveListing},
		{"inventory_retention", request.InventoryRetention != nil, given.InventoryRetention == stored.InventoryRetention},
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, storageMember{"tags." + key, true, ok && value == tags[key]})
	}
	recordedAttrs := recorded.Attributes
	if recordedAttrs == nil {
		recordedAttrs = stored.Attributes
	}
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		value, ok := recordedAttrs[key]
		members = append(members, storageMember{"attributes." + key, true, ok && attributeValuesEqual(value, attributes[key])})
	}

	for _, member := range members {
		if member.stated && !member.equal {
			return apierr.New(apierr.CodeStorageConflict, fmt.Sprintf("the Filesystem %s is recorded with another %s; a change is made with the patch", filesystemName(stored), member.name), map[string]any{
				"storage_id": filesystemStorageID(stored.ID).String(),
				"slug":       optionalSlug(stored.Slug),
				"field":      member.name,
			})
		}
	}

	return nil
}

// addFilesystemError is a failure of the repository's write as the
// contract reports it.
func addFilesystemError(err error, candidate, reason string) error {
	var conflict *SlugConflictError
	var machine *MachineNameRequiredError
	switch {
	case errors.As(err, &conflict):
		owner := OwnerKind(conflict.Owner.Type)
		return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf("the slug %q is the %s %s", conflict.Slug, owner, conflict.Owner), map[string]any{
			"slug":     conflict.Slug,
			"resource": owner,
			"id":       conflict.Owner.String(),
		})
	case errors.As(err, &machine):
		if machine.Name != nil {
			return machineSlugRequired(*machine.Name, slugInUse)
		}
		return machineSlugRequired(candidate, reason)
	}

	return err
}

// mountedFolder reads where an absolute folder on the server's machine is:
// it must be an existing directory reached through no symbolic link, and
// the mount that holds it is found on what was opened. A ".." component is
// refused before the path is cleaned, since cleaning it away would also
// erase the component before it, which may be a symbolic link. field names
// the request member that gave the folder.
func (s *Service) mountedFolder(ctx context.Context, folder, field string) (mountedFolder, error) {
	if !filepath.IsAbs(folder) {
		return mountedFolder{}, invalidStorageMember(field, "is not an absolute path")
	}
	if slices.Contains(strings.Split(filepath.ToSlash(folder), "/"), "..") {
		return mountedFolder{}, invalidStorageMember(field, `has a ".." component`)
	}
	if s.files == nil {
		// A service that inspects no disk finds no folder's mount.
		return mountedFolder{}, errNoMountLookup()
	}
	cleaned := filepath.Clean(folder)
	locator := fileLocator(filepath.ToSlash(cleaned))
	inspected, err := s.files.InspectFilesystem(locator)
	if errors.Is(err, ErrFolderSymlink) {
		return mountedFolder{}, invalidStorageMember(field, "is a symbolic link")
	}
	if err != nil {
		return mountedFolder{}, invalidStorageMember(field, "is not an existing folder, or is a symbolic link")
	}
	if inspected.CurrentLocator != locator {
		return mountedFolder{}, invalidStorageMember(field, "is reached through a symbolic link")
	}
	if s.markers == nil {
		return mountedFolder{}, errNoMountLookup()
	}

	location, err := s.locate(ctx, locator)
	if errors.Is(err, mounts.ErrNoLookup) {
		return mountedFolder{}, errNoMountLookup()
	}
	if err != nil {
		return mountedFolder{}, errMountsUnreadable(err)
	}
	if err := s.refuseSealedSystem(ctx, location.Point); err != nil {
		return mountedFolder{}, err
	}

	return mountedFolder{folder: cleaned, location: location}, nil
}

// readMountTop reads the marker at the top of the folder's mount, on the
// mount the folder was found on, and the boot volume group of a
// Filesystem there. It reads no other file.
func (s *Service) readMountTop(ctx context.Context, mounted *mountedFolder) error {
	top, err := s.markers.ReadTop(ctx, mounted.location.Point)
	if errors.Is(err, mounts.ErrNoLookup) {
		return errNoMountLookup()
	}
	if errors.Is(err, ErrDirectoryUnreachable) || errors.Is(err, ErrDirectoryNotInspected) {
		return apierr.Wrap(apierr.CodeUnavailable, fmt.Sprintf("the top of the mount at %s could not be opened", mounted.location.Point), nil, err)
	}
	if err != nil {
		return errMountsUnreadable(err)
	}
	if !top.Top() || top.Location.Mount != mounted.location.Mount {
		return MountsChanged()
	}
	group, err := s.bootVolumeGroup(ctx, mounted.locator())
	if err != nil {
		return err
	}

	mounted.top = top
	mounted.group = group
	return nil
}

const noMountLookupMessage = "this server cannot find the mount a folder is on"

// errNoMountLookup is the answer where the server cannot find the mount a
// folder is on, or read the marker at its top.
func errNoMountLookup() error {
	return apierr.Wrap(apierr.CodeNotImplemented, noMountLookupMessage, nil, mounts.ErrNoLookup)
}

// filesystemAddMountError reports the skipped check on an add refusal.
func filesystemAddMountError(err error) error {
	if errors.Is(err, mounts.ErrNoLookup) {
		return apierr.Wrap(apierr.CodeNotImplemented, noMountLookupMessage, map[string]any{"mount_check_skipped": true}, err)
	}
	return err
}

// storageRoot checks the description and tags a request writes on a new
// storage's root and returns them as they are stored.
func storageRoot(description *string, tags map[string]string) (*string, map[string]string, error) {
	return NewBucket{Description: description, Tags: tags}.root()
}
