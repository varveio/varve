// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"
)

// recordForHomeSwap captures the own-folder writer from a real directory
// before it is moved. On Windows the fixture keeps its open database
// outside that directory so SQLite's handles cannot block the move.
func recordForHomeSwap(t *testing.T) (*v1Record, Home, string) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "outer")
	home := Home(filepath.Join(parent, homeName))
	if err := os.MkdirAll(filepath.Dir(home.DatabasePath()), 0o700); err != nil {
		t.Fatal(err)
	}

	backend, closeRecord, err := OpenBackendWith(t.Context(), Home(t.TempDir()), "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	backend.FilesystemAdded = newOwnFolders(home, backend.Service, nil).FilesystemAdded
	return v1Over(t, backend, home), home, parent
}
