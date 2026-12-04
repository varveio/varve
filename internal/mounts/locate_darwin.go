// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package mounts

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Locate returns where opened, the directory at the absolute path
// directory with no symlink in it, is: the volume fstatfs reports for it,
// and its path within that volume. The path is spelled from the one the
// system reports for the opened directory, so on a volume that ignores
// case it is the disk's spelling, not the one in directory. A directory
// beneath a firmlink of the boot disk is a folder of the Data volume. The
// spelling is confirmed against the opened directory's identity, and one
// that names another directory is ErrUnverified.
func Locate(ctx context.Context, opened *os.File, directory string) (Location, error) {
	descriptor := int(opened.Fd())
	var volume unix.Statfs_t
	if err := unix.Fstatfs(descriptor, &volume); err != nil {
		return Location{}, fmt.Errorf("inspect folder: %w", err)
	}
	var identity unix.Stat_t
	if err := unix.Fstat(descriptor, &identity); err != nil {
		return Location{}, fmt.Errorf("inspect folder: %w", err)
	}
	point := unix.ByteSliceToString(volume.Mntonname[:])
	firmlinks, err := readFirmlinkPairs()
	if err != nil {
		return Location{}, err
	}
	if err := ctx.Err(); err != nil {
		return Location{}, err
	}

	reportedPath := func(string) (string, error) {
		reported, err := descriptorPath(descriptor)
		// The descriptor is a bare number: keep opened, which owns it,
		// from being closed before F_GETPATH has read it.
		runtime.KeepAlive(opened)
		return reported, err
	}
	relative, err := locateOnVolume(point, directory, firmlinks, reportedPath, func(spelling string) bool {
		var spelled unix.Stat_t
		if err := unix.Lstat(spelling, &spelled); err != nil {
			return false
		}
		return spelled.Dev == identity.Dev && spelled.Ino == identity.Ino
	})
	if err != nil {
		return Location{}, err
	}

	mount := fmt.Sprintf("%x:%x", uint32(volume.Fsid.Val[0]), uint32(volume.Fsid.Val[1]))
	return Location{Point: point, Path: relative, Mount: mount}, nil
}

// descriptorPath is the path the system reports for the open descriptor
// (fcntl F_GETPATH): the disk's spelling of every component.
func descriptorPath(descriptor int) (string, error) {
	buffer := make([]byte, unix.PathMax)
	// x/sys/unix exports no fcntl that takes a buffer, so this one is a
	// raw system call.
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(descriptor), unix.F_GETPATH, uintptr(unsafe.Pointer(&buffer[0])))
	if errno != 0 {
		return "", errno
	}

	return unix.ByteSliceToString(buffer), nil
}

// readFirmlinkPairs reads /usr/share/firmlinks; a Mac without it has none.
func readFirmlinkPairs() ([]Firmlink, error) {
	data, err := os.ReadFile(firmlinksPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return ParseFirmlinkPairs(string(data)), nil
}
