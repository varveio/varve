// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// registered reports whether path is a registered path of the storage
// slug names, as the record reads it now.
func (record *listerRecord) registered(t *testing.T, slug, path string) bool {
	t.Helper()
	status, answer := record.serve(http.MethodGet, "/api/v1/storage/"+slug, "")
	if status != http.StatusOK {
		t.Fatalf("getStorage %s = %d %v", slug, status, answer)
	}
	id, err := extid.ParseStorageID(answer["id"].(string))
	if err != nil {
		t.Fatal(err)
	}

	state, err := record.backend.Store.GetMetadataState(t.Context(), id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	return state.Registration != nil
}

// TestReaddingTheRemovedHolderRegistersNoInventoriesFolder removes with
// force, through the production backend, the Filesystem that holds the
// home after it listed itself, with a person's note in the inventory's
// folder: the note stays, and with it the storage's folder and
// inventories. Added again, the record has no inventory, so the home and
// db are registered and none of the folders under inventories is, nor
// inventories itself (updateStorage, Varve's folders for inventories:
// inventories is due only while an inventory folder is).
func TestReaddingTheRemovedHolderRegistersNoInventoriesFolder(t *testing.T) {
	record := newListerRecord(t)
	id, folder := record.CompletedListing(t)
	writeNote(t, folder)
	storageID := filepath.Base(filepath.Dir(folder))

	inventories := "home/inventories"
	storageFolder := inventories + "/" + storageID
	own := []string{inventories, storageFolder, storageFolder + "/" + id}
	for _, path := range own {
		if !record.registered(t, "work", path) {
			t.Fatalf("%s is not registered before the removal", path)
		}
	}

	if status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusOK {
		t.Fatalf("deleteStorage = %d %v", status, answer)
	}
	want := []string{storageID + "/" + id + "/" + noteName}
	if got := record.inventoryFiles(t); !slices.Equal(got, want) {
		t.Fatalf("files left = %q, want %q", got, want)
	}

	body := `{"slug": "work", "kind": "filesystem", "settings": {"path": ` + swathtest.JsonFilesystemPath(record.work) + `}}`
	if status, answer := record.serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add work again: %d %v", status, answer)
	}
	for _, path := range []string{"home", "home/db"} {
		if !record.registered(t, "work", path) {
			t.Fatalf("%s is not registered after work is added again", path)
		}
	}
	for _, path := range own {
		if record.registered(t, "work", path) {
			t.Fatalf("%s is registered after work is added again, with no inventory in the record", path)
		}
	}
	if _, err := os.Lstat(filepath.Join(record.home.InventoriesDirectory(), storageID, id, noteName)); err != nil {
		t.Fatalf("the note: %v", err)
	}
}

// TestAFailedRemovalLeavesRowsAndFiles removes with force, through the
// production backend, the Filesystem that holds the home after it listed
// itself, while a trigger aborts the statement that deletes the storage,
// after the registrations of its own folders were deleted in the same
// transaction: the removal fails, and the storage, its inventory, those
// registrations and every file under inventories are as they were.
func TestAFailedRemovalLeavesRowsAndFiles(t *testing.T) {
	record := newListerRecord(t)
	id, folder := record.CompletedListing(t)
	if runtime.GOOS == "windows" {
		record.closeLister(t)
	}
	writeNote(t, folder)
	storageID := filepath.Base(filepath.Dir(folder))
	own := []string{"home/inventories", "home/inventories/" + storageID, "home/inventories/" + storageID + "/" + id}
	files := record.inventoryFiles(t)

	db, err := sql.Open("sqlite", record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	trigger := `CREATE TRIGGER hold_removal BEFORE DELETE ON storage_resources BEGIN SELECT RAISE(ABORT, 'held'); END`
	if _, err := db.ExecContext(t.Context(), trigger); err != nil {
		t.Fatal(err)
	}

	if status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusInternalServerError {
		t.Fatalf("deleteStorage = %d %v, want 500", status, answer)
	}
	if status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
		t.Fatalf("getInventory after the failed removal = %d %v", status, answer)
	}
	for _, path := range own {
		if !record.registered(t, "work", path) {
			t.Fatalf("%s is not registered after the failed removal", path)
		}
	}
	if got := record.inventoryFiles(t); !slices.Equal(got, files) {
		t.Fatalf("files after the failed removal = %q, want %q", got, files)
	}
}
