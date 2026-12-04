// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !unix && !windows

package sqlite

import "os"

// linkCount reports no link count: os.Lstat gives none on these platforms.
func linkCount(os.FileInfo) (uint64, bool) {
	return 0, false
}
