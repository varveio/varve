// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// CheckInventoryFunc prepares the handle of the whole-storage listing at
// location for binding without putting an inventory in use.
type CheckInventoryFunc func(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error)

// ReadListingFunc reads the listing at location for binding as an import does.
type ReadListingFunc func(ctx context.Context, binding storage.RefreshBinding, location string) (storage.ImportedListing, error)

// AttachBucketHandle records the dataset at location as an external inventory
// and puts it in use on id, returning the stored handle.
func AttachBucketHandle(ctx context.Context, databasePath string, id extid.StorageID, location string, check CheckInventoryFunc) (storage.InventoryHandleRecord, error) {
	store, err := sqlite.Open(ctx, databasePath)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = store.Close() }()

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle, err := check(ctx, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	return RecordInUse(ctx, store, id, handle)
}

// SeedGroupInventory records the listing at location for selected and puts it
// in use, and for a Bucket counts its stored totals.
func SeedGroupInventory(t *testing.T, backend server.Backend, selected extid.StorageID, location string, check CheckInventoryFunc, read ReadListingFunc) {
	t.Helper()
	ctx := t.Context()
	store := RecordStore(t, backend)
	binding, err := store.InventoryAttachmentBinding(ctx, selected)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := check(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := read(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecordResultInUse(ctx, store, selected, handle, ResultOf(listing)); err != nil {
		t.Fatal(err)
	}
	if selected.Type == extid.Bucket {
		if _, err := backend.Service.AnalyzeInventory(ctx, selected, storage.FiguresOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// RecordInUse records the listing handle describes as an external inventory
// of id and puts it in use, in place of an earlier record of the same
// listing, and returns the stored handle.
func RecordInUse(ctx context.Context, store *sqlite.Store, id extid.StorageID, handle storage.InventoryHandleRecord) (storage.InventoryHandleRecord, error) {
	return RecordResultInUse(ctx, store, id, handle, storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(handle.PublishedAt), ListingFinishedAt: handle.PublishedAt, ManifestSHA256: handle.ManifestSHA256})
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
