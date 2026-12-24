// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// fileReplacement puts something at path, a file of a listing that was
// moved aside, or leaves nothing there.
type fileReplacement struct {
	name string
	put  func(t *testing.T, path string) error
}

// TestReadOfAnInventoryWhoseFileIsMissingOrADirectory reads the inventory
// in use when its manifest or its files of entries are gone or are
// directories (testReadOfAnInventoryWhoseFileIsReplaced).
func TestReadOfAnInventoryWhoseFileIsMissingOrADirectory(t *testing.T) {
	testReadOfAnInventoryWhoseFileIsReplaced(t, []fileReplacement{
		{"nothing", func(*testing.T, string) error { return nil }},
		{"directory", func(_ *testing.T, path string) error { return os.Mkdir(path, 0o700) }},
	})
}

// testReadOfAnInventoryWhoseFileIsReplaced imports a listing, puts each
// replacement in place of its manifest or of its files of entries, and
// reads the inventory in use on a server that has not opened it yet. Each
// read is refused as one of a listing that cannot be read is
// (Storage.inventory_id): INVENTORY_NOT_USABLE, 409, with the reason
// unreadable and both IDs. No read opens the listing again, so it is not
// UNAVAILABLE, which tells a client to try again.
func testReadOfAnInventoryWhoseFileIsReplaced(t *testing.T, replacements []fileReplacement) {
	t.Helper()
	for _, file := range []struct{ name, pattern string }{
		{"manifest", "manifest.json"},
		{"entries", "data/*.parquet"},
	} {
		for _, replacement := range replacements {
			t.Run(file.name+"/"+replacement.name, func(t *testing.T) {
				home := Home(t.TempDir())
				record := openV1RecordAt(t, home)
				disk, root := record.InventoryFilesystem(t)
				location := swathtest.OneFilesystemListing(t, root)
				imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: location})
				if err != nil {
					t.Fatal(err)
				}
				if !imported.Inventory.InUse {
					t.Fatalf("inventory was not put in use: %+v", imported.Inventory.UseError)
				}

				paths, err := filepath.Glob(filepath.Join(location, filepath.FromSlash(file.pattern)))
				if err != nil || len(paths) == 0 {
					t.Fatalf("files %s of the listing = %v, %v", file.pattern, paths, err)
				}
				for _, path := range paths {
					if err := os.Rename(path, path+".real"); err != nil {
						t.Fatal(err)
					}
					if err := replacement.put(t, path); err != nil {
						t.Fatal(err)
					}
				}

				want := map[string]any{"storage_id": string(disk.ID), "inventory_id": string(imported.Inventory.ID), "reason": "unreadable"}
				serve := wiredServer(t, openV1RecordAt(t, home).backend)
				for _, route := range []string{"entries", "usage", "path-patterns"} {
					status, body := serve(http.MethodGet, "/api/v1/storage/"+string(disk.ID)+"/"+route, "")
					failure, _ := body["error"].(map[string]any)
					if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" || !reflect.DeepEqual(failure["details"], want) {
						t.Errorf("%s = %d %v, want %d INVENTORY_NOT_USABLE with details %v", route, status, failure, http.StatusConflict, want)
					}
				}
			})
		}
	}
}
