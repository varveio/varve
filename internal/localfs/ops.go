// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"os"
	"path/filepath"

	swathlocal "github.com/varveio/swath/source/local"
)

type fileMode uint8

const (
	modeOther fileMode = iota
	modeRegular
	modeDirectory
	modeSymlink
)

// fileMetadata is what varve keeps of a stat: the kind, the device, the
// space on disk and the size when the platform supplies those facts.
type fileMetadata struct {
	Mode      fileMode
	Device    uint64
	Inode     uint64
	Allocated int64
	Size      int64
}

type directory interface {
	Close() error
	Fd() uintptr
}

type fileOperations interface {
	openRoot(context.Context, string) (directory, error)
	stat(directory) (fileMetadata, error)
	statAt(directory, string) (fileMetadata, error)
}

// OpenDirectory opens the absolute directory path for reading, one
// component at a time from the root, as a refresh opens a Filesystem's
// root: no component is followed through a symlink, and on Windows only a
// verified volume mount point is crossed. The path is cleaned first, and
// on Windows a UNC anchor that is no ordinary server and share is refused
// before any open (directoryPath). A refused link matches listing.ErrLink,
// and an entry that is not a directory listing.ErrNotDirectory.
func OpenDirectory(ctx context.Context, path string) (*os.File, error) {
	path, err := directoryPath(path)
	if err != nil {
		return nil, err
	}
	return swathlocal.OpenDirectory(ctx, path)
}

// SearchableFolder reports whether the folder at relative below
// directory, "" for directory itself, opens as a directory one component
// at a time from the filesystem root, through descriptors, for search
// only and following no symlink (OpenSearchDirectory): search permission
// is enough.
func SearchableFolder(ctx context.Context, directory, relative string) bool {
	target := directory
	if relative != "" {
		target = filepath.Join(directory, filepath.FromSlash(relative))
	}
	opened, err := OpenSearchDirectory(ctx, target)
	if err != nil {
		return false
	}
	_ = opened.Close()
	return true
}

// OpenSearchDirectory is OpenDirectory, except that it opens the last
// directory for search only, so a directory the process may enter but not
// list opens.
func OpenSearchDirectory(ctx context.Context, path string) (*os.File, error) {
	path, err := directoryPath(path)
	if err != nil {
		return nil, err
	}
	return swathlocal.OpenSearchDirectory(ctx, path)
}
