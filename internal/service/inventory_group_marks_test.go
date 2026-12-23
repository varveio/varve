// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// A group read from an inventory that left something out carries the
// truncation mark the usage report of the same path carries, though every
// entry the listing holds was read.
func TestQueryGroupsFromATruncatedInventoryAreTruncated(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	typed, err := extid.Parse(bucket)
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: typed}
	status, body := record.Call(t, "POST", "/api/v1/storage/"+bucket+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`)
	if status != 201 && status != 200 {
		t.Fatalf("registerPath = %d %v", status, body)
	}

	excluded := swathtest.GcsListing(t)
	swathtest.EditManifest(t, excluded, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})
	seedGroupInventory(t, record.backend, id, excluded)

	status, body = record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q]}}`, bucket))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	group := body["groups"].(map[string]any)["team"].(map[string]any)
	values := group["values"].([]any)
	if group["basis"] != "partition" || len(values) != 1 {
		t.Fatalf("group = %v", group)
	}
	value := values[0].(map[string]any)
	if value["file_count"] == nil || value["truncated_count"] != float64(1) {
		t.Fatalf("value = %v, want truncated_count 1", value)
	}
}
