// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package listingread

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

func openedDirectoryDevice(opened *os.File) (uint64, bool) {
	info, err := opened.Stat()
	if err != nil {
		return 0, false
	}
	return fileDevice(info)
}

func isNotDirOrNameTooLong(err error) bool {
	return errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG)
}

func isNameTooLong(err error) bool {
	return errors.Is(err, syscall.ENAMETOOLONG)
}

func isUnopenableListingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, syscall.ELOOP) ||
		errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, syscall.ENAMETOOLONG)
}
