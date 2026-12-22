// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestGroupListingCountsFilesystemRootAllocation(t *testing.T) {
	ctx := t.Context()
	location := swathtest.ListingWithRootAllocation(t, t.TempDir(), new(int64(4096)))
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
