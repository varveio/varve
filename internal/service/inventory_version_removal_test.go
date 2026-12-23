// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestRemovingARefreshedInventoryRemovesItsVersions refreshes data into
// the inventory in use, as a new version of it, and then removes that
// inventory each way one goes: deleted once another is in use, dropped by
// the retention of a later listing, and with its storage. Nothing is left
// of it: neither a file beside its folder nor the folder.
func TestRemovingARefreshedInventoryRemovesItsVersions(t *testing.T) {
	removals := map[string]func(t *testing.T, record versionedRecord, id string){
		"deleteInventory": func(t *testing.T, record versionedRecord, id string) {
			record.list(t)
			if status, answer := record.lister.serve(http.MethodDelete, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
				t.Fatalf("deleteInventory = %d %v", status, answer)
			}
		},
		"retention": func(t *testing.T, record versionedRecord, id string) {
			record.list(t)
			record.list(t)
			record.lister.closeLister(t)
			if status, answer := record.lister.serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
				t.Fatalf("getInventory after two later listings = %d %v, want it dropped", status, answer)
			}
		},
		"deleteStorage": func(t *testing.T, record versionedRecord, id string) {
			if status, answer := record.lister.serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusOK {
				t.Fatalf("deleteStorage = %d %v", status, answer)
			}
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			record := newVersionedRecord(t)
			listed := record.handle(t)
			record.write(t, "data/new.txt", 3)
			record.refresh(t, "data", storage.PathRefreshRequest{})
			if versioned := record.handle(t); versioned.ManifestSHA256 == listed.ManifestSHA256 {
				t.Fatalf("the refresh of data wrote no version: %+v", versioned)
			}

			remove(t, record, record.current)

			if _, err := os.Lstat(listed.Location); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the inventory's folder after %s: %v, want it gone", name, err)
			}
			storageFolder := filepath.Dir(listed.Location)
			if left := swathtest.FilesOf(swathtest.FilesUnder(t, record.lister.home.InventoriesDirectory()), record.current); len(left) != 0 {
				t.Fatalf("files of the inventory after %s: %q, want none", name, left)
			}
			if name == "deleteStorage" {
				if _, err := os.Lstat(storageFolder); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("the storage's folder after deleteStorage: %v, want it gone", err)
				}
			}
			if id := extid.NewInventoryID(*listed.InventoryID).String(); id != record.current {
				t.Fatalf("the inventory refreshed is %s, want %s", id, record.current)
			}
		})
	}
}
