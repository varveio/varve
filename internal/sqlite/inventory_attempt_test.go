// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestASecondInterruptionKeepsTheFirstAttemptsStart interrupts a listing
// twice, each attempt carrying on from the checkpoint: the third attempt
// still counts from the first attempt's beginning, and an attempt that
// begins anew counts from nothing earlier.
func TestASecondInterruptionKeepsTheFirstAttemptsStart(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := extid.Payload{0xe3, 1}
	if _, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: bucket, RequestedAt: inventoryTestTime}); err != nil || !created {
		t.Fatalf("insert = (%t, %v)", created, err)
	}

	first := inventoryTestTime.Add(time.Minute)
	interruptAttempt(t, store, bucket, id, 1, first)
	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil || record.InterruptionReason != storage.InterruptionNetwork {
		t.Fatalf("interruption reason = %q (%v), want network", record.InterruptionReason, err)
	}

	resumeAttempt(t, store, bucket, id, 2, true)
	record, err = store.GetInventoryRecord(ctx, id)
	if err != nil || record.InterruptionReason != "" {
		t.Fatalf("resumed interruption reason = %q (%v), want empty", record.InterruptionReason, err)
	}

	interruptAttempt(t, store, bucket, id, 2, first.Add(time.Hour))
	resumeAttempt(t, store, bucket, id, 3, true)

	state, err := store.ListingAttemptState(ctx, id, 3)
	if err != nil || state.RetainedStart == nil || !state.RetainedStart.Equal(first) {
		t.Fatalf("the third attempt carries on from %v (%v), want the first attempt's start %v", state.RetainedStart, err, first)
	}

	interruptAttempt(t, store, bucket, id, 3, first.Add(2*time.Hour))
	resumeAttempt(t, store, bucket, id, 4, false)
	if state, err := store.ListingAttemptState(ctx, id, 4); err != nil || state.RetainedStart != nil {
		t.Fatalf("an attempt that begins anew carries on from %v (%v)", state.RetainedStart, err)
	}
}

// interruptAttempt starts attempt of the inventory id at started and
// settles it interrupted.
func interruptAttempt(t *testing.T, store *Store, storageID extid.StorageID, id extid.Payload, attempt int64, started time.Time) {
	t.Helper()
	ctx := context.Background()
	if ok, err := store.StartInventoryAttempt(ctx, id, attempt, started); err != nil || !ok {
		t.Fatalf("start attempt %d = (%t, %v)", attempt, ok, err)
	}

	settlement := storage.ListingSettlement{
		ID:                 id,
		StorageID:          storageID,
		Attempt:            attempt,
		Status:             storage.InventoryInterrupted,
		FinishedAt:         started.Add(time.Second),
		InterruptionReason: storage.InterruptionNetwork,
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil || !settled {
		t.Fatalf("interrupt attempt %d = (%t, %v)", attempt, settled, err)
	}
}

// resumeAttempt makes the interrupted inventory id pending at attempt,
// carrying on from the checkpoint when carriesOn.
func resumeAttempt(t *testing.T, store *Store, storageID extid.StorageID, id extid.Payload, attempt int64, carriesOn bool) {
	t.Helper()
	resume := storage.ListingResume{ID: id, StorageID: storageID, Attempt: attempt - 1, CarriesOn: carriesOn}
	if _, changed, err := store.ResumeListing(context.Background(), resume); err != nil || !changed {
		t.Fatalf("resume to attempt %d = (%t, %v)", attempt, changed, err)
	}
}
