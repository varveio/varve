// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestLookAtPathSearchesAFolderItMayNotList looks through a folder the
// process may search and not list: a link in it is refused, a folder below
// it keeps its spelling as given, and a folder it may not search is the
// end of the look. Only names opens a folder for reading.
func TestLookAtPathSearchesAFolderItMayNotList(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may list and search every folder")
	}
	root := t.TempDir()
	private := filepath.Join(root, "private")
	locked := filepath.Join(root, "locked")
	for _, folder := range []string{filepath.Join(private, "data"), locked} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(root, filepath.Join(private, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(locked, "link")); err != nil {
		t.Fatal(err)
	}
	for folder, mode := range map[string]os.FileMode{private: 0o311, locked: 0o600} {
		if err := os.Chmod(folder, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(folder, 0o755) })
	}

	_, err := lookAtPath(t.Context(), nativeLook{}, root, "private/link")
	assertAPIErrorCode(t, err, "INVALID_PATH")
	for _, path := range []string{"private/data/more", "locked/link"} {
		if got, err := lookAtPath(t.Context(), nativeLook{}, root, path); err != nil || got != path {
			t.Fatalf("look at %q = %q, %v", path, got, err)
		}
	}

	opened, err := nativeLook{}.openSearchRoot(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	names, err := nativeLook{}.names(opened)
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"locked", "private"}) {
		t.Fatalf("names = %v, %v", names, err)
	}
}
