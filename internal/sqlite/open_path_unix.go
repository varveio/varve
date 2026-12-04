// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sqlite

import "os"

const nativeRecordPathFlavor = posixRecordPath

func linkedRecordFolder(mode os.FileMode) bool {
	return mode&os.ModeSymlink != 0
}
