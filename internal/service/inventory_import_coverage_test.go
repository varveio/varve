// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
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
		"kept to one filesystem": {swathtest.OneFilesystemListing, "truncated"},
		"unfiltered": {func(t *testing.T, root string) string {
			return swathtest.LocalAt(t, swathtest.LocalEntries, root)
		}, "full"},
	} {
		record := newWiredRecord(t)
		root := t.TempDir()
		body, err := json.Marshal(map[string]any{"kind": "filesystem", "settings": map[string]any{"path": root}, "slug": "work"})
		if err != nil {
			t.Fatal(err)
		}
		if status, created := record.Call(t, http.MethodPost, "/api/v1/storage", string(body)); status != http.StatusCreated {
			t.Fatalf("%s: add the Filesystem = %d %v", name, status, created)
		}

		status, imported := record.Importing(t, "work", map[string]any{"location": test.dataset(t, root), "use": false})
		if status != http.StatusCreated {
			t.Fatalf("%s: commitInventory = %d %v", name, status, imported)
		}
		result, _ := imported["inventory"].(map[string]any)["result"].(map[string]any)
		if result["coverage"] != test.coverage {
			t.Errorf("%s: coverage = %v, want %s", name, result["coverage"], test.coverage)
		}
	}
}

// TestImportOfARangeWithAnUnknownCountGivesNoExactCount imports a listing
// whose refreshed range a later refresh clipped after it recorded its
// unread places by their count alone, so the count is gone: the import is
// truncated and gives no exact count of unread entries.
func TestImportOfARangeWithAnUnknownCountGivesNoExactCount(t *testing.T) {
	record := newWiredRecord(t)
	root := t.TempDir()
	body, err := json.Marshal(map[string]any{"kind": "filesystem", "settings": map[string]any{"path": root}, "slug": "work"})
	if err != nil {
		t.Fatal(err)
	}
	if status, created := record.Call(t, http.MethodPost, "/api/v1/storage", string(body)); status != http.StatusCreated {
		t.Fatalf("add the Filesystem = %d %v", status, created)
	}

	dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		extension := swathtest.Extension(manifest)
		finished := extension["coverage"].(map[string]any)["listing_finished_at"]
		extension["version"] = 2
		extension["refreshed_ranges"] = []any{map[string]any{
			"start_key_base64":    "YS8=",
			"end_key_base64":      "YTA=",
			"listing_started_at":  finished,
			"listing_finished_at": finished,
			"unread_truncated":    true,
		}}
	})

	status, imported := record.Importing(t, "work", map[string]any{"location": dataset, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	result, _ := imported["inventory"].(map[string]any)["result"].(map[string]any)
	if result["coverage"] != "truncated" || result["unread_entries_only"] != nil {
		t.Fatalf("result = %v, want truncated with no exact count of unread entries", result)
	}
}
