// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// The listing has no row for a Filesystem root's own entry, so the root
// owner's grouped allocation leaves it out and counts it, as its
// usage report's does, while a child owner keeps its measured allocation.
func TestQueryGroupsFilesystemRootAllocationIsUnknown(t *testing.T) {
	ctx := t.Context()
	opened := openV1Record(t)
	created, root := opened.InventoryFilesystem(t)
	for path, team := range map[string]string{"": "root", "a.txt": "file"} {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"team": &team}), Refresh: new(false)}
		if _, err := opened.Register(ctx, created.ID, request); err != nil {
			t.Fatal(err)
		}
	}
	id := swathtest.StorageIDOf(t, created)

	seedGroupInventory(t, opened.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	record := wiredRecord{Wired: swathtest.Wired{Handler: NewAPIHandler(opened.backend)}}
	status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q]},"group_by":["team"]}`, id.String()))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}

	values := map[any]map[string]any{}
	for _, value := range body["groups"].(map[string]any)["team"].(map[string]any)["values"].([]any) {
		value := value.(map[string]any)
		values[value["value"]] = value
	}
	if file := values["file"]; file == nil || file["allocated_bytes"] != float64(4096) {
		t.Fatalf("a.txt = %v", file)
	}
	rootValue := values["root"]
	if rootValue == nil || rootValue["file_count"] == nil {
		t.Fatalf("root = %v", rootValue)
	}
	if allocated, ok := rootValue["allocated_bytes"]; !ok || allocated == nil || rootValue["unmeasured_entries"] != float64(1) {
		t.Fatalf("root allocated_bytes = %v (present %t), unmeasured %v, want the known part and the root left out", allocated, ok, rootValue["unmeasured_entries"])
	}
}
