// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestAFailedInventoryReadsOnlyItsListingError settles a failed listing
// and reads its listing error back as written; then, with listing_error
// cleared, the same row is a read error, not a failure without a cause.
func TestAFailedInventoryReadsOnlyItsListingError(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := extid.Payload{0xe3, 1}

	if _, _, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: bucket, RequestedAt: inventoryTestTime}); err != nil {
		t.Fatalf("insert pending: %v", err)
	}
	if started, err := store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime); err != nil || !started {
		t.Fatalf("start = (%t, %v)", started, err)
	}
	failed := storage.ListingSettlement{
		ID:           id,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   inventoryTestTime,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}},
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, failed, "", noFolders); err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}

	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil {
		t.Fatalf("read failed inventory: %v", err)
	}
	if got := record.ListingError; got == nil || got.Code != "LISTING_FAILED" || len(got.Details) != 1 || got.Details["reason"] != "network" {
		t.Fatalf("listing error = %+v", got)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE inventories SET listing_error = NULL"); err == nil || !isConstraint(err) {
		t.Fatalf("clear listing error = %v, want the schema to refuse it", err)
	}
	// Only damage leaves such a row, and a reader refuses it.
	store.db.SetMaxOpenConns(1)
	execAll(t, store.db, "PRAGMA ignore_check_constraints = ON", "UPDATE inventories SET listing_error = NULL")
	if record, err := store.GetInventoryRecord(ctx, id); err == nil {
		t.Fatalf("a failed inventory without a listing error read as %+v", record.ListingError)
	}
	if records, _, err := store.ListInventoryRecords(ctx, storage.InventoryFilter{}, nil, 10); err == nil {
		t.Fatalf("a failed inventory without a listing error listed as %+v", records)
	}
}
