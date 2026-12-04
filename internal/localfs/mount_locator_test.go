// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

// These tests require a mount lookup and Unix search permission bits.
package localfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestLocateMountFollowsNoAncestorSymlink finds the mount of a real folder,
// and fails for a spelling of it through an ancestor symlink, as an
// ancestor replaced by a symlink after inspection would be.
func TestLocateMountFollowsNoAncestorSymlink(t *testing.T) {
	ctx := context.Background()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(real, "a", "b")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	testtemp.Symlink(t, real, link)

	if _, err := locateMount(ctx, folder); err != nil {
		t.Fatalf("mount of a real folder = %v", err)
	}
	if location, err := locateMount(ctx, filepath.Join(link, "a", "b")); err == nil {
		t.Fatalf("mount through an ancestor symlink = %+v, want a refusal", location)
	}
}

// TestLocateMountThroughASearchOnlyAncestor finds the mount of a folder
// below an ancestor this process may search but not read.
func TestLocateMountThroughASearchOnlyAncestor(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ancestor := filepath.Join(real, "search-only")
	folder := filepath.Join(ancestor, "folder")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.SearchOnly(t, ancestor)

	if _, err := locateMount(context.Background(), folder); err != nil {
		t.Fatalf("mount below a search-only ancestor = %v", err)
	}
}
