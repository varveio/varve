// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"net/http"
	"testing"
)

// OneFilesystemListing is a listing of root made elsewhere and kept to one
// filesystem, so that it can feed a refresh.
func OneFilesystemListing(t *testing.T, root string) string {
	t.Helper()
	listing := LocalAt(t, LocalEntries, root)
	EditManifest(t, listing, func(manifest map[string]any) {
		Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	return listing
}

// SeedInventoryInUse adds a Filesystem work over a new temporary folder on
// record, registers paths without a first read, and imports a listing of its
// root not in use. It returns the imported inventory ID and the Filesystem root.
func SeedInventoryInUse(t *testing.T, record Wired, paths ...string) (string, string) {
	t.Helper()
	root := t.TempDir()
	if status, body := record.Call(t, http.MethodPost, "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "filesystem": {"path": %q}}`, root)); status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, body)
	}
	for _, path := range paths {
		record.Register(t, path)
	}

	status, imported := record.Importing(t, "work", map[string]any{"location": OneFilesystemListing(t, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	return imported["inventory"].(map[string]any)["id"].(string), root
}
