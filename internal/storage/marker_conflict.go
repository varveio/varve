// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
)

// markerReason is why what is, or is not, at the top of a mount stops a
// Filesystem being added there, moved there, or having its marker written:
// MARKER_CONFLICT's reason.
type markerReason string

const (
	reasonRecordedElsewhere markerReason = "recorded_elsewhere"
	reasonOtherMachine      markerReason = "other_machine"
	reasonUnknownID         markerReason = "unknown_id"
	reasonUnreadable        markerReason = "unreadable"
	reasonMissing           markerReason = "missing"
	reasonNotWritable       markerReason = "not_writable"
)

// FilesystemByID reads one Filesystem in the snapshot of the transaction it
// is given in; one the record does not hold is ErrFilesystemNotFound.
type FilesystemByID func(extid.Payload) (FilesystemRecord, error)

// markerJudge decides what the marker found at the top of one mount says
// about the Filesystem a request is about: about is nil when none is
// recorded there yet. It reports true when the marker is that Filesystem's
// own, and refuses with MARKER_CONFLICT any other marker or a file that
// cannot be used. A mount whose top holds no marker is no refusal here.
type markerJudge struct {
	top   TopMarker
	about *FilesystemRecord
	named FilesystemByID
}

// own judges the marker: true when it is the Filesystem's own, false with
// no error when there is none, and MARKER_CONFLICT otherwise.
func (judge markerJudge) own() (bool, error) {
	switch judge.top.State {
	case MarkerAbsent:
		return false, nil
	case MarkerNamed:
	default:
		return false, markerConflict(reasonUnreadable, judge.top, nil, nil)
	}

	typed, err := extid.ParseAs(judge.top.ID, extid.Filesystem)
	if err != nil {
		return false, markerConflict(reasonUnreadable, judge.top, nil, nil)
	}
	if judge.about != nil && typed.Payload == judge.about.ID {
		return true, nil
	}

	named, err := judge.named(typed.Payload)
	if errors.Is(err, ErrFilesystemNotFound) {
		return false, markerConflict(reasonUnknownID, judge.top, &typed, nil)
	}
	if err != nil {
		return false, err
	}
	if !named.OnRecordMachine {
		return false, markerConflict(reasonOtherMachine, judge.top, &typed, &named)
	}

	return false, markerConflict(reasonRecordedElsewhere, judge.top, &typed, &named)
}

// markerConflict is MARKER_CONFLICT for reason at top: the details always
// carry reason, marker_path, marker_id and found_path, and for a marker
// that names a Filesystem of this record, that Filesystem. The message
// prints marker_path.
func markerConflict(reason markerReason, top TopMarker, id *extid.ID, named *FilesystemRecord) *apierr.Error {
	markerFile := markerPath(top.Directory)
	markerID := ""
	if id != nil {
		markerID = id.String()
	}
	var conflicting *ConflictFilesystem
	if named != nil {
		conflicting = &ConflictFilesystem{
			StorageID:    filesystemStorageID(named.ID).String(),
			Slug:         named.Slug,
			MachineID:    extid.NewMachineID(named.Machine.ID).String(),
			RecordedPath: recordedPath(*named),
		}
	}
	details := MarkerConflictDetails(string(reason), markerFile, top.Directory, markerID, conflicting)

	var message string
	switch reason {
	case reasonUnknownID:
		message = fmt.Sprintf("the marker %s names %s, which this record does not have; if the disk is a copy or comes from another record, remove the file by hand", markerFile, id)
	case reasonUnreadable:
		message = fmt.Sprintf("the marker %s cannot be used: it is a symbolic link, is not a regular file, does not hold one Filesystem ID, or could not be opened", markerFile)
	case reasonOtherMachine:
		message = fmt.Sprintf("the marker %s names the Filesystem %s of another machine", markerFile, filesystemName(*named))
	case reasonRecordedElsewhere:
		message = fmt.Sprintf("the marker %s names the Filesystem %s, which is recorded at %s", markerFile, filesystemName(*named), recordedPath(*named))
	default:
		message = fmt.Sprintf("there is no marker %s", markerFile)
	}

	return apierr.New(apierr.CodeMarkerConflict, message, details)
}

// ConflictFilesystem is the Filesystem a marker in conflict names.
type ConflictFilesystem struct {
	StorageID    string
	Slug         *string
	MachineID    string
	RecordedPath string
}

// MarkerConflictDetails are the details of MARKER_CONFLICT for reason. The top
// found at foundPath holds markerFile, which names markerID, "" for none. named
// is the Filesystem of that ID, nil for none.
func MarkerConflictDetails(reason, markerFile, foundPath, markerID string, named *ConflictFilesystem) map[string]any {
	details := map[string]any{
		"reason":      reason,
		"marker_path": markerFile,
		"marker_id":   nil,
		"found_path":  foundPath,
	}
	if markerID != "" {
		details["marker_id"] = markerID
	}
	if named != nil {
		details["storage_id"] = named.StorageID
		details["slug"] = optionalSlug(named.Slug)
		details["machine_id"] = named.MachineID
		details["recorded_path"] = named.RecordedPath
	}
	return details
}

// markerMissingConflict is MARKER_CONFLICT with the reason missing: the
// top of the mount holds no marker and record requires its own.
func markerMissingConflict(top TopMarker, record FilesystemRecord) error {
	refusal := markerConflict(reasonMissing, top, nil, nil)
	details := refusal.Details()
	details["storage_id"] = filesystemStorageID(record.ID).String()
	details["slug"] = optionalSlug(record.Slug)
	message := fmt.Sprintf("there is no marker %s, and the Filesystem %s requires its own; mount the right disk, or put the one line back by hand", markerPath(top.Directory), filesystemName(record))

	return apierr.New(apierr.CodeMarkerConflict, message, details)
}

// MarkerNotWritable is MARKER_CONFLICT with the reason not_writable: top holds
// no marker, and the file could not be created there.
func MarkerNotWritable(top TopMarker, cause error) *apierr.Error {
	refusal := markerConflict(reasonNotWritable, top, nil, nil)
	message := fmt.Sprintf("the marker %s could not be created: %v", markerPath(top.Directory), cause)

	return apierr.Wrap(apierr.CodeMarkerConflict, message, refusal.Details(), cause)
}

// markerMissingUnreachable is STORAGE_UNREACHABLE with the reason
// marker_missing: record requires its marker and the top of its mount holds
// none, so the disk mounted there is not known to be the Filesystem's.
func markerMissingUnreachable(top TopMarker, record FilesystemRecord) error {
	message := fmt.Sprintf("the Filesystem %s requires its marker and %s holds none: the disk mounted there is not known to be it", filesystemName(record), markerPath(top.Directory))

	return apierr.New(apierr.CodeStorageUnreachable, message, map[string]any{
		"storage_id": filesystemStorageID(record.ID).String(),
		"reason":     "marker_missing",
	})
}

// notAMount is NOT_A_MOUNT for a folder that is not the top of the mount
// location names.
func NotAMount(folder string, location mounts.Location) error {
	return apierr.New(apierr.CodeNotAMount, fmt.Sprintf("%s is not the top of a mount: it is %s inside the mount at %s", folder, location.Path, location.Point), map[string]any{
		"path":          folder,
		"mount_path":    location.Point,
		"path_in_mount": location.Path,
	})
}

// filesystemOnOtherMachine is ON_OTHER_MACHINE for an operation that reads
// or writes the disk of a Filesystem of another machine.
func filesystemOnOtherMachine(record FilesystemRecord) error {
	machine := extid.NewMachineID(record.Machine.ID).String()
	return apierr.New(apierr.CodeOnOtherMachine, fmt.Sprintf("the Filesystem %s is on the machine %s, not the one this server runs on", filesystemName(record), machine), map[string]any{
		"machine_id": machine,
		"storage_id": filesystemStorageID(record.ID).String(),
	})
}

// recordedPath is the absolute path a Filesystem is recorded at on its
// machine.
func recordedPath(record FilesystemRecord) string {
	if machinePath, ok := record.MachinePath(); ok {
		return machinePath
	}

	return record.CurrentLocator
}

// filesystemName is how a message names a Filesystem: its slug, or when it
// has none the address of its root, its machine's slug and the path it is
// recorded at (machine:/path); its ID where the record gives neither. The
// details of the error carry the ID.
func filesystemName(record FilesystemRecord) string {
	if record.Slug != nil {
		return *record.Slug
	}
	if path, ok := record.MachinePath(); ok && record.Machine.Name != "" {
		return record.Machine.Name + ":" + path
	}

	return filesystemStorageID(record.ID).String()
}

func optionalSlug(slug *string) any {
	if slug == nil {
		return nil
	}

	return *slug
}
