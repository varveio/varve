// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// TestAnInventoryIsReadWhereItsHostKeepsIt moves a received listing out of its
// folder under ListingHome to where Backend.InventoryLocation says it is. A
// refresh from the inventory named, and updateStorage putting it in use, each
// read it there.
func TestAnInventoryIsReadWhereItsHostKeepsIt(t *testing.T) {
	kept := func(home, id string) string { return filepath.Join(home, "kept", id) }
	record := openSendRecord(t, nil, func(backend *server.Backend) {
		home := backend.ListingHome
		backend.InventoryLocation = func(_ context.Context, inventory storage.InventoryRecord) (string, error) {
			return kept(home, extid.NewInventoryID(inventory.ID).String()), nil
		}
	})
	if err := os.Mkdir(filepath.Join(record.disk, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(record.disk, "folder", "g"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, answer := record.post(t, "/storage/scratch/paths", "application/json", `{"path": "folder", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("registerPath = %d %v", status, answer)
	}
	handle, digest := record.dropListing(t, "client")
	status, sent := record.post(t, commitScratch, "application/json", commitBody(t, map[string]any{"handle": handle, "manifest_digest": digest, "use": false}))
	received, _ := sent["inventory"].(map[string]any)
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, sent)
	}
	if ended := record.ended(t, received); ended["status"] != "completed" {
		t.Fatalf("the inventory ended as %v, want it completed", ended)
	}

	id, home := received["id"].(string), record.backend.ListingHome
	if err := os.Mkdir(filepath.Join(home, "kept"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(home, "inventories", record.id, id), kept(home, id)); err != nil {
		t.Fatal(err)
	}

	status, refreshed := record.post(t, "/storage/scratch/path/refresh?path=folder", "application/json", `{"inventory_id": "`+id+`"}`)
	registration, _ := refreshed["registration"].(map[string]any)
	observation, _ := registration["observation"].(map[string]any)
	if subtree, _ := observation["subtree"].(map[string]any); status != http.StatusOK || subtree["file_count"] != 1.0 {
		t.Errorf("refreshPath from %s = %d %v, want 200 with the 1 file of its listing", id, status, refreshed)
	}
	status, scratch := record.send(t, http.MethodPatch, "/storage/scratch", "application/merge-patch+json", `{"inventory_id": "`+id+`"}`)
	if status != http.StatusOK || scratch["inventory_id"] != id {
		t.Errorf("updateStorage to %s = %d %v, want 200 with it in use", id, status, scratch)
	}
}

// TestInventoryIDEitherCase names inventories in uppercase, which
// InventoryID reads in either letter case: a refresh body's inventory_id
// passes its form check and reaches the storage, and getInventory answers
// the lowercase ID. A type code with a non-ASCII letter is no inventory ID.
func TestInventoryIDEitherCase(t *testing.T) {
	serve := openRefreshHandler(t)

	var failure apiv1.Error
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/missing/path/refresh?path=data", `{"inventory_id":"INV_d6jd41gfctc5g3p2m7j0"}`, http.StatusNotFound, &failure)
	if failure.Error.Code != apiv1.ErrorCodeSTORAGENOTFOUND {
		t.Fatalf("uppercase inventory_id = %+v, want STORAGE_NOT_FOUND", failure.Error)
	}

	addRefreshFilesystem(t, serve, "work", t.TempDir(), false)
	var started apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/work/inventories", "", http.StatusCreated, &started)
	var inventory apiv1.Inventory
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/inventories/"+strings.ToUpper(started.Inventory.ID), "", http.StatusOK, &inventory)
	if inventory.ID != started.Inventory.ID || inventory.ID != strings.ToLower(inventory.ID) || !strings.HasPrefix(inventory.ID, "inv_") {
		t.Fatalf("uppercase getInventory answered %q, want %q", inventory.ID, started.Inventory.ID)
	}

	// İ lowercases to i in Unicode, but the type code is ASCII alone.
	dotted := "%C4%B0" + strings.TrimPrefix(started.Inventory.ID, "i")
	failure = apiv1.Error{}
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/inventories/"+dotted, "", http.StatusNotFound, &failure)
	if failure.Error.Code != apiv1.ErrorCodeINVENTORYNOTFOUND {
		t.Fatalf("getInventory of %s answered %+v, want INVENTORY_NOT_FOUND", dotted, failure.Error)
	}
}
