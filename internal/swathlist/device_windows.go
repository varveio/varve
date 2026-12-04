// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import "io/fs"

// fileDevice is the device info's file is on, and whether it is known:
// never on Windows, whose file information does not name the volume.
func fileDevice(fs.FileInfo) (uint64, bool) {
	return 0, false
}
