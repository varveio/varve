// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package dropoff

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/varveio/varve/internal/localfs"
)

// checkFolderOwner verifies that the open drop-offs folder top is a real
// directory owned by the current effective user ID.
func checkFolderOwner(top *localfs.Folder) error {
	info, err := top.Stat()
	if err != nil {
		return err
	}
	return checkOwnerInfo(info, os.Geteuid())
}

// checkOwnerInfo verifies that info describes a directory owned by wantUID.
func checkOwnerInfo(info fs.FileInfo, wantUID int) error {
	if !info.IsDir() {
		return localfs.ErrNotFolder
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: cannot determine folder owner", ErrNotOwned)
	}
	if stat.Uid != uint32(wantUID) {
		return fmt.Errorf("%w: owned by uid %d, want %d", ErrNotOwned, stat.Uid, wantUID)
	}
	return nil
}
