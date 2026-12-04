// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

// These helpers read Unix allocated blocks for the live fixtures.
package localfs

import (
	"errors"
	"os"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"golang.org/x/sys/unix"
)

func assertAPIErrorCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code {
		t.Fatalf("error = %v", err)
	}
}

// onDisk is the space the paths take on disk (st_blocks × 512), the bytes a
// Filesystem walk reports; it depends on the test host's filesystem.
func onDisk(t *testing.T, paths ...string) int64 {
	t.Helper()

	var total int64
	for _, path := range paths {
		var value unix.Stat_t
		if err := unix.Lstat(path, &value); err != nil {
			t.Fatal(err)
		}
		total += value.Blocks * 512
	}
	return total
}

func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()

	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
}
