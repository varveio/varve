// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestInventoryReadsAgreeOnAFreshRecord settles one failed listing and
// reads it by ID and in a list, finding its status, attempt, times and
// listing error.
func TestInventoryReadsAgreeOnAFreshRecord(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := insertTestInventory(t, store, bucket, 1)
	startedAt := inventoryTestTime.Add(time.Minute)
	finishedAt := inventoryTestTime.Add(time.Hour)

	if started, err := store.StartInventoryAttempt(ctx, id, 1, startedAt); err != nil || !started {
		t.Fatalf("start = (%t, %v)", started, err)
	}
	settleTestListing(t, store, storage.ListingSettlement{
		ID:           id,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   finishedAt,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}},
	})

	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != storage.InventoryFailed || record.Attempt == nil || *record.Attempt != 1 ||
		!record.CreatedAt.Equal(inventoryTestTime) || record.AttemptStartedAt == nil || !record.AttemptStartedAt.Equal(startedAt) ||
		record.FinishedAt == nil || !record.FinishedAt.Equal(finishedAt) ||
		record.ListingError == nil || record.ListingError.Code != "LISTING_FAILED" || record.ListingError.Details["reason"] != "network" {
		t.Fatalf("GetInventoryRecord = %+v", record)
	}
	records, total, err := store.ListInventoryRecords(ctx, storage.InventoryFilter{}, nil, 10)
	if err != nil || total != 1 || len(records) != 1 || !reflect.DeepEqual(records[0], record) {
		t.Fatalf("ListInventoryRecords = (%+v, %d, %v), want [%+v]", records, total, err, record)
	}
}
