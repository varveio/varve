// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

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
	// markers reads and writes markers on this host.
	markers localfs.MarkerDisk
}

// diskMachine is the machine a PATH added as a Filesystem is on: --machine,
// else VARVE_MACHINE, else "", the server's. VARVE_MACHINE is ignored for a
// Bucket.
func (a *app) diskMachine(command *cobra.Command, filesystem bool, flag string) (string, error) {
	if command.Flags().Changed("machine") {
		return parseOperand(a.host, operandMachine, flag)
	}
	if !filesystem {
		return "", nil
	}
	return a.machineVariable()
}

// diskToAdd makes body, which adds a Filesystem, name the machine its disk is
// on. variable is whether VARVE_MACHINE gave name. It returns the disk checked
// on this machine and the folder to register after the add, both empty for the
// record's own machine.
func (s *session) diskToAdd(ctx context.Context, body *apiv1.CreateStorageRequest, name string, variable bool) (*otherDisk, hereFolder, error) {
	if name == "" {
		return nil, hereFolder{}, nil
	}
	var machine *apiv1.Machine
	if variable && s.endpoint != "" {
		implicit, err := s.implicitMachine(ctx)
		if err != nil {
			return nil, hereFolder{}, err
		}
		if implicit.here != nil {
			return s.namedMachineFilesystem(ctx, body, implicit.here)
		}
		machine = implicit.machine
	}
	if machine == nil {
		var err error
		if machine, err = s.getMachine(ctx, name); err != nil {
			return nil, hereFolder{}, err
		}
	}
	disk, err := s.machineFilesystem(ctx, body, *machine)
	return disk, hereFolder{}, err
}

// machineFilesystem makes body name machine. It returns the disk checked on
// this machine, which takes over writing the marker. The disk is nil for the
// record's own machine, whose request goes as typed.
func (s *session) machineFilesystem(ctx context.Context, body *apiv1.CreateStorageRequest, machine apiv1.Machine) (*otherDisk, error) {
	settings := *body.Filesystem
	record, err := s.getRecord(ctx)
	if err != nil {
		return nil, err
	}
	if record.OwnMachine != nil && record.OwnMachine.ID == machine.ID {
		body.Filesystem.MachineID = &machine.ID
		return nil, nil
	}
	disk, err := s.checkOtherDisk(ctx, settings.Path, machine, nil)
	if err != nil {
		return nil, err
	}
	disk.request(body, machine.ID, settings.Path)
	return disk, nil
}

// request makes body the request that adds the disk as a Filesystem of the
// machine id at path. It drops refresh and write_marker, which addStorage
// refuses for another machine than the server's. The marker is written here
// after the add.
func (disk *otherDisk) request(body *apiv1.CreateStorageRequest, id apiv1.MachineID, path string) {
	settings := body.Filesystem
	settings.MachineID = &id
	settings.Path = path
	settings.BootVolumeGroup = disk.group
	if disk.top.State == storage.MarkerNamed {
		settings.MarkerID = &disk.top.ID
	}
	settings.MountOnly = nil
	disk.write = settings.WriteMarker != nil && *settings.WriteMarker
	settings.WriteMarker = nil
	body.Refresh = nil
}

// hereDiskFailure is the refusal of storage add of path when its folder or
// mount could not be found here. A folder that is not there is
// INVALID_REQUEST. One that could not be opened, or whose mount could not be
// verified, is UNAVAILABLE.
func (s *session) hereDiskFailure(path string, err error) error {
	if errors.Is(err, storage.ErrDirectoryUnreachable) {
		return s.notAFolderHere(path)
	}
	if shown := s.shownPath(path); shown != path {
		return newFailure(apierr.CodeUnavailable, nil, shown+" could not be opened on this machine")
	}
	return newFailure(apierr.CodeUnavailable, nil, fmt.Sprintf("%s could not be opened on this machine: %s", path, printableError(err)))
}

// checkOtherDisk checks that path is the top of a mount, reached through no
// symbolic link. Its marker, when it has one, must name the Filesystem of
// machine recorded at path; any other is MARKER_CONFLICT. found, when not nil,
// is the place whose mount the top must be on. That is checked before the
// marker, which means nothing on another disk.
func (s *session) checkOtherDisk(ctx context.Context, path string, machine apiv1.Machine, found *localfs.Place) (*otherDisk, error) {
	top, err := s.app.markerDisk().ReadTop(ctx, path)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, mounts.ErrNoLookup) {
		return nil, newFailure(apierr.CodeNotImplemented, map[string]any{"mount_check_skipped": true},
			programName+" cannot find the mount a folder is on, on this machine")
	}
	if found != nil && errors.Is(err, storage.ErrDirectoryUnreachable) {
		// The top the folder was found on went.
		return nil, newFailure(apierr.CodeUnavailable, nil, fmt.Sprintf("the top of the mount at %s could not be opened", path))
	}
	if err != nil {
		return nil, s.hereDiskFailure(path, err)
	}
	if found != nil && (!top.Top() || top.Location.Mount != found.Mount) {
		return nil, storage.MountsChanged()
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
	disk := &otherDisk{top: top, group: bootVolumeGroupToSend(group), markers: s.app.markerDisk()}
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
		settings = named.Filesystem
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

// shownPath is path, the PATH of storage add made absolute, as a refusal prints
// it: the typed word as displayOperand prints it where that may hold a credential.
func (s *session) shownPath(path string) string {
	if typed := s.command.Flags().Arg(0); displayOperand(typed) != typed {
		return displayOperand(typed)
	}
	return path
}

// notAFolderHere refuses a PATH that is no folder of this machine reached
// through no symbolic link.
func (s *session) notAFolderHere(path string) error {
	return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "filesystem.path"},
		fmt.Sprintf("%s is not an existing folder on this machine, or is reached through a symbolic link", s.shownPath(path)))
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
		settings := named.Filesystem
		conflicting = &storage.ConflictFilesystem{StorageID: string(named.ID), Slug: named.Slug, MachineID: string(settings.MachineID), RecordedPath: settings.Path}
	}
	details := storage.MarkerConflictDetails(reason, markerFile(top), top.Directory, markerID, conflicting)
	return newFailure(apierr.CodeMarkerConflict, details, sentence, steps...)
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

	top, err := disk.markers.CreateMarker(ctx, disk.top.Directory, disk.top.Location.Mount, string(id))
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

// refuseUnmarked refuses the disk when added, the Filesystem recorded at its
// path before, requires its marker and the top holds none. Such a disk is not
// known to be the Filesystem's, and is not marked as it.
func (disk *otherDisk) refuseUnmarked(added apiv1.Storage, h host, label string) error {
	if disk.top.State != storage.MarkerAbsent || added.Filesystem == nil || !added.Filesystem.MarkerRequired {
		return nil
	}
	refusal := diskRefusal{storage: added, reason: apiv1.UnreachableReasonMarkerMissing, top: disk.top}
	return refusal.failure(h, label)
}

// recordMarker has the server record that the Filesystem added requires the
// marker that is now at the top of the disk, and returns it as recorded then,
// with its JSON.
func (disk *otherDisk) recordMarker(ctx context.Context, s *session, added apiv1.Storage) (apiv1.Storage, json.RawMessage, error) {
	id, settings := string(added.ID), added.Filesystem
	response, err := s.client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{Filesystem: &apiv1.NewFilesystem{
		MachineID: &settings.MachineID, Path: settings.Path, BootVolumeGroup: disk.group, MarkerID: &id,
	}})
	var result *apiv1.CreateStorageResult
	if err == nil {
		result, err = answered(response.JSON200, response.Status())
	}
	if err != nil {
		s.app.note(s.command, "the marker "+printable(markerFile(disk.top))+" is there, but the record does not say yet that "+
			printable(s.addressed(ctx, added, "").label())+" requires it", step{"to record it", "run the command again"})
		return apiv1.Storage{}, nil, err
	}
	var answer struct {
		Storage json.RawMessage `json:"storage"`
	}
	err = json.Unmarshal(response.Body, &answer)
	return result.Storage, answer.Storage, err
}

// hereFolder is the folder storage add registers after it adds the disk of the
// machine VARVE_MACHINE names. The server adds such a Filesystem only by the
// top of its mount, and registers nothing in it.
type hereFolder struct {
	// path is the folder within the Filesystem, "" for its top, which needs no
	// registration.
	path string
	// noRefresh is --no-refresh: the folder gets no first measurement.
	noRefresh bool
	// disk is the disk checked before the add. The first measurement reads it
	// only while its top is the one checked.
	disk *otherDisk
}

// namedMachineFilesystem makes body add the disk that the folder typed is on,
// as a Filesystem of the machine VARVE_MACHINE names. It creates that machine
// when the record does not have it, after the disk is checked. It returns the
// disk and the folder to register after the add. --mount-only refuses a folder
// below the top.
func (s *session) namedMachineFilesystem(ctx context.Context, body *apiv1.CreateStorageRequest, named *namedMachine) (*otherDisk, hereFolder, error) {
	settings := body.Filesystem
	folder := settings.Path
	mountOnly := settings.MountOnly != nil && *settings.MountOnly

	// The top and the path below it are those the mount lookup verified: a
	// firmlink or a disk that ignores case can spell them otherwise. The lookup
	// must reach the folder itself. For one that went, or that a symbolic link
	// leads to, it finds a folder above it on another disk.
	top, below := folder, ""
	var found *localfs.Place
	if !mountOnly {
		place, err := s.app.locatePath(ctx, folder, s.app.openedMountLocator())
		if ctx.Err() != nil {
			return nil, hereFolder{}, ctx.Err()
		}
		if err != nil {
			// Only a platform with no mount lookup goes on without it.
			return nil, hereFolder{}, s.hereDiskFailure(folder, err)
		}
		if place.Located {
			if place.Unreached != "" {
				return nil, hereFolder{}, s.notAFolderHere(folder)
			}
			top, below, found = place.Point, place.Relative, &place
		}
	}
	var checking apiv1.Machine
	if named.recorded() {
		checking = *named.machine
	}
	disk, err := s.checkOtherDisk(ctx, top, checking, found)
	if err != nil {
		return nil, hereFolder{}, err
	}

	machine := named.machine
	if machine == nil {
		created, err := editNamedMachine(ctx, s, named, apiv1.MachinePatch{})
		if err != nil {
			return nil, hereFolder{}, err
		}
		if created.servers {
			return nil, hereFolder{}, becameServersMachine(named, created.machine.ID)
		}
		machine = created.machine
	}
	registered := hereFolder{path: below, noRefresh: body.Refresh != nil && !*body.Refresh, disk: disk}
	disk.request(body, machine.ID, top)
	return disk, registered, nil
}

// becameServersMachine is the refusal of storage add when another client made
// the machine VARVE_MACHINE names the server's own meanwhile. The disk was
// checked on this machine, not the server's, so nothing is added.
func becameServersMachine(named *namedMachine, id apiv1.MachineID) error {
	return newFailure(apierr.CodeMachineConflict, map[string]any{"machine_id": string(id)},
		printable(named.named)+" became the server's own machine while this command ran, so this machine's disk is not added to it; nothing was added",
		step{"to add the folder as a disk of the server's machine", "run the command again"})
}

// registerHere registers folder in added, the Filesystem storage add just
// added, and takes its first measurement here unless --no-refresh. It measures
// only the disk checked before the add. It returns registerPath's answer and
// body. The Filesystem stays added when this fails.
func (s *session) registerHere(ctx context.Context, added apiv1.Storage, folder hereFolder) (*apiv1.PathWriteResult, []byte, error) {
	body := apiv1.CreatePathRequest{Path: folder.path}
	if folder.noRefresh {
		body.Refresh = new(false)
	}
	checked := func() clientReader {
		if disk, _ := s.app.checkTop(added, &folder.disk.top, true); disk != nil {
			return disk
		}
		return nil
	}
	result, raw, _, err := s.registerPath(ctx, s.addressed(ctx, added, folder.path), body, metadataFlags{noRefresh: folder.noRefresh}, checked)
	return result, raw, err
}

// notRegisteredHere is err, the failure to register folder after storage add
// added its Filesystem, with the steps that finish the work. After a refusal
// the step is register. After any other failure the folder may be registered,
// and register would then measure nothing, so the steps look first.
func (s *session) notRegisteredHere(ctx context.Context, added apiv1.Storage, folder hereFolder, err error) error {
	label := printable(s.addressed(ctx, added, "").label())
	address := s.addressed(ctx, added, folder.path).address()
	register := s.app.commandLine(programName+" register", address)
	if folder.noRefresh {
		register = s.app.commandLine(programName+" register", address, "--no-refresh")
	}
	if refusedByServer(err) {
		s.app.note(s.command, label+" was added; its folder "+printable(folder.path)+" is not registered",
			step{"to register it", register})
		return err
	}
	steps := []step{{"to see whether it is", s.app.commandLine(programName+" show", address)}}
	if folder.noRefresh {
		steps = append(steps, step{"if it is not, to register it", register})
	} else {
		steps = append(steps,
			step{"if it is, to measure it", s.app.commandLine(programName+" refresh", address)},
			step{"if it is not, to register and measure it", register})
	}
	s.app.note(s.command, label+" was added; whether its folder "+printable(folder.path)+" is registered is not known", steps...)
	return err
}

// refusedByServer reports whether err is an error object of a 4xx status,
// which changed nothing.
func refusedByServer(err error) bool {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return false
	}
	status := failure.HTTPStatus()
	if status == 0 {
		status = apierr.StatusForCode(failure.Code())
	}
	return status >= 400 && status < 500
}
