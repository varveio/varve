// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"testing"

	"golang.org/x/sys/unix"
)

// spaceOnDisk is the space a path takes on disk (st_blocks × 512), the bytes
// a Filesystem walk reports; it depends on the test host's filesystem.
func spaceOnDisk(t *testing.T, path string) int64 {
	t.Helper()

	var value unix.Stat_t
	if err := unix.Lstat(path, &value); err != nil {
		t.Fatal(err)
	}
	return value.Blocks * 512
}
