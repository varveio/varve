// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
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
