// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// otherDisk is a disk on this machine that storage add adds as a Filesystem of
// another machine. It is checked here because the server cannot reach it.
type otherDisk struct {
	// top is the top of the mount as it was checked. Its marker, when it names a
	// Filesystem, names the one recorded there.
	top storage.TopMarker
	// group is the boot volume group of a Mac's boot disk, nil for any other.
	group *apiv1.BootVolumeGroup
	// write asks for the marker to be written after the add.
	write bool
}

// diskToAdd makes body, which adds a Filesystem, name the machine its disk is
// on. It returns the disk checked on this machine, nil for the record's own
// machine or when no --machine was given.
func (s *session) diskToAdd(ctx context.Context, body *apiv1.CreateStorageRequest, name string) (*otherDisk, error) {
	if name == "" {
		return nil, nil
	}
	machine, err := s.getMachine(ctx, name)
	if err != nil {
		return nil, err
	}
	return s.machineFilesystem(ctx, body, *machine)
}

// machineFilesystem makes body name machine. It returns the disk checked on
// this machine, which takes over writing the marker. The disk is nil for the
// record's own machine, whose request goes as typed.
func (s *session) machineFilesystem(ctx context.Context, body *apiv1.CreateStorageRequest, machine apiv1.Machine) (*otherDisk, error) {
	settings, err := body.Settings.AsNewFilesystem()
	if err != nil {
		return nil, err
	}
	record, err := s.getRecord(ctx)
	if err != nil {
		return nil, err
	}
	if record.OwnMachine != nil && record.OwnMachine.ID == machine.ID {
		settings.MachineID = &machine.ID
		return nil, body.Settings.FromNewFilesystem(settings)
	}
	disk, err := s.checkOtherDisk(ctx, settings.Path, machine)
	if err != nil {
		return nil, err
	}
	return disk, disk.request(body, settings, machine.ID, settings.Path)
}

// request makes body the request that adds the disk as a Filesystem of the
// machine id at path. It drops refresh, mount_only and write_marker, which
// addStorage refuses or does not need for another machine than the server's.
// The marker is written here after the add.
func (disk *otherDisk) request(body *apiv1.CreateStorageRequest, settings apiv1.NewFilesystem, id apiv1.MachineID, path string) error {
	settings.MachineID = &id
	settings.Path = path
	settings.BootVolumeGroup = disk.group
	settings.MountOnly = nil
	disk.write = settings.WriteMarker != nil && *settings.WriteMarker
	settings.WriteMarker = nil
	body.Refresh = nil
	return body.Settings.FromNewFilesystem(settings)
}

// hereDiskFailure is the refusal of storage add of path when its folder or
// mount could not be found here. A folder that is not there is
// INVALID_REQUEST. One that could not be opened, or whose mount could not be
// verified, is UNAVAILABLE.
func hereDiskFailure(path string, err error) error {
	if errors.Is(err, storage.ErrDirectoryUnreachable) {
		return notAFolderHere(path)
	}
	return newFailure(apierr.CodeUnavailable, nil, fmt.Sprintf("%s could not be opened on this machine: %s", path, printableError(err)))
}

// checkOtherDisk checks that path is the top of a mount, reached through no
// symbolic link. Its marker, when it has one, must name the Filesystem of
// machine recorded at path; any other is MARKER_CONFLICT.
func (s *session) checkOtherDisk(ctx context.Context, path string, machine apiv1.Machine) (*otherDisk, error) {
	top, err := markerDisk().ReadTop(ctx, path)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, mounts.ErrNoLookup) {
		return nil, newFailure(apierr.CodeNotImplemented, map[string]any{"mount_check_skipped": true},
			programName+" cannot find the mount a folder is on, on this machine")
	}
	if err != nil {
		return nil, hereDiskFailure(path, err)
	}
	if !top.Top() {
		return nil, storage.NotAMount(path, top.Location)
	}
	if err := storage.RefuseSealedSystem(ctx, s.app.bootDisk, top.Location.Point); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	group, err := storage.ReadBootVolumeGroup(ctx, s.app.bootDisk, path)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, newFailure(apierr.CodeUnavailable, nil, fmt.Sprintf("the boot volume group of the disk at %s could not be read: %s", path, printableError(err)))
	}
	disk := &otherDisk{top: top, group: bootVolumeGroupToSend(group)}
	switch top.State {
	case storage.MarkerAbsent:
		return disk, nil
	case storage.MarkerNamed:
	default:
		return nil, otherDiskConflict("unreadable", top, nil,
			fmt.Sprintf("the marker %s cannot be used: it is a symbolic link, is not a regular file, does not hold one Filesystem ID, or could not be opened", markerFile(top)))
	}

	named, err := s.getStorage(ctx, top.ID)
	if err != nil && !isCode(err, apierr.CodeStorageNotFound) {
		return nil, err
	}
	var settings *apiv1.FilesystemSettings
	if err == nil {
		settings = readStorageSettings(*named).filesystem
	}
	if settings == nil {
		return nil, otherDiskConflict("unknown_id", top, nil,
			fmt.Sprintf("the marker %s names %s, which this record does not have; if the disk is a copy or comes from another record, remove the file by hand", markerFile(top), top.ID))
	}
	label := printable(s.addressed(ctx, *named, "").label())
	inside, holds := placeUnder(settings.Path, path)
	switch {
	case settings.MachineID != machine.ID:
		return nil, otherDiskConflict("other_machine", top, named, fmt.Sprintf("the marker %s names the Filesystem %s of another machine", markerFile(top), label))
	case !holds || inside != "":
		return nil, otherDiskConflict("recorded_elsewhere", top, named, fmt.Sprintf("the marker %s names the Filesystem %s, which is recorded at %s", markerFile(top), label, settings.Path))
	}

	return disk, nil
}

// bootVolumeGroupToSend is group as addStorage takes it, nil for none.
func bootVolumeGroupToSend(group *storage.BootVolumeGroup) *apiv1.BootVolumeGroup {
	if group == nil {
		return nil
	}

	sent := &apiv1.BootVolumeGroup{Firmlinks: make([]apiv1.Firmlink, len(group.Firmlinks))}
	for index, firmlink := range group.Firmlinks {
		sent.Firmlinks[index] = apiv1.Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}
	return sent
}

// notAFolderHere refuses a PATH that is no folder of this machine reached
// through no symbolic link.
func notAFolderHere(path string) error {
	return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "settings.path"},
		fmt.Sprintf("%s is not an existing folder on this machine, or is reached through a symbolic link", path))
}

// otherDiskConflict is MARKER_CONFLICT for reason at top, with the details
// addStorage gives it.
func otherDiskConflict(reason string, top storage.TopMarker, named *apiv1.Storage, sentence string, steps ...step) error {
	markerID := ""
	if top.State == storage.MarkerNamed {
		markerID = top.ID
	}
	var conflicting *storage.ConflictFilesystem
	if named != nil {
		settings := readStorageSettings(*named).filesystem
		conflicting = &storage.ConflictFilesystem{StorageID: string(named.ID), Slug: named.Slug, MachineID: string(settings.MachineID), RecordedPath: settings.Path}
	}
	details := storage.MarkerConflictDetails(reason, markerFile(top), top.Directory, markerID, conflicting)
	return newFailure(apierr.CodeMarkerConflict, details, sentence, steps...)
}

// markerDisk reads and writes markers through opened folders, on the mounts
// this machine has.
func markerDisk() localfs.MarkerDisk {
	return localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()}
}

func markerFile(top storage.TopMarker) string {
	return filepath.Join(top.Directory, localfs.MarkerName)
}

// writeMarker writes the marker of the Filesystem id at the top of the disk,
// on the mount it was checked on, or finds it in place. It replaces no file. A
// marker it cannot write is reported in the outcome.
func (disk *otherDisk) writeMarker(ctx context.Context, id apiv1.StorageID) apiv1.MarkerOutcome {
	path := markerFile(disk.top)
	if disk.top.State == storage.MarkerNamed && disk.top.ID == string(id) {
		return apiv1.MarkerOutcome{Path: path, Outcome: apiv1.MarkerOutcomeOutcomePresent}
	}

	top, err := markerDisk().CreateMarker(ctx, disk.top.Directory, disk.top.Location.Mount, string(id))
	switch {
	case err == nil:
		return apiv1.MarkerOutcome{Path: path, Outcome: apiv1.MarkerOutcomeOutcomeWritten}
	case errors.Is(err, storage.ErrMarkerExists) && top.State == storage.MarkerNamed && top.ID == string(id):
		return apiv1.MarkerOutcome{Path: path, Outcome: apiv1.MarkerOutcomeOutcomePresent}
	case errors.Is(err, storage.ErrMarkerExists):
		err = errors.New("another file took its place")
	case errors.Is(err, storage.ErrNotMountTop):
		err = errors.New("the folder is no longer the top of the mount it was found on")
	}

	failure := apiv1.ErrorBodyOf(storage.MarkerNotWritable(storage.TopMarker{Directory: disk.top.Directory}, err))
	return apiv1.MarkerOutcome{Path: path, Outcome: apiv1.MarkerOutcomeOutcomeFailed, Error: &failure}
}
