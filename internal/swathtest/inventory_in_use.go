// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// RecordInUse records the listing handle describes as an external inventory
// of id and puts it in use, in place of an earlier record of the same
// listing, and returns the stored handle.
func RecordInUse(ctx context.Context, store *sqlite.Store, id extid.StorageID, handle storage.InventoryHandleRecord) (storage.InventoryHandleRecord, error) {
	return RecordResultInUse(ctx, store, id, handle, storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: handle.PublishedAt, ManifestSHA256: handle.ManifestSHA256})
}

// ResultOf is the result that a commit records of listing.
func ResultOf(listing storage.ImportedListing) storage.InventoryResult {
	coverage := storage.InventoryCoverageTruncated
	if listing.Full {
		coverage = storage.InventoryCoverageFull
	}
	return storage.InventoryResult{
		Coverage:          coverage,
		UnreadEntriesOnly: listing.UnreadEntriesOnly,
		FileCount:         &listing.FileCount,
		SizeBytes:         listing.SizeBytes,
		AllocatedBytes:    listing.AllocatedBytes,
		LeftOut:           listing.LeftOut,
		ListingStartedAt:  listing.ListingStartedAt,
		ListingFinishedAt: *listing.ListingFinishedAt,
		ManifestSHA256:    listing.ManifestSHA256,
	}
}

// RecordResultInUse is RecordInUse of a listing with result.
func RecordResultInUse(ctx context.Context, store *sqlite.Store, id extid.StorageID, handle storage.InventoryHandleRecord, result storage.InventoryResult) (storage.InventoryHandleRecord, error) {
	now := time.Now().UTC()
	if existing, found, err := store.FindExternalInventory(ctx, id, handle.Location, handle.ManifestSHA256); err != nil {
		return storage.InventoryHandleRecord{}, err
	} else if found {
		if existing.InUse {
			if _, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
				return current, nil
			}, storage.UpdateStorageOptions{Selection: &storage.InventorySelection{}}); err != nil {
				return storage.InventoryHandleRecord{}, err
			}
		}
		if _, _, err := store.DeleteInventory(ctx, existing.ID, ""); err != nil {
			return storage.InventoryHandleRecord{}, err
		}
	}
	inventory, err := extid.NewPayload(now, rand.Reader)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	recorded, _, err := store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: handle.Location, Snapshot: handle.Snapshot, ImportedAt: now,
		Result: result,
	})
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if err := PutInventoryInUse(ctx, store, id, recorded.ID, handle, now); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	stored, _, err := store.GetInventoryHandle(ctx, id)
	return stored, err
}

// PutInventoryInUse puts an already-recorded inventory in use with an
// empty read settlement, as updateStorage with its inventory_id does.
func PutInventoryInUse(ctx context.Context, store *sqlite.Store, id extid.StorageID, inventory extid.Payload, handle storage.InventoryHandleRecord, now time.Time) error {
	handle.InventoryID = &inventory
	handle.AttachedAt = now
	use := storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventory,
		Handle:      handle,
		Read: storage.PathRead{
			StorageID:   id,
			Source:      storage.ObservationSourceInventory,
			InventoryID: &inventory,
			Run:         handle.ManifestSHA256,
			BeganAt:     now,
			EndedAt:     now,
			Captured:    map[string]bool{},
		},
	}
	_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		return current, nil
	}, storage.UpdateStorageOptions{Selection: &storage.InventorySelection{Use: &use}})
	return err
}
