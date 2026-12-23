// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

func TestInventoryUseSpace(t *testing.T) {
	measurement := map[string]any{
		"total_bytes":     float64(4096),
		"free_bytes":      float64(2048),
		"available_bytes": float64(1024),
		"measured_at":     "2026-11-13T13:44:48.000000000Z",
	}

	for _, slug := range []string{"work", "fixture-gcs"} {
		t.Run(slug, func(t *testing.T) {
			record := newWiredRecord(t)
			var directory string
			var want any
			if slug == "work" {
				root := t.TempDir()
				status, answer := record.Call(t, http.MethodPost, "/api/v1/storage", fmt.Sprintf(`{"slug":"work","kind": "filesystem", "settings":{"path":%q}}`, root))
				if status != http.StatusCreated {
					t.Fatalf("addStorage = %d %v", status, answer)
				}
				directory = swathtest.OneFilesystemListing(t, root)
				want = measurement
			} else {
				record.AddGCSBucket(t, slug)
				directory = swathtest.GcsListing(t)
			}
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				swathtest.Extension(manifest)["filesystem"] = measurement
			})

			status, answer := record.Importing(t, slug, map[string]any{"location": directory, "use": false})
			if status != http.StatusCreated {
				t.Fatalf("importInventory = %d %v", status, answer)
			}
			id := answer["inventory"].(map[string]any)["id"].(string)
			status, answer = record.PatchStorage(t, slug, fmt.Sprintf(`{"inventory_id":%q}`, id))
			if status != http.StatusOK {
				t.Fatalf("updateStorage = %d %v", status, answer)
			}
			check := func(operation string, answer map[string]any) {
				t.Helper()
				use, ok := answer["inventory_use"].(map[string]any)
				if !ok || answer["inventory_id"] != id {
					t.Fatalf("%s did not report inventory %s in use: %v", operation, id, answer)
				}
				got, present := use["space"]
				if present != (want != nil) || !reflect.DeepEqual(got, want) {
					t.Errorf("%s inventory_use.space = %v (present: %t), want %v", operation, got, present, want)
				}
			}
			check("updateStorage", answer)

			status, answer = record.Call(t, http.MethodGet, "/api/v1/storage/"+slug, "")
			if status != http.StatusOK {
				t.Fatalf("getStorage = %d %v", status, answer)
			}
			check("getStorage", answer)
		})
	}
}
