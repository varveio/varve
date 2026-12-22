// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"os"

	"github.com/varveio/varve/internal/mounts"
)

// MarkerState is what a directory's .varveio-fs was found to be.
type MarkerState int

const (
	// MarkerAbsent means the opened directory has no .varveio-fs entry.
	MarkerAbsent MarkerState = iota
	// MarkerNamed means the marker parsed and names an ID.
	MarkerNamed
	// MarkerUnreadable means the marker is a symlink, is not a regular file,
	// or does not parse.
	MarkerUnreadable
	// MarkerNotInspected means opening or reading the marker failed for
	// another reason, such as permission or I/O. It is never evidence that
	// a volume is gone.
	MarkerNotInspected
)

// TopMarker is one directory opened one component at a time without
// following a symlink, the mount it is on, and its marker. The marker is
// read only when the directory is the top of its mount.
type TopMarker struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	// Directory is the absolute directory that was opened.
	Directory string
	// Location is the mount the directory is on and its path within it.
	Location mounts.Location
	// Device and Inode identify the opened directory.
	Device uint64
	Inode  uint64
	// Marker is the absolute path of the directory's marker file.
	Marker string
	// State is the marker's state; it is MarkerAbsent and unread when the
	// directory is not the top of its mount.
	State MarkerState
	// ID is the qualified fs_… ID the marker names, for MarkerNamed.
	ID string
	// Problem is the error that made the marker unreadable or not
	// inspected.
	Problem error
}

// Top reports whether the directory is the top of the mount it is on.
func (top TopMarker) Top() bool {
	return top.Location.Top()
}

// SameDirectory reports whether two opened directories are one directory.
func (top TopMarker) SameDirectory(other TopMarker) bool {
	return top.Device == other.Device && top.Inode == other.Inode
}

// ErrDirectoryUnreachable reports a directory that does not exist, or a
// path through something that is not a directory: the place is gone.
var ErrDirectoryUnreachable = errors.New("directory does not exist")

// ErrDirectoryNotInspected reports a directory that could not be opened for
// another reason, such as permission or I/O. It is never evidence that a
// place is gone.
var ErrDirectoryNotInspected = errors.New("directory could not be inspected")

// ErrNotMountTop reports a marker write at a directory that is not the top
// of its mount, where a marker would not count.
var ErrNotMountTop = errors.New("directory is not the top of a mount")

// ErrMarkerExists reports an exclusive marker write that found a file
// already there.
var ErrMarkerExists = errors.New("marker already exists")

// MarkerDisk reads and writes markers at the tops of mounts on the server's
// machine. Each call opens the directory one component at a time without
// following a symlink, locates its mount on that opened directory, and reads
// or writes the marker relative to it.
type MarkerDisk interface {
	// ReadTop opens directory and reads its marker when it is the top of a
	// mount. A directory that is gone is ErrDirectoryUnreachable, one that
	// cannot be opened otherwise ErrDirectoryNotInspected; a failed mount
	// lookup is returned as it is (mounts.ErrNoLookup where
	// there is no lookup).
	ReadTop(ctx context.Context, directory string) (TopMarker, error)
	// CreateMarker opens directory, requires it to be the top of a mount,
	// and of the mount identified by mount unless mount is "", and creates
	// its marker naming id exclusively; a directory that is not that top is
	// ErrNotMountTop and a file already there is ErrMarkerExists. It returns
	// what it opened.
	CreateMarker(ctx context.Context, directory, mount, id string) (TopMarker, error)
	// OpenTop opens directory, finds its mount and reads its marker when it
	// is the top of that mount, as ReadTop does, and keeps the inspected
	// directory open.
	OpenTop(ctx context.Context, directory string) (OpenedTop, error)
	// OpenReadTop opens directory readable, finds its mount and reads its
	// marker when it is the top of that mount, and returns the opened
	// directory handle for live reads below it.
	OpenReadTop(ctx context.Context, directory string) (*os.File, TopMarker, error)
	// SyncMarker opens directory, requires its marker to name id, and
	// syncs the marker and then the directory, so the marker and its name
	// last; a marker naming another ID, or not one, is ErrMarkerChanged.
	SyncMarker(ctx context.Context, directory, id string) error
}

// OpenedTop is a directory held open since its marker was inspected.
type OpenedTop interface {
	// Marker is what the inspection found.
	Marker() TopMarker
	// Close closes the directory.
	Close() error
}

// ErrMarkerChanged reports a marker that names another ID than when it was
// inspected.
var ErrMarkerChanged = errors.New("the marker changed since it was inspected")
