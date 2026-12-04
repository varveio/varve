// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestListingSettlesOnceAndHoldsWhatItsStatusShows walks a managed
// inventory through pending, running and its end, and checks what each
// status holds: no attempt start while pending, never pending again once
// running, a result only when completed and an error only when failed,
// and nothing written to an inventory that has ended.
func TestListingSettlesOnceAndHoldsWhatItsStatusShows(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := extid.Payload{0xe2, 1}

	pending, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: bucket, RequestedAt: inventoryTestTime})
	if err != nil || !created || pending.Status != storage.InventoryPending || pending.AttemptStartedAt != nil || pending.FinishedAt != nil {
		t.Fatalf("pending = (%+v, %t, %v)", pending, created, err)
	}
	joined, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: extid.Payload{0xe2, 2}, StorageID: bucket, RequestedAt: inventoryTestTime})
	if err != nil || created || joined.ID != id {
		t.Fatalf("a second pending inventory = (%+v, %t, %v)", joined, created, err)
	}

	if started, err := store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime); err != nil || !started {
		t.Fatalf("start = (%t, %v)", started, err)
	}
	if again, err := store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime); err != nil || again {
		t.Fatalf("a running inventory started again = (%t, %v)", again, err)
	}

	count := int64(2)
	failed := storage.ListingSettlement{
		ID:           id,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   inventoryTestTime,
		Result:       &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, SizeBytes: &count, ListingFinishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("d", 64)},
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "access_denied"}},
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, failed, "", noFolders); err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}
	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil || record.Status != storage.InventoryFailed || record.Result != nil || record.ListingError == nil || record.FinishedAt == nil || record.AttemptStartedAt == nil {
		t.Fatalf("failed = (%+v, %v)", record, err)
	}

	completed := failed
	completed.Status = storage.InventoryCompleted
	if settled, _, err := store.SettleListing(ctx, completed, "", noFolders); err != nil || settled {
		t.Fatalf("an ended inventory settled again = (%t, %v)", settled, err)
	}
	if again, err := store.GetInventoryRecord(ctx, id); err != nil || again.Status != storage.InventoryFailed {
		t.Fatalf("after a second settlement = (%+v, %v)", again, err)
	}
}

// TestARefusedUseLeavesTheListingCompletedNotInUse settles two completed
// listings whose use is refused: one before the settling transaction began
// (UseRefusal) and one by that transaction's own check (another storage's
// use). Each is completed, not in use, with its use_error, and the
// storage keeps none in use.
func TestARefusedUseLeavesTheListingCompletedNotInUse(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	other := testInventoryBucket(t, store, 2)
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	count := int64(2)

	settle := func(value byte, refuse func(*storage.ListingSettlement)) storage.InventoryRecord {
		t.Helper()
		id := extid.Payload{0xe3, value}
		if _, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: bucket, RequestedAt: inventoryTestTime}); err != nil || !created {
			t.Fatalf("pending = (%t, %v)", created, err)
		}
		settlement := storage.ListingSettlement{
			ID:         id,
			StorageID:  bucket,
			Attempt:    1,
			Status:     storage.InventoryCompleted,
			FinishedAt: inventoryTestTime,
			Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, SizeBytes: &count, ListingFinishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("d", 64)},
		}
		refuse(&settlement)
		if settled, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil || !settled {
			t.Fatalf("settle = (%t, %v)", settled, err)
		}
		record, err := store.GetInventoryRecord(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}

	before := settle(1, func(settlement *storage.ListingSettlement) {
		settlement.UseRefusal = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
	})
	inside := settle(2, func(settlement *storage.ListingSettlement) {
		settlement.Use = &storage.InventoryUse{StorageID: other, InventoryID: settlement.ID}
	})

	for name, want := range map[string]struct {
		record storage.InventoryRecord
		reason string
	}{
		"refused before": {before, storage.UseRefusedUnreadable},
		"refused inside": {inside, storage.UseRefusedOtherStorage},
	} {
		record := want.record
		if record.Status != storage.InventoryCompleted || record.Result == nil || record.InUse || record.UseError == nil || record.UseError.Code != "INVENTORY_NOT_USABLE" || record.UseError.Details["reason"] != want.reason {
			t.Errorf("%s: %+v, use_error %+v", name, record, record.UseError)
		}
	}
	if usable, err := store.UsableInventory(ctx, inside.ID); err != nil || usable.Record.InUse {
		t.Fatalf("the storage has %+v in use (%v)", usable.Record, err)
	}
}

// TestASettlementThatMissedACancelIsNotWritten asks a listing to cancel
// after its settlement was decided without seeing that: the settlement
// writes nothing and the listing stays cancelling, until a settlement that
// saw the cancel ends it.
func TestASettlementThatMissedACancelIsNotWritten(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := insertTestInventory(t, store, bucket, 1)
	if _, cancelling, err := store.RequestListingCancel(ctx, id, inventoryTestTime); err != nil || !cancelling {
		t.Fatalf("cancel = (%t, %v)", cancelling, err)
	}

	settlement := storage.ListingSettlement{
		ID:           id,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   inventoryTestTime,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED"},
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil || settled {
		t.Fatalf("a settlement that missed the cancel = (%t, %v), want nothing written", settled, err)
	}
	if record, err := store.GetInventoryRecord(ctx, id); err != nil || record.Status != storage.InventoryCancelling {
		t.Fatalf("after the missed settlement = (%+v, %v), want cancelling", record, err)
	}

	settlement.CancelSeen = true
	settlement.Status = storage.InventoryCancelled
	settleTestListing(t, store, settlement)
}
