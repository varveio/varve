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

// insertTestImport records a completed external inventory of storageID
// listed at location and returns its ID.
func insertTestImport(t *testing.T, store *Store, storageID extid.StorageID, value byte, location string) extid.Payload {
	t.Helper()
	count := int64(3)
	row := storage.ExternalInventory{
		ID:         extid.Payload{0xe0, value},
		StorageID:  storageID,
		Location:   location,
		ImportedAt: inventoryTestTime,
		Snapshot:   []byte("pins-" + location),
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &count,
			ListingStartedAt:  new(inventoryTestTime),
			ListingFinishedAt: inventoryTestTime,
			ManifestSHA256:    strings.Repeat("c", 64),
		},
	}
	if _, created, err := store.InsertExternalInventory(context.Background(), row); err != nil || !created {
		t.Fatalf("insert external inventory = (%t, %v)", created, err)
	}
	return row.ID
}

func testImportHandle(location string) storage.InventoryHandleRecord {
	return storage.InventoryHandleRecord{
		Location:       location,
		PublishedAt:    inventoryTestTime,
		ManifestSHA256: strings.Repeat("c", 64),
		AttachedAt:     inventoryTestTime,
		Snapshot:       []byte("pins-" + location),
	}
}
