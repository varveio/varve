// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestAFailedSettlementWithoutItsErrorWritesNothing settles a running
// listing as failed with no listing error, and with one that has no code,
// and checks that each settlement is refused with nothing written: the
// inventory still runs, and get and list still read it.
func TestAFailedSettlementWithoutItsErrorWritesNothing(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := extid.Payload{0xe4, 1}

	if _, _, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: bucket, RequestedAt: inventoryTestTime}); err != nil {
		t.Fatalf("insert pending: %v", err)
	}
	if started, err := store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime); err != nil || !started {
		t.Fatalf("start = (%t, %v)", started, err)
	}

	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	for _, listingError := range []*storage.InventoryError{nil, {Details: map[string]any{"reason": "network"}}} {
		failed := storage.ListingSettlement{
			ID:           id,
			StorageID:    bucket,
			Attempt:      1,
			Status:       storage.InventoryFailed,
			FinishedAt:   inventoryTestTime,
			ListingError: listingError,
		}
		if settled, _, err := store.SettleListing(ctx, failed, "", noFolders); err == nil || settled {
			t.Fatalf("settle failed with listing error %+v = (%t, %v), want a refusal", listingError, settled, err)
		}
	}

	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil {
		t.Fatalf("get after the refused settlements: %v", err)
	}
	if record.Status != storage.InventoryRunning || record.ListingError != nil {
		t.Fatalf("after the refused settlements = (%s, %+v), want running with no listing error", record.Status, record.ListingError)
	}
	records, _, err := store.ListInventoryRecords(ctx, storage.InventoryFilter{}, nil, 10)
	if err != nil {
		t.Fatalf("list after the refused settlements: %v", err)
	}
	if len(records) != 1 || records[0].Status != storage.InventoryRunning {
		t.Fatalf("list after the refused settlements = %+v, want the running inventory", records)
	}
}
