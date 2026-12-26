// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"os"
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

func recordForHomeSwap(t *testing.T) (*v1Record, Home, string) {
	t.Helper()
	return openRecordInside(t)
}

func holdRetentionFiles(t *testing.T, folder string) {
	t.Helper()
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })
}

func substituteListingFolder(t *testing.T, record *v1Record, _ *func() error, folder string) *v1Record {
	t.Helper()
	linkListingFolder(t, folder)
	return record
}
