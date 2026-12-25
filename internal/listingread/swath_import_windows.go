// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

func openedDirectoryDevice(opened *os.File) (uint64, bool) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(opened.Fd()), &info); err != nil {
		return 0, false
	}
	return uint64(info.VolumeSerialNumber), true
}

func isNotDirOrNameTooLong(err error) bool {
	return errors.Is(err, windows.ERROR_DIRECTORY) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) ||
		errors.Is(err, windows.ERROR_INVALID_NAME)
}

func isNameTooLong(err error) bool {
	return errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) ||
		errors.Is(err, windows.ERROR_INVALID_NAME)
}

func isUnopenableListingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) ||
		isNotDirOrNameTooLong(err) ||
		errors.Is(err, windows.ERROR_CANT_RESOLVE_FILENAME)
}
