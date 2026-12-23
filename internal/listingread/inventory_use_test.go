// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// inventoryInUseRecord is a Filesystem work with paths registered, and a
// listing of its root made elsewhere imported and not in use.
func inventoryInUseRecord(t *testing.T, paths ...string) (wiredRecord, string, string) {
	t.Helper()
	record := newWiredRecord(t)
	root := t.TempDir()
	if status, body := record.Call(t, "POST", "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "kind": "filesystem", "settings": {"path": %q}}`, root)); status != 201 {
		t.Fatalf("addStorage = %d %v", status, body)
	}
	for _, path := range paths {
		record.Register(t, path)
	}

	status, imported := record.Importing(t, "work", map[string]any{"location": swathtest.OneFilesystemListing(t, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	return record, imported["inventory"].(map[string]any)["id"].(string), root
}
