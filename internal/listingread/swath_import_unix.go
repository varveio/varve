// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package listingread

import "os"

func openedDirectoryDevice(opened *os.File) (uint64, bool) {
	info, err := opened.Stat()
	if err != nil {
		return 0, false
	}
	return fileDevice(info)
}
