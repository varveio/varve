// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// newDeleteRecord is the record of newStorageRecord with its home in
// .varve inside work, which holds it, and a marker file at work's top.
func newDeleteRecord(t *testing.T) patchRecord {
	t.Helper()
	record := newStorageRecord(t)
	record.backend.Home = filepath.Join(record.root, ".varve")
	if err := os.WriteFile(filepath.Join(record.root, storage.MarkerFileName), []byte("fs_d6jc2s8fctc5g3p2m7g0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	return patchRecord{storageRecord: record, handler: NewHandler(record.backend)}
}

// register registers path in the storage id with tags, as the store
// writes it.
func (record patchRecord) register(t *testing.T, id extid.StorageID, path string, tags map[string]string) {
	t.Helper()
	if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), id, []storage.RegistrationWrite{{Path: path, Input: storage.RegisterPathInput{Tags: tags}}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

// tree is every entry under root: its kind and, for a file, what it holds.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			entries[path] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		entries[path] = "file " + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestDeleteStorageRefusesUntilForce(t *testing.T) {
	record := newDeleteRecord(t)
	record.register(t, record.id, "atlas", nil)
	record.register(t, record.id, ".varve/db", map[string]string{"varve.contents": "database"})
	before := record.get(t, "work")
	files := tree(t, record.root)

	// The home's db row is Varve's alone and does not count; atlas does.
	record.wantDeleteRefused(t, "/api/v1/storage/work", http.StatusConflict, "STORAGE_NOT_EMPTY", `{"storage_id": "`+record.id.String()+`", "path_count": 1, "inventory_count": 0}`)
	record.wantDeleteRefused(t, "/api/v1/storage/work?force=false", http.StatusConflict, "STORAGE_NOT_EMPTY", `{"storage_id": "`+record.id.String()+`", "path_count": 1, "inventory_count": 0}`)

	status, answer := record.serve(t, http.MethodDelete, "/api/v1/storage/"+record.id.String()+"?force=true", "")
	if status != http.StatusOK {
		t.Fatalf("delete: %d %v", status, answer)
	}
	wantJSON(t, answer, `{"storage": `+jsonText(t, before)+`, "path_count": 1, "inventory_count": 0, "in_place_inventory_locations": [], "marker_path": null}`)

	// It is gone, and nothing on the disk changed: not the files, and not
	// the marker at its top.
	for _, target := range []string{"/api/v1/storage/work", "/api/v1/storage/work?force=true"} {
		status, answer = record.serve(t, http.MethodDelete, target, "")
		failure, _ := answer["error"].(map[string]any)
		if status != http.StatusNotFound || failure["code"] != "STORAGE_NOT_FOUND" {
			t.Fatalf("delete again: %d %v", status, answer)
		}
		wantJSON(t, failure["details"], `{"storage": "work"}`)
	}
	if got := tree(t, record.root); !reflect.DeepEqual(got, files) {
		t.Fatalf("the disk changed:\n%v\nwas\n%v", got, files)
	}
}

func TestDeleteBucketRemovesItsOwnFolder(t *testing.T) {
	record := newDeleteRecord(t)
	archive := record.get(t, "archive")
	id, err := extid.ParseStorageID(archive["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	ownFolder := ".varve/inventories/" + id.String()
	record.register(t, record.id, ".varve/inventories", map[string]string{"varve.contents": "inventories"})
	record.register(t, record.id, ownFolder, map[string]string{"varve.storage_id": id.String()})

	// The Bucket has nothing registered: it goes at once, and the
	// registration of its folder under the home goes with it.
	status, answer := record.serve(t, http.MethodDelete, "/api/v1/storage/archive", "")
	if status != http.StatusOK {
		t.Fatalf("delete: %d %v", status, answer)
	}
	wantJSON(t, answer, `{"storage": `+jsonText(t, archive)+`, "path_count": 0, "inventory_count": 0, "in_place_inventory_locations": [], "marker_path": null}`)

	for path, registered := range map[string]bool{".varve/inventories": true, ownFolder: false} {
		state, err := record.backend.Store.GetMetadataState(t.Context(), record.id.Owner(), path)
		if err != nil {
			t.Fatal(err)
		}
		if (state.Registration != nil) != registered {
			t.Fatalf("%s registered: %v, want %v", path, state.Registration != nil, registered)
		}
	}
}

func TestDeleteStorageWhileListing(t *testing.T) {
	record := newDeleteRecord(t)
	archive := record.get(t, "archive")
	id, err := extid.ParseStorageID(archive["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	listing, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{
		ID:          extid.Payload{0xa0, 1},
		StorageID:   id,
		RequestedAt: time.Now().UTC(),
		Anonymous:   true,
	})
	if err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}

	details := `{"storage_id": "` + id.String() + `", "inventory_id": "` + extid.NewInventoryID(listing.ID).String() + `"}`
	record.wantDeleteRefused(t, "/api/v1/storage/archive", http.StatusConflict, "INVENTORY_ACTIVE", details)
	record.wantDeleteRefused(t, "/api/v1/storage/archive?force=true", http.StatusConflict, "INVENTORY_ACTIVE", details)
}

// wantDeleteRefused fails unless the delete at target is refused with
// status, code and details, and every storage reads as it did before.
func (record patchRecord) wantDeleteRefused(t *testing.T, target string, status int, code, details string) {
	t.Helper()
	before := record.all(t)
	got, answer := record.serve(t, http.MethodDelete, target, "")
	failure, _ := answer["error"].(map[string]any)
	if got != status || failure["code"] != code {
		t.Fatalf("delete %s: got %d %v, want %d %s", target, got, answer, status, code)
	}
	wantJSON(t, failure["details"], details)
	wantJSON(t, record.all(t), jsonText(t, before))
}
