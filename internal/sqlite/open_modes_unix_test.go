// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"path/filepath"
	"testing"
)

func TestOpenUsesPrivateUnixModes(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(directory, "varve.db")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	assertMode(t, directory, 0o700)
	assertMode(t, path, 0o600)
}

func checkReadOnlyModes(t *testing.T, path string) {
	t.Helper()
	assertMode(t, path, 0o400)
	assertMode(t, path+"-wal", 0o400)
	assertMode(t, path+"-shm", 0o400)
}

// Leave the WAL read-only to exercise SQLite adapter sidecar repair on Unix.
func restoreWALBeforeWrite(func()) {}
