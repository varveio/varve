// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestRemoteHandleWithoutSnapshotNeverRepins(t *testing.T) {
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	_, err := browser.acquire(context.Background(), inventorySource{}, extid.StorageID{}, storage.InventoryHandleRecord{Location: "s3://unavailable-fixture/dataset/"})
	if !errors.Is(err, errInvalidBrowseInventory) {
		t.Fatalf("unsealed remote handle = %v", err)
	}
}

func TestInventoryBrowserAcquireHonorsCancellation(t *testing.T) {
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := browser.acquire(ctx, inventorySource{}, extid.StorageID{}, storage.InventoryHandleRecord{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled browser acquisition = %v", err)
	}
}
