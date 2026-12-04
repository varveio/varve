// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// missingStore is the record's store whose lookup of an imported listing,
// once it has found none, says so on missed and waits for release: two
// imports held there have both missed before either records the listing.
type missingStore struct {
	*Store
	missed  chan struct{}
	release chan struct{}
}

func (store missingStore) FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (storage.InventoryRecord, bool, error) {
	record, found, err := store.Store.FindExternalInventory(ctx, id, location, manifestSHA256)
	if err == nil && !found {
		store.missed <- struct{}{}
		<-store.release
	}
	return record, found, err
}

// oneListing reads the same whole listing of the storage at every
// location.
type oneListing struct {
	listing storage.ImportedListing
}

func (reader oneListing) ReadListing(context.Context, string, storage.RefreshBinding) (storage.ImportedListing, error) {
	return reader.listing, nil
}

// importResult is what one Import answered.
type importResult struct {
	record  storage.InventoryRecord
	created bool
	err     error
}

// TestConcurrentImportsOfOneListingRecordItOnce runs two imports of the
// same listing that both miss the lookup of a recorded one before either
// records it: one row is written, one import answers it created, and both
// answer its ID.
func TestConcurrentImportsOfOneListingRecordItOnce(t *testing.T) {
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	held := missingStore{Store: store, missed: make(chan struct{}, 2), release: make(chan struct{})}
	size := int64(3)
	reader := oneListing{storage.ImportedListing{
		ManifestSHA256:    strings.Repeat("c", 64),
		OfStorage:         true,
		Whole:             true,
		ListingStartedAt:  &inventoryTestTime,
		ListingFinishedAt: &inventoryTestTime,
		Full:              true,
		FileCount:         3,
		SizeBytes:         &size,
	}}
	importer := storage.NewInventoryImporter(held, reader, nil, "", nil, nil)

	results := make(chan importResult, 2)
	for range 2 {
		go func() {
			record, created, err := importer.Import(context.Background(), bucket, storage.InventoryImportRequest{Location: "gs://listings/archive/"})
			results <- importResult{record, created, err}
		}()
	}
	release := sync.OnceFunc(func() { close(held.release) })
	defer release()
	for range 2 {
		select {
		case <-held.missed:
		case <-time.After(30 * time.Second):
			t.Fatal("the two imports did not both miss the lookup")
		}
	}
	release()

	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("imports = %v, %v", first.err, second.err)
	}
	if first.created == second.created || first.record.ID != second.record.ID {
		t.Fatalf("imports answered (%s, %t) and (%s, %t)", extid.NewInventoryID(first.record.ID), first.created, extid.NewInventoryID(second.record.ID), second.created)
	}
	var rows int
	if err := store.db.QueryRowContext(t.Context(), `SELECT count(*) FROM inventories`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("the record holds %d inventories", rows)
	}
}
