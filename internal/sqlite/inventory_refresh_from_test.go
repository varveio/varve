// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestSetInventoryRefreshFromAnswersWhatItWrote sets a handle's refresh
// preference while another writer changes it right after this update: a
// trigger stands in for that writer, so the stored row then holds the other
// writer's preference. The answer is the row this update left, with the end
// of its inventory's listing, never what the record holds afterwards.
func TestSetInventoryRefreshFromAnswersWhatItWrote(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	store.SetListingHome(t.TempDir())
	bucket := testInventoryBucket(t, store, 1)
	id := insertTestInventory(t, store, bucket, 1)
	sha := strings.Repeat("a", 64)
	finished := inventoryTestTime.Add(time.Minute)
	handle := storage.InventoryHandleRecord{Location: "/record/inventories/run", PublishedAt: inventoryTestTime, ManifestSHA256: sha, AttachedAt: inventoryTestTime, Snapshot: []byte(`{}`)}
	use := testInventoryUse(bucket, id, handle)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:         id,
		StorageID:  bucket,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: inventoryTestTime,
		Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: finished, ManifestSHA256: sha},
		Use:        &use,
	})

	// A trigger is not a statement sqlc can generate a function for.
	_, err := store.db.ExecContext(ctx, `
CREATE TRIGGER other_writer
AFTER UPDATE OF refresh_from ON inventory_handles
WHEN NEW.refresh_from = 'live'
BEGIN
  UPDATE inventory_handles
  SET
    refresh_from = 'inventory'
  WHERE storage_pk = NEW.storage_pk;
END`)
	if err != nil {
		t.Fatal(err)
	}

	stored, err := store.SetInventoryRefreshFrom(ctx, bucket, storage.RefreshFromLive)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RefreshFrom != storage.RefreshFromLive {
		t.Fatalf("answered refresh_from %q, want live, the preference this request wrote", stored.RefreshFrom)
	}
	if stored.ListingFinishedAt == nil || !stored.ListingFinishedAt.Equal(finished) {
		t.Fatalf("answered listing end %v, want %s", stored.ListingFinishedAt, finished)
	}

	now, _, err := store.GetInventoryHandle(ctx, bucket)
	if err != nil || now.RefreshFrom != storage.RefreshFromInventory {
		t.Fatalf("stored afterwards = (%q, %v), want the other writer's inventory", now.RefreshFrom, err)
	}
}
