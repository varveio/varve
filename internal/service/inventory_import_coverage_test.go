// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestImportKeptToOneFilesystemThroughTheBackendIsTruncated imports, through
// the production backend, a complete listing whose every directory is on
// its root's device: kept to one filesystem by its maker it is truncated,
// since an import is full only when its maker filtered nothing, and the
// same listing unfiltered is full.
func TestImportKeptToOneFilesystemThroughTheBackendIsTruncated(t *testing.T) {
	for name, test := range map[string]struct {
		dataset  func(t *testing.T, root string) string
		coverage string
	}{
		"kept to one filesystem": {oneFilesystemListing, "truncated"},
		"unfiltered": {func(t *testing.T, root string) string {
			return localDatasetAt(t, localFixture, root)
		}, "full"},
	} {
		record := newWiredRecord(t)
		root := t.TempDir()
		body, err := json.Marshal(map[string]any{"kind": "filesystem", "settings": map[string]any{"path": root}, "slug": "work"})
		if err != nil {
			t.Fatal(err)
		}
		if status, created := record.call(t, http.MethodPost, "/api/v1/storage", string(body)); status != http.StatusCreated {
			t.Fatalf("%s: add the Filesystem = %d %v", name, status, created)
		}

		status, imported := record.importing(t, "work", map[string]any{"location": test.dataset(t, root), "use": false})
		if status != http.StatusCreated {
			t.Fatalf("%s: importInventory = %d %v", name, status, imported)
		}
		result, _ := imported["inventory"].(map[string]any)["result"].(map[string]any)
		if result["coverage"] != test.coverage {
			t.Errorf("%s: coverage = %v, want %s", name, result["coverage"], test.coverage)
		}
	}
}
