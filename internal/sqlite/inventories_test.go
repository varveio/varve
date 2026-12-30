// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

var inventoryTestTime = time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

func testInventoryBucket(t *testing.T, store *Store, value byte) extid.StorageID {
	t.Helper()
	record := storage.BucketRecord{ID: extid.Payload{value}, Slug: "bucket-" + string(rune('a'+value)), Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "bucket-" + string(rune('a'+value)), CreatedAt: inventoryTestTime, UpdatedAt: inventoryTestTime}
	addTestBucket(t, store, record)
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
}

// insertTestInventory records a managed inventory of storageID pending at
// its first attempt and returns its ID.
func insertTestInventory(t *testing.T, store *Store, storageID extid.StorageID, value byte) extid.Payload {
	t.Helper()
	id := extid.Payload{0xa0, value}
	pending := storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: inventoryTestTime, Anonymous: true}
	if _, created, err := store.InsertPendingInventory(context.Background(), pending); err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	return id
}

// settleTestInventory ends the active inventory id of storageID at its
// first attempt in status, with a result that only a completed status keeps
// and a listing error that only a failed one does, and returns its ID.
func settleTestInventory(t *testing.T, store *Store, storageID extid.StorageID, id extid.Payload, status storage.InventoryStatus) extid.Payload {
	t.Helper()
	settleTestListing(t, store, storage.ListingSettlement{
		ID:           id,
		StorageID:    storageID,
		Attempt:      1,
		Status:       status,
		FinishedAt:   inventoryTestTime,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED"},
		Result: &storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         new(int64(0)),
			ListingStartedAt:  new(inventoryTestTime),
			ListingFinishedAt: inventoryTestTime,
			ManifestSHA256:    strings.Repeat("a", 64),
		},
	})
	return id
}

// settleTestListing settles an active managed inventory as settlement
// says, registering no folder.
func settleTestListing(t *testing.T, store *Store, settlement storage.ListingSettlement) {
	t.Helper()
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(context.Background(), settlement, "", noFolders); err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}
}

// testInventoryUse puts the completed inventory id of storageID in use
// with handle, through a read of its run that captured no path: every
// registered path keeps its observation.
func testInventoryUse(storageID extid.StorageID, id extid.Payload, handle storage.InventoryHandleRecord) storage.InventoryUse {
	return storage.InventoryUse{
		StorageID:   storageID,
		InventoryID: id,
		Handle:      handle,
		Read: storage.PathRead{
			StorageID:   storageID,
			Source:      storage.ObservationSourceInventory,
			InventoryID: &id,
			Run:         handle.ManifestSHA256,
			BeganAt:     handle.PublishedAt,
			EndedAt:     handle.PublishedAt,
			Captured:    map[string]bool{},
			Found:       map[string]storage.ObservationRecord{},
		},
	}
}

// useTestInventory puts the completed inventory id of storageID in use
// with handle (testInventoryUse) and fails unless it is.
func useTestInventory(t *testing.T, store *Store, storageID extid.StorageID, id extid.Payload, handle storage.InventoryHandleRecord) {
	t.Helper()
	result, err := store.PutInventoryInUse(context.Background(), testInventoryUse(storageID, id, handle), inventoryTestTime)
	if err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}
}
