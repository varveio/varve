// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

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
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/work/path/refresh?path=", "", http.StatusAccepted, &started)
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
