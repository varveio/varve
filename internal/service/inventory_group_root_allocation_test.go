// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/wire"
)

// The listing has no row for a Filesystem root's own entry, so the root
// owner's grouped allocation leaves it out and counts it, as its
// usage report's does, while a child owner keeps its measured allocation.
func TestQueryGroupsFilesystemRootAllocationIsUnknown(t *testing.T) {
	ctx := t.Context()
	opened := openV1Record(t)
	created, root := opened.inventoryFilesystem(t)
	for path, team := range map[string]string{"": "root", "a.txt": "file"} {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"team": &team}), Refresh: new(false)}
		if _, err := opened.register(ctx, created.ID, request); err != nil {
			t.Fatal(err)
		}
	}
	id := storageIDOf(t, created)

	seedGroupInventory(t, opened.backend, id, localDatasetAt(t, localFixture, root))
	record := wiredRecord{handler: NewAPIHandler(opened.backend)}
	status, body := record.call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q]},"group_by":["team"]}`, id.String()))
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

func TestGroupListingCountsFilesystemRootAllocation(t *testing.T) {
	ctx := t.Context()
	location := listingWithRootAllocation(t, t.TempDir(), new(int64(4096)))
	opened, err := openLocalDataset(ctx, location, seekparquet.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()

	device := uint64(1)
	inventory := reversedInventory{entries: []listing.Entry{
		measuredEntry("a", 8192, &device, 1, 2, false),
		measuredEntry("b", 12288, &device, 1, 3, false),
	}}
	source := listingSource{openInventory: func(*reader.Dataset) (swathsource.Inventory, error) {
		return inventory, nil
	}}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{""}, Matches: []string{""}}
	own, err := source.walkGroupInventory(ctx, id, selection, inventorySource{}, opened, false)
	if err != nil {
		t.Fatal(err)
	}

	root := own[""]
	if root.AllocatedBytes == nil {
		t.Fatal("root allocation is unknown")
	}
	if *root.AllocatedBytes != 24576 || root.UnmeasuredEntries != 0 {
		t.Fatalf("root allocation = %d bytes, %d unmeasured entries, want 24576 bytes, 0 unmeasured entries",
			*root.AllocatedBytes, root.UnmeasuredEntries)
	}
}
