// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package sqlite

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// mountedAlone reports whether the record at path is itself a mount point,
// so that its folder is not the one its other files are written in. It
// reports false where the kernel does not say.
func mountedAlone(path string) bool {
	record, recordKnown := mountID(path)
	folder, folderKnown := mountID(filepath.Dir(path))

	return recordKnown && folderKnown && record != folder
}

// mountID returns the ID of the mount that holds path.
func mountID(path string) (id uint64, known bool) {
	var stat unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &stat)

	return stat.Mnt_id, err == nil && stat.Mask&unix.STATX_MNT_ID != 0
}
