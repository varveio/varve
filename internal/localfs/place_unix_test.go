// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// TestSearchOpensAFolderItMayNotList passes through a folder the process
// may search and not list, and still refuses a symlink below it.
func TestSearchOpensAFolderItMayNotList(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may list and search every folder")
	}
	root := t.TempDir()
	searchOnlyFolder := filepath.Join(root, "search-only")
	target := filepath.Join(searchOnlyFolder, "data")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(searchOnlyFolder, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(searchOnlyFolder, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(searchOnlyFolder, 0o755) })

	opened, err := nativeOperations{}.openRoot(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()

	searchOnly, err := openSearchAt(int(opened.Fd()), "search-only")
	if err != nil {
		t.Fatalf("open a search-only folder: %v", err)
	}
	defer searchOnly.Close()

	data, err := openSearchAt(int(searchOnly.Fd()), "data")
	if err != nil {
		t.Fatalf("open a folder through a search-only folder: %v", err)
	}
	data.Close()

	// A no-follow directory open of a symlink fails with ENOTDIR on Linux
	// and may fail with ELOOP on macOS.
	link, err := openSearchAt(int(searchOnly.Fd()), "link")
	if err == nil {
		link.Close()
	}
	if !errors.Is(err, unix.ENOTDIR) && !errors.Is(err, unix.ELOOP) {
		t.Fatalf("open a symlink through a search-only folder: error %v, want ENOTDIR or ELOOP", err)
	}
}
