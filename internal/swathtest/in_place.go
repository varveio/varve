// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// KeptInFolder gives the storage an inventory whose files are kept in place in
// folder, on this machine, and puts it in use when use is set. No operation
// records one any more, and a record can hold them
// (api/v1/spec/api/schemas/Inventory.md#files_kept). It is written to store,
// with what an import of the same folder says of the listing.
func (record Wired) KeptInFolder(t *testing.T, store *sqlite.Store, slug, folder string, use bool) map[string]any {
	t.Helper()
	ok := func(status int, answer map[string]any) map[string]any {
		t.Helper()
		if status != http.StatusOK && status != http.StatusCreated {
			t.Fatalf("keep a listing in %s = %d %v", folder, status, answer)
		}
		return answer
	}
	copied := ok(record.Importing(t, slug, map[string]any{"location": folder, "use": false}))["inventory"].(map[string]any)["id"].(string)
	read, err := extid.ParseInventoryID(copied)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := store.GetInventoryRecord(t.Context(), read.Payload)
	if err != nil {
		t.Fatal(err)
	}
	ok(record.Call(t, http.MethodDelete, "/api/v1/inventories/"+copied, ""))

	row := storage.ExternalInventory{
		ID:           read.Payload,
		StorageID:    listed.StorageID,
		Location:     folder,
		ImportedAt:   listed.CreatedAt,
		StorageMatch: listed.StorageMatch,
		Result:       *listed.Result,
	}
	if listed.ScopePrefix != nil {
		row.ScopePrefix = *listed.ScopePrefix
	}
	if _, created, err := store.InsertExternalInventory(t.Context(), row); err != nil || !created {
		t.Fatalf("InsertExternalInventory = %t, %v", created, err)
	}
	if use {
		ok(record.PatchStorage(t, slug, `{"inventory_id": "`+copied+`"}`))
	}
	return ok(record.Call(t, http.MethodGet, "/api/v1/inventories/"+copied, ""))
}
