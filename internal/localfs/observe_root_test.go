// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestRequireRootReadsOnlyTheDirectoryFoundThere binds a source to a
// folder found as one directory, and replaces the folder by another of
// the same name before the read, as a disk unmounted and another put at
// its path would be: the read refuses the root it opens (ErrRootChanged)
// and reads nothing, while a read of the directory found reads it.
func TestRequireRootReadsOnlyTheDirectoryFoundThere(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "disk")
	mustMkdir(t, root)
	writeFile(t, filepath.Join(root, "a"), []byte("one"))
	found := directoryTop(t, root)

	bound := mustBindSource(t, root)
	bound.RequireRoot(found)
	results, err := observation.ObserveMany(context.Background(), bound, observation.Target{}, []string{""}, observation.Limits{})
	if err != nil || len(results) != 1 || !results[0].Meaningful {
		t.Fatalf("read of the directory found = %+v, %v", results, err)
	}

	if err := os.Rename(root, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, root)
	_, err = observation.ObserveMany(context.Background(), bound, observation.Target{}, []string{""}, observation.Limits{})
	if !errors.Is(err, ErrRootChanged) {
		t.Fatalf("read of another directory at the path: err = %v, want ErrRootChanged", err)
	}
}

// directoryTop is the identity of the directory at path, as a top read
// there gives it.
func directoryTop(t *testing.T, path string) storage.TopMarker {
	t.Helper()

	opened, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	info, err := statFile(int(opened.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return storage.TopMarker{Directory: path, Device: info.Device, Inode: info.Inode}
}
