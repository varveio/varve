// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestVolumeIDsRoundTrip(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	filesystemID := storage.VolumeID{Kind: "apfs_volume_uuid", Value: "11111111-1111-4111-8111-111111111111"}
	listingID := storage.VolumeID{Kind: "apfs_volume_uuid", Value: "22222222-2222-4222-8222-222222222222"}

	addition := bootAddition(1, "file:///example", nil, false, inventoryTestTime)
	addition.Record.VolumeID = &filesystemID
	added, err := store.AddFilesystem(ctx, addition)
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := store.GetFilesystemByID(ctx, addition.Record.ID)
	if err != nil || filesystem.VolumeID == nil || *filesystem.VolumeID != filesystemID {
		t.Fatalf("Filesystem volume ID = %v, %v, want %v", filesystem.VolumeID, err, filesystemID)
	}

	storageID := added.Resource.ID()
	id := extid.Payload{2}
	pending := storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: inventoryTestTime}
	if _, created, err := store.InsertPendingInventory(ctx, pending); err != nil || !created {
		t.Fatalf("insert inventory = %t, %v", created, err)
	}
	if started, err := store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime); err != nil || !started {
		t.Fatalf("start inventory = %t, %v", started, err)
	}
	settlement := storage.ListingSettlement{
		ID: id, StorageID: storageID, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: inventoryTestTime,
		Result: &storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, FileCount: new(int64), ListingStartedAt: &pending.RequestedAt,
			ListingFinishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("a", 64), VolumeID: &listingID,
		},
	}
	if settled, _, err := store.SettleListing(ctx, settlement, "", nil); err != nil || !settled {
		t.Fatalf("settle inventory = %t, %v", settled, err)
	}

	inventory, err := store.GetInventoryRecord(ctx, id)
	if err != nil || inventory.Result == nil || inventory.Result.VolumeID == nil || *inventory.Result.VolumeID != listingID {
		t.Fatalf("inventory result = %+v, %v, want volume ID %v", inventory.Result, err, listingID)
	}
}
