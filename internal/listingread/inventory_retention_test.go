// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// closeLister stops the record's lister and waits until every listing it
// carried has settled and what that settlement left to do after its
// commit is done.
func (record *listerRecord) closeLister(t *testing.T) {
	t.Helper()
	if err := record.backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// TestLatestRetentionWhilePaging holds the reader before it opens the
// inventory view. Its lease must survive replacement and cache eviction
// long enough to finish the page with a cursor for the retired listing.
func TestLatestRetentionWhilePaging(t *testing.T) {
	record := newListerRecord(t)
	first, _ := record.CompletedListing(t)
	storageID := record.Inventory(t, first)["storage_id"].(string)
	id, err := extid.ParseStorageID(storageID)
	if err != nil {
		t.Fatal(err)
	}

	record.useLatestRetention(t)

	// Give the paging reader its own browser over the already configured store.
	store := record.store
	source := New(store, Options{})
	defer source.Close()
	service := teststorage.NewExplore(store, explore.Readers{Buckets: source}, nil)

	held := make(chan struct{})
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		close(held)
		<-proceed
		return swathsource.OpenInventory(dataset)
	}

	request := explore.EntriesRequest{Limit: 1}
	type pageResult struct {
		cursor *string
		err    error
	}
	result := make(chan pageResult, 1)
	go func() {
		page, err := service.ListEntries(t.Context(), id, "data", request)
		result <- pageResult{cursor: page.NextCursor, err: err}
	}()
	select {
	case <-held:
	case page := <-result:
		t.Fatalf("reader exited before holding its lease: %v", page.err)
	case <-time.After(10 * time.Second):
		t.Fatal("reader did not reach the page barrier")
	}

	second, _ := record.CompletedListing(t)
	record.closeLister(t)
	if got := record.ManagedIDs(t); !slices.Equal(got, []string{second}) {
		t.Errorf("inventories after replacement = %v, want only %s", got, second)
	}
	record.WantDropped(t, storageID, first)
	if files := swathtest.FilesOf(record.inventoryFiles(t), first); len(files) != 0 {
		t.Errorf("retired listing still has files: %v", files)
	}

	source.inventories.forget(id)
	release()
	select {
	case page := <-result:
		if page.err != nil || page.cursor == nil {
			t.Fatalf("in-flight page cursor = %v, error = %v", page.cursor, page.err)
		}
		request.Cursor = page.cursor
	case <-time.After(10 * time.Second):
		t.Fatal("reader did not finish after releasing the page barrier")
	}

	source.openInventory = swathsource.OpenInventory
	if _, err := service.ListEntries(t.Context(), id, "data", request); !swathtest.HasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("cursor for retired listing = %v, want INVALID_CURSOR", err)
	}
}

func (record *listerRecord) useLatestRetention(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE storage_resources SET inventory_retention = 'latest' WHERE slug = 'work'"); err != nil {
		t.Fatal(err)
	}
}

// TestLatestRetentionDuringAdmission pauses a cold admission between its
// manifest read and its first data-part open, as in reopenSwathListing.
func TestLatestRetentionDuringAdmission(t *testing.T) {
	record := newListerRecord(t)
	first, folder := record.CompletedListing(t)
	storageID := record.Inventory(t, first)["storage_id"].(string)
	id, err := extid.ParseStorageID(storageID)
	if err != nil {
		t.Fatal(err)
	}
	record.useLatestRetention(t)

	browser := newInventoryBrowser(record.store)
	defer browser.Close()
	handle, found, err := browser.handle(t.Context(), id)
	if err != nil || !found || handle.Location != folder {
		t.Fatalf("first listing handle = %v, found = %v, error = %v", handle, found, err)
	}

	lease, err := browser.acquireWith(t.Context(), inventorySource{}, id, handle, func(ctx context.Context, handle storage.InventoryHandleRecord, _ inventorySource, _ *objfile.ByteCache) (*swathListing, error) {
		listing, err := openLocalDataset(ctx, handle.Location, seekparquet.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if len(listing.dataset.Metadata().Manifest.Parts) == 0 {
			_ = listing.Close()
			t.Fatal("manifest has no data part left to open")
		}

		// Hold admission here until replacement has retired the row and files.
		record.CompletedListing(t)
		record.closeLister(t)
		record.WantDropped(t, storageID, first)
		if err := listing.dataset.CheckSchema(ctx); err != nil {
			return nil, errors.Join(err, listing.Close())
		}
		return listing, nil
	})
	defer lease.release()
	if !swathtest.HasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("open inventory parts after replacement: %v, want INVALID_CURSOR", err)
	}
}
