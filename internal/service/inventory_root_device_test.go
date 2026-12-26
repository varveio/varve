// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestFilesystemInventoryEmptyFolderIsNoNestedMount refreshes, from the
// built-in swath's listing, a Filesystem whose listing entered no folder:
// its root holds empty folders, with or without files beside them. The
// listing has no folder row with a listed child. An empty folder on the
// root's device is a plain folder: putting the listing in use observes the
// root full, a refresh of the folder that requires full coverage succeeds,
// and both are observed full, with no nested mount.
func TestFilesystemInventoryEmptyFolderIsNoNestedMount(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"beside files":       {"a": "abc", "b": "defgh"},
		"only empty folders": nil,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			selected := openV1Record(t)
			id, root := selected.InventoryFilesystemID(t)
			for file, content := range files {
				if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, folder := range []string{"empty", "other"} {
				if err := os.Mkdir(filepath.Join(root, folder), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			registerUnobserved(t, selected, id, []string{"empty"})
			listInUse(t, selected, id)

			request := swathtest.From(storage.EntrySourceInventory)
			request.RequireFull = new(true)
			refreshPaths(ctx, t, selected, id, request, "empty")

			for _, path := range []string{"", "empty"} {
				assertObserved(t, "observation of "+path, observationOf(t, selected, id, path), observation.CoverageFull, exclusions{})
			}
		})
	}
}

// TestOtherMachineFilesystemInventoryRootDeviceUnknown refreshes, from its
// listing, a Filesystem recorded on another machine whose listing shows no
// device for the root: the root holds only empty folders. The same path on
// this server is not that Filesystem's root, so nothing opens it, the
// root's device stays unknown and the folder is observed truncated for an
// I/O error.
func TestOtherMachineFilesystemInventoryRootDeviceUnknown(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	for _, folder := range []string{"empty", "other"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	listInUse(t, selected, id)

	db, err := sql.Open("sqlite", selected.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, id.Payload, "laptop")
	// Register empty unobserved after moving the Filesystem to another machine
	// so refreshPaths tests the other-machine inventory read directly rather
	// than competing against a prior same-window full observation.
	registerUnobserved(t, selected, id, []string{"empty"})

	refreshPaths(ctx, t, selected, id, swathtest.From(storage.EntrySourceInventory), "empty")
	assertObserved(t, "observation of empty", observationOf(t, selected, id, "empty"), observation.CoverageTruncated, exclusions{IOError: 1})
}
