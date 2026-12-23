// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

func TestRefreshBucketSourceRefusals(t *testing.T) {
	for _, bucket := range []struct {
		name, settings string
	}{
		{"s3", `{"kind":"bucket","live_listing":false,"protocol":"s3","settings":{"bucket":"example-archive","region":"eu-west-1"}}`},
		{"azure", `{"kind":"bucket","live_listing":false,"protocol":"azure_blob","settings":{"storage_account":"mediastore","container":"images"}}`},
	} {
		t.Run(bucket.name, func(t *testing.T) {
			record := newWiredRecord(t)
			status, created := record.Call(t, http.MethodPost, "/api/v1/storage", bucket.settings)
			if status != http.StatusCreated {
				t.Fatalf("add Bucket = %d %v", status, created)
			}
			id := swathtest.At(created, "storage.id").(string)
			base := "/api/v1/storage/" + id
			status, registered := record.Call(t, http.MethodPost, base+"/paths", `{"path":"data/","refresh":false}`)
			if status != http.StatusCreated {
				t.Fatalf("register path = %d %v", status, registered)
			}

			refresh := base + "/path/refresh?path="
			status, failure := record.Call(t, http.MethodPost, refresh+"data/", `{"source":"live"}`)
			swathtest.WantError(t, "forced live prefix", status, failure, http.StatusConflict, "INVENTORY_REQUIRED", map[string]any{"reason": "live_listing_off"})

			if bucket.name == "azure" {
				status, edited := record.PatchStorage(t, id, `{"live_listing":true}`)
				if status != http.StatusOK {
					t.Fatalf("enable live listing = %d %v", status, edited)
				}
			}
			status, failure = record.Call(t, http.MethodPost, refresh, `{"source":"inventory"}`)
			swathtest.WantError(t, "inventory at root", status, failure, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "source"})
			if page := record.Inventories(t, ""); len(page["items"].([]any)) != 0 {
				t.Errorf("inventories after refused refresh = %v, want none", page)
			}
		})
	}
}
