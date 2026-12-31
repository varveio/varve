// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// Which side reads a storage is stated in
// api/v1/spec/cli/one-command-one-operation.md#reading-storage-on-the-client-or-the-server.

// clientReader is a storage this command reads itself, sending the server what
// it read.
type clientReader interface {
	named() apiv1.Storage

	// read reads path and paths, the registered paths under it, within limits.
	// When patch is non-nil, it also arms the walk to capture a refresh patch
	// into patch.dir and stores the serialized patch.json in patch.written.
	// A read that a limit stopped before it found anything at path gives no
	// result. empty is storage.FoundStorageEmpty of the read. A failure carries
	// the code the server gives for the same read; label names the storage in it.
	read(ctx context.Context, path string, paths []string, limits clientLimits, patch *patchCapture, label string) (results []apiv1.PathReadResult, empty *storage.EmptyStorage, err error)

	// recheck fails when the storage is no longer the one found before the read.
	// What was read must then not be sent.
	recheck(ctx context.Context, label string) error

	// list lists the whole storage into a new folder of temporary, and returns
	// its path.
	list(ctx context.Context, s *session, temporary string) (string, error)
}

// clientDisk is the disk of a Filesystem of another machine, found on this
// one. top is the top of a mount, and its marker names the Filesystem. Only a
// Filesystem of the machine VARVE_MACHINE names may have no marker.
type clientDisk struct {
	storage apiv1.Storage
	path    string
	top     storage.TopMarker
	// required is whether the top must hold the Filesystem's marker.
	required bool
	// markers reads mount tops and markers on this host.
	markers localfs.MarkerDisk
}

// diskRefusal is why this machine does not read the disk of a Filesystem of
// the machine VARVE_MACHINE names, or of one that can be this machine. No
// server reads that disk either.
type diskRefusal struct {
	storage apiv1.Storage
	reason  apiv1.UnreachableReason
	top     storage.TopMarker
	// unnamed is whether nothing says which machine this is, so the disk can be
	// missing here or be on another machine.
	unnamed bool
}

// clientDiskFor returns the disk of the Filesystem named, nil when this
// machine does not read it. It is an error only when the record or the machine
// VARVE_MACHINE names cannot be read, or ctx ended. A refusal comes for a disk
// of the machine VARVE_MACHINE names. Through an endpoint with the variable
// unset, it also comes for one that requires its marker.
func (s *session) clientDiskFor(ctx context.Context, named apiv1.Storage) (*clientDisk, *diskRefusal, error) {
	settings := named.Filesystem
	if named.Kind != apiv1.StorageKindFilesystem || settings == nil {
		return nil, nil, nil
	}
	absolute := filepath.IsAbs(settings.Path)
	var own *apiv1.Machine
	if absolute {
		record, err := s.getRecord(ctx)
		if err != nil {
			return nil, nil, err
		}
		own = record.OwnMachine
	}
	here, err := s.namedMachine(ctx)
	if err != nil || own != nil && own.ID == settings.MachineID {
		return nil, nil, err
	}
	mine := here.holds(settings.MachineID)

	var found *storage.TopMarker
	if absolute {
		top, err := s.app.markerDisk().ReadTop(ctx, settings.Path)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err == nil {
			found = &top
		}
	}
	disk, refusal := s.app.checkTop(named, found, mine)
	if refusal == nil || mine {
		return disk, refusal, nil
	}
	variable, err := s.app.machineVariable()
	if err != nil || variable != "" || s.endpoint == "" || !absolute || !settings.MarkerRequired {
		return nil, nil, err
	}
	refusal.unnamed = true
	return nil, refusal, nil
}

// checkTop returns the disk of named when top is its top on this machine. mine
// is whether named is of the machine VARVE_MACHINE names. Only such a disk is
// read without a marker, and only when one is not required. A nil disk comes
// with a refusal.
func (h host) checkTop(named apiv1.Storage, top *storage.TopMarker, mine bool) (*clientDisk, *diskRefusal) {
	settings := named.Filesystem
	required := !mine || settings.MarkerRequired
	reason := topUnreachable(top, string(named.ID), required)
	if reason == "" {
		return &clientDisk{storage: named, path: settings.Path, top: *top, required: required, markers: h.markerDisk()}, nil
	}
	refusal := &diskRefusal{storage: named, reason: reason}
	if top != nil {
		refusal.top = *top
	}
	return nil, refusal
}

// topUnreachable is storage.TopUnreachable as the wire's UnreachableReason. A
// nil top is not_a_mount.
func topUnreachable(top *storage.TopMarker, id string, required bool) apiv1.UnreachableReason {
	if top == nil {
		return apiv1.UnreachableReasonNotAMount
	}
	switch reason := storage.TopUnreachable(*top, id, required); reason {
	case storage.UnreachableMarkerOther:
		return apiv1.UnreachableReasonMarkerMismatch
	default:
		return apiv1.UnreachableReason(reason)
	}
}

// failure is STORAGE_UNREACHABLE for label, with the refusal's reason. machine
// is the slug of the disk's machine when the refusal is unnamed, else "". Its
// steps then hold on any machine: none is a command that marks or adds the disk
// found here.
func (refusal *diskRefusal) failure(h host, label, machine string) error {
	path := refusal.storage.Filesystem.Path
	mounts := step{"to see this machine's disks", programName + " machine mounts"}

	var sentence string
	var steps, anywhere []step
	switch refusal.reason {
	case apiv1.UnreachableReasonNotAMount:
		sentence = fmt.Sprintf("%s cannot be reached: %s on this machine is not the top of a mount", label, path)
		steps = []step{mounts}
		anywhere = []step{itsDisk(path)}
	case apiv1.UnreachableReasonMarkerMissing:
		sentence = fmt.Sprintf("%s cannot be reached: it requires its marker, and %s on this machine holds none", label, path)
		steps = []step{itsDisk(path), replaceStep(h, refusal.storage), mounts}
		anywhere = []step{itsDisk(path)}
	case apiv1.UnreachableReasonMarkerMismatch:
		sentence = label + " cannot be reached: its disk has another Filesystem's marker"
		steps = []step{itsDisk(path), {"to see the Filesystem the marker names", h.commandLine(programName+" storage show", refusal.top.ID)}}
		anywhere = steps
	default:
		sentence = fmt.Sprintf("%s cannot be reached: its marker cannot be read: %s", label, markerFile(refusal.top))
		steps = []step{repairStep(refusal.storage), mounts}
		anywhere = []step{repairStep(refusal.storage)}
	}
	if refusal.unnamed {
		steps = append([]step{elsewhereStep("", machine, "read it")}, anywhere...)
	}

	details := map[string]any{"storage_id": string(refusal.storage.ID), "reason": string(refusal.reason)}
	return newFailure(apierr.CodeStorageUnreachable, details, printable(sentence), steps...)
}

// itsDisk is the step for a Filesystem recorded at path whose mount there does
// not hold its marker: another disk, or the folder its disk is mounted over.
func itsDisk(path string) step {
	return step{"to use it", "mount the disk that holds its marker at " + printable(path) + ", then run the command again"}
}

// replaceStep is the step for named, whose disk holds no marker because another
// disk took its place for good. Varve never writes a marker onto a volume other
// than the recorded one: a person says that it is the Filesystem's disk now, by
// writing it there.
func replaceStep(h host, named apiv1.Storage) step {
	return step{"to use another disk in its place", fmt.Sprintf("write the line %s alone into the file %s at its top, then run %s",
		named.ID, storage.MarkerFileName, h.commandLine(programName+" storage add", named.Filesystem.Path))}
}

// repairStep is the step for named, whose disk holds a marker that names no
// Filesystem.
func repairStep(named apiv1.Storage) step {
	return step{"if it is its disk", fmt.Sprintf("make %s at the top of %s a plain file that holds the line %s alone, then run the command again",
		storage.MarkerFileName, printable(named.Filesystem.Path), named.ID)}
}

// markerStep says that only the machine of the Filesystem id writes its
// marker, when the mount at its path here holds none. It gives no command:
// storage add run here could mark another disk at the same path. ok is false
// when no such step applies.
func (s *session) markerStep(ctx context.Context, id string) (step, bool) {
	here := s.namedHere(ctx)
	if here == nil {
		return step{}, false
	}
	named, err := s.getStorage(ctx, id)
	if err != nil {
		return step{}, false
	}
	settings := named.Filesystem
	if settings == nil || here.holds(settings.MachineID) || !filepath.IsAbs(settings.Path) {
		return step{}, false
	}
	top, err := s.app.markerDisk().ReadTop(ctx, settings.Path)
	if err != nil || !top.Top() || top.State != storage.MarkerAbsent {
		return step{}, false
	}
	return elsewhereStep("", s.machineSlug(ctx, settings.MachineID), "write its marker"), true
}

// recheck requires the same directory, mount and volume, and the same marker
// or still none.
func (disk *clientDisk) recheck(ctx context.Context, label string) error {
	top, err := disk.markers.ReadTop(ctx, disk.path)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return disk.changedTo(nil, label)
	}
	if top.Top() && top.State == disk.top.State && top.ID == disk.top.ID && top.Location.Mount == disk.top.Location.Mount &&
		top.SameDirectory(disk.top) && !storage.DifferentVolumeID(top.VolumeID, disk.top.VolumeID) {
		return nil
	}
	return disk.changedTo(&top, label)
}

func (disk *clientDisk) named() apiv1.Storage {
	return disk.storage
}

func (disk *clientDisk) read(ctx context.Context, path string, paths []string, limits clientLimits, patch *patchCapture, label string) ([]apiv1.PathReadResult, *storage.EmptyStorage, error) {
	results, empty, err := readDiskOnClient(ctx, disk, path, paths, limits, patch)
	if errors.Is(err, localfs.ErrRootChanged) {
		return nil, nil, disk.changedTo(nil, label)
	}
	if err != nil {
		return nil, nil, clientReadFailure(ctx, string(disk.storage.ID), label, err)
	}
	return results, empty, nil
}

// list lists the disk only while its top is the one clientDiskFor found.
// temporary must be on neither the disk's mount nor its device.
func (disk *clientDisk) list(ctx context.Context, s *session, temporary string) (string, error) {
	label := s.storageLabel(ctx, string(disk.storage.ID))
	if err := disk.recheck(ctx, label); err != nil {
		return "", err
	}
	if onListedDisk(ctx, s.app.host, temporary, disk.top) {
		return "", temporaryOnDisk(temporary, "listed", "to list it")
	}
	listed, err := swathlist.ListDisk(ctx, disk.path, disk.top, temporary, io.Discard)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, localfs.ErrRootChanged) {
			return "", disk.changedTo(nil, label)
		}
		return "", fmt.Errorf("%s could not be listed: %w", label, err)
	}
	return listed, nil
}

// temporaryOnDisk refuses to read a disk that holds temporary, a folder of the
// temporary folder. done is "listed" or "read".
func temporaryOnDisk(temporary, done, label string) error {
	return newFailure(apierr.CodeInvalidRequest, nil,
		fmt.Sprintf("the temporary folder %s is on the disk being %s", filepath.Dir(temporary), done),
		step{label, "set TMPDIR to a folder on another disk"})
}

// changedTo is the refusal of what was read when the top at the disk's path
// changed to top, nil when none was found. A marker lost during the read is
// marker_missing, though the Filesystem requires none. Another disk, or a
// marker that appeared, is not_a_mount.
func (disk *clientDisk) changedTo(top *storage.TopMarker, label string) error {
	reason := topUnreachable(top, string(disk.storage.ID), disk.required)
	switch {
	case reason != "":
	case top.State == storage.MarkerAbsent && disk.top.State == storage.MarkerNamed &&
		top.Location.Mount == disk.top.Location.Mount && top.SameDirectory(disk.top):
		reason = apiv1.UnreachableReasonMarkerMissing
	default:
		reason = apiv1.UnreachableReasonNotAMount
	}
	return newFailure(apierr.CodeStorageUnreachable, map[string]any{"storage_id": string(disk.storage.ID), "reason": string(reason)},
		label+" cannot be reached: its disk at "+disk.path+" changed while it was read")
}

// onListedDisk reports whether the folder at path is on the disk whose top is
// top, or cannot be shown not to be. The device is compared too, since a bind
// mount of the disk is another mount.
func onListedDisk(ctx context.Context, h host, path string, top storage.TopMarker) bool {
	device, err := h.deviceOf(path)
	if err != nil || device == top.Device {
		return true
	}
	place, err := localfs.LocatePath(ctx, path, h.openedMountLocator())
	return err != nil || !place.Located || place.Mount == top.Location.Mount
}
