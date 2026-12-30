// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
)

// UnreachableFilesystemReason identifies why a local marker check refused the root.
type UnreachableFilesystemReason string

// Reasons returned by a local Filesystem reachability check.
const (
	UnreachableNotAMount        UnreachableFilesystemReason = "not_a_mount"
	UnreachableMarkerMissing    UnreachableFilesystemReason = "marker_missing"
	UnreachableMarkerOther      UnreachableFilesystemReason = "marker_other"
	UnreachableMarkerUnreadable UnreachableFilesystemReason = "marker_unreadable"
)

// errNotReachable is FILESYSTEM_NOT_REACHABLE for a Filesystem that expects
// its marker and does not hold it.
func errNotReachable(record FilesystemRecord, top TopMarker, reason UnreachableFilesystemReason) error {
	details := map[string]any{
		"storage_id": filesystemStorageID(record.ID).String(),
		"locator":    record.CurrentLocator,
		"marker":     top.Marker,
		"reason":     string(reason),
	}
	message := "Filesystem is not reachable at its path: its marker is missing"
	switch reason {
	case UnreachableMarkerOther:
		details["marker_id"] = top.ID
		message = "Filesystem is not reachable at its path: its marker names another Filesystem"
	case UnreachableMarkerUnreadable:
		message = "Filesystem is not reachable at its path: its marker cannot be read"
	case UnreachableNotAMount:
		message = "Filesystem is not reachable at its path: it is not the top of a mount"
	}

	return apierr.New(apierr.CodeFilesystemNotReachable, message, details)
}

// markerPath is the path of the marker of directory: joined with the
// native separator when directory is a native Windows path, and with "/"
// otherwise, as on Unix or for a Filesystem of another machine.
func markerPath(directory string) string {
	if filepath.VolumeName(directory) != "" {
		return filepath.Join(directory, MarkerFileName)
	}
	if directory == "/" {
		return "/" + MarkerFileName
	}

	return directory + "/" + MarkerFileName
}

// MarkerFileName is the name of the marker file, .varveio-fs.
const MarkerFileName = ".varveio-fs"

// ReachableRoot is a Filesystem's root as the check before a read found it:
// whether a check applied and the device of the root it opened.
type ReachableRoot struct {
	// Checked is false for a Filesystem that expects no marker, a Bucket,
	// or a Filesystem of another machine: nothing was checked.
	Checked bool
	// Device is the device of the opened root.
	Device   uint64
	volumeID *VolumeID

	record FilesystemRecord
}

// ListingSupport is what an InventoryLister asks of the service of its record
// (*Service) before it lists a storage.
type ListingSupport interface {
	CheckReachableRecord(ctx context.Context, record FilesystemRecord) (ReachableRoot, error)
	Placement() Placement
	CheckListingRead(ctx context.Context, location string) error
}

// CheckReachable checks, before its disk is read, that a Filesystem of the
// record's own machine that expects a marker is reachable: its locator,
// opened component by component, is still the top of a mount and its
// marker, read relative to that opened directory, names it. Anything else
// is FILESYSTEM_NOT_REACHABLE. A Filesystem that expects no marker gets no
// check.
func (s *Service) CheckReachable(ctx context.Context, id extid.StorageID) (ReachableRoot, error) {
	if s == nil || id.Type != extid.Filesystem {
		return ReachableRoot{}, nil
	}
	record, err := s.repository.GetFilesystemByID(ctx, id.Payload)
	if errors.Is(err, ErrFilesystemNotFound) {
		return ReachableRoot{}, nil
	}
	if err != nil {
		return ReachableRoot{}, err
	}

	return s.CheckReachableRecord(ctx, record)
}

// CheckReachableRecord is CheckReachable for a record already read. It
// opens the place that record names and no other, so a caller that screened
// the place first checks the place it screened.
func (s *Service) CheckReachableRecord(ctx context.Context, record FilesystemRecord) (ReachableRoot, error) {
	if !record.OnRecordMachine || !record.MarkerExpected {
		return ReachableRoot{}, nil
	}
	if s.markers == nil {
		// A server that cannot read the marker refuses rather than read a
		// disk that may not be the Filesystem's.
		return ReachableRoot{}, apierr.New(apierr.CodeUnavailable, "this server cannot check the Filesystem's marker before reading its disk", map[string]any{"storage_id": filesystemStorageID(record.ID).String()})
	}
	directory, err := locatorDirectory(record.CurrentLocator)
	if err != nil {
		return ReachableRoot{}, err
	}

	return checkReachableTop(ctx, record, directory, s.markers.ReadTop)
}

// CheckLiveReachable checks, before a live read lists record's disk, that
// the Filesystem is mounted at its recorded locator and, when
// record.MarkerExpected, holds its own marker; a Filesystem that expects
// none must still be the top of a mount there. record is a Filesystem of
// this machine (FilesystemRecord.OnRecordMachine): the caller checks that
// first, as this checks the locator's directory on the local disk.
//
// readTop is called once, with that directory, and keeps MarkerDisk.ReadTop's
// contract: ErrDirectoryUnreachable for a directory that is gone,
// ErrDirectoryNotInspected for one that cannot be opened otherwise, and
// mounts.ErrNoLookup where there is no mount lookup, which passes the check
// unexamined. A caller that keeps what readTop opened reads it only when
// the check passes. A place that is not the Filesystem's is
// FILESYSTEM_NOT_REACHABLE; a top that could not be read is answered as
// such, and ctx's error as it is.
func CheckLiveReachable(ctx context.Context, record FilesystemRecord, readTop func(context.Context, string) (TopMarker, error)) error {
	directory, err := locatorDirectory(record.CurrentLocator)
	if err != nil {
		return err
	}
	if record.MarkerExpected {
		_, err := checkReachableTop(ctx, record, directory, readTop)
		return err
	}

	// An unmarked Filesystem still has to be mounted at its recorded root.
	top, err := readTop(ctx, directory)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, mounts.ErrNoLookup):
		return nil
	case errors.Is(err, ErrDirectoryUnreachable):
		return errNotReachable(record, TopMarker{Marker: markerPath(directory)}, UnreachableNotAMount)
	case err != nil:
		return errReadTop(directory, err)
	case !top.Top():
		return errNotReachable(record, top, UnreachableNotAMount)
	}

	return nil
}

func checkReachableTop(ctx context.Context, record FilesystemRecord, directory string, readTop func(context.Context, string) (TopMarker, error)) (ReachableRoot, error) {
	top, err := readTop(ctx, directory)
	switch {
	case ctx.Err() != nil:
		return ReachableRoot{}, ctx.Err()
	case errors.Is(err, ErrDirectoryUnreachable):
		return ReachableRoot{}, errNotReachable(record, TopMarker{Marker: markerPath(directory)}, UnreachableMarkerMissing)
	case errors.Is(err, mounts.ErrNoLookup):
		return ReachableRoot{}, nil
	case errors.Is(err, ErrDirectoryNotInspected):
		return ReachableRoot{}, errNotReachable(record, TopMarker{Marker: markerPath(directory)}, UnreachableMarkerUnreadable)
	case err != nil:
		return ReachableRoot{}, errReadTop(directory, err)
	}
	if reason := TopUnreachable(top, filesystemStorageID(record.ID).String(), true); reason != "" {
		return ReachableRoot{}, errNotReachable(record, top, reason)
	}

	return ReachableRoot{Checked: true, Device: top.Device, volumeID: top.VolumeID, record: record}, nil
}

// TopUnreachable is why top is not the disk of the Filesystem id, "" when it
// is: the top of a mount whose marker names id. Unless markerRequired, a top
// that holds no marker is that disk too.
func TopUnreachable(top TopMarker, id string, markerRequired bool) UnreachableFilesystemReason {
	switch {
	case !top.Top():
		return UnreachableNotAMount
	case top.State == MarkerNamed && top.ID == id:
		return ""
	case top.State == MarkerNamed:
		return UnreachableMarkerOther
	case top.State == MarkerAbsent && markerRequired:
		return UnreachableMarkerMissing
	case top.State == MarkerAbsent:
		return ""
	default:
		return UnreachableMarkerUnreadable
	}
}

// RecheckReachable checks again, before a result read from the disk is
// published, that the Filesystem is still reachable on the device the
// first check opened. A volume swapped in between is
// FILESYSTEM_NOT_REACHABLE; one swapped out and back passes.
func (s *Service) RecheckReachable(ctx context.Context, first ReachableRoot) error {
	if !first.Checked {
		return nil
	}
	again, err := s.CheckReachable(ctx, filesystemStorageID(first.record.ID))
	if err != nil {
		return err
	}
	if again.Checked && (again.Device != first.Device || DifferentVolumeID(first.volumeID, again.volumeID)) {
		return ErrVolumeChanged(first.record, again.Device)
	}

	return nil
}

// ErrVolumeChanged is FILESYSTEM_NOT_REACHABLE for a Filesystem whose root
// is on another device than the check before the read found.
func ErrVolumeChanged(record FilesystemRecord, device uint64) error {
	return apierr.New(apierr.CodeFilesystemNotReachable, "Filesystem is not reachable at its path: the volume there changed while it was read", map[string]any{
		"storage_id": filesystemStorageID(record.ID).String(),
		"locator":    record.CurrentLocator,
		"reason":     "volume_changed",
	})
}

// errReadTop maps a failure to read the top at directory: a place that
// could not be inspected is named with its marker's path, and is never taken for a place that is gone; any other
// failure is a failed mount lookup.
func errReadTop(directory string, err error) error {
	if errors.Is(err, ErrDirectoryNotInspected) {
		return apierr.Wrap(apierr.CodeInvalidRequest, "a place could not be inspected", map[string]any{
			"marker": markerPath(directory),
			"reason": err.Error(),
		}, err)
	}

	return errMountsUnreadable(err)
}
