// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestInventoryBrowserBlockedOpenAllowsOtherInventory(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	first := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	waitForBrowser(t, first.opened, "first open")

	// The first call stays in its opener until cleanup.
	second := startBrowserOpen(t, browser, source, browserBucketID(2), handle)
	second.resume()
	result := waitForBrowser(t, second.result, "different inventory acquisition")
	if result.err != nil {
		t.Fatal(result.err)
	}
}

func TestInventoryBrowserConcurrentOpenSharesEntry(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	id := browserBucketID(1)
	first := startBrowserOpen(t, browser, source, id, handle)
	winner := waitForBrowser(t, first.opened, "first open")
	second := startBrowserOpen(t, browser, source, id, handle)
	discarded := waitForBrowser(t, second.opened, "second open of the same inventory")

	first.resume()
	a := waitForBrowser(t, first.result, "first acquisition")
	second.resume()
	b := waitForBrowser(t, second.result, "second acquisition")
	if a.err != nil || b.err != nil {
		t.Fatalf("acquisitions failed: %v, %v", a.err, b.err)
	}
	if a.lease.listing != winner || b.lease.listing != winner || browser.openCount() != 1 {
		t.Fatal("concurrent acquisitions did not share the first installed entry")
	}
	assertBrowserListingClosed(t, discarded)
	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}
	a.lease.release()
	if _, err := winner.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); err != nil {
		t.Fatalf("shared listing with one lease remaining: %v", err)
	}
	b.lease.release()
	assertBrowserListingClosed(t, winner)
}

func TestInventoryBrowserCloseDuringOpenDiscardsListing(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	pending := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	listing := waitForBrowser(t, pending.opened, "pending open")

	closed := make(chan error, 1)
	go func() { closed <- browser.Close() }()
	if err := waitForBrowser(t, closed, "browser close during open"); err != nil {
		t.Fatal(err)
	}
	pending.resume()
	result := waitForBrowser(t, pending.result, "acquisition after close")
	if !errors.Is(result.err, errBrowserClosed) || result.lease != nil || browser.openCount() != 0 {
		t.Fatalf("acquisition after close = (%v, %v), want no lease or entry and errBrowserClosed", result.lease, result.err)
	}
	assertBrowserListingClosed(t, listing)
}

func browserOpenFixture(t *testing.T) (*inventoryBrowser, inventorySource, storage.InventoryHandleRecord) {
	t.Helper()
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	t.Cleanup(func() { _ = browser.Close() })
	source := bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket")
	return browser, source, fixtureHandle(t, swathFixture(t, s3Fixture))
}

func browserBucketID(value byte) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{value}}}
}

type browserOpenResult struct {
	lease *inventoryLease
	err   error
}

type pendingBrowserOpen struct {
	opened <-chan *swathListing
	result <-chan browserOpenResult
	resume func()
}

func startBrowserOpen(t *testing.T, browser *inventoryBrowser, source inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord) pendingBrowserOpen {
	t.Helper()
	opened := make(chan *swathListing, 1)
	result := make(chan browserOpenResult, 1)
	proceed := make(chan struct{}, 1)
	resume := func() { proceed <- struct{}{} }
	done := make(chan struct{})
	var lease *inventoryLease
	ctx, cancel := context.WithCancel(context.Background())

	t.Cleanup(func() {
		cancel()
		<-done
		lease.release()
	})
	go func() {
		defer close(done)
		var err error
		lease, err = browser.acquireWith(ctx, source, id, handle, func(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
			listing, err := reopenSwathListing(ctx, handle, source, cache)
			if err != nil {
				return nil, err
			}
			opened <- listing
			select {
			case <-proceed:
				return listing, nil
			case <-ctx.Done():
				_ = listing.Close()
				return nil, ctx.Err()
			}
		})
		result <- browserOpenResult{lease, err}
	}()
	return pendingBrowserOpen{opened, result, resume}
}

func waitForBrowser[T any](t *testing.T, ready <-chan T, operation string) T {
	t.Helper()
	select {
	case value := <-ready:
		return value
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", operation)
		var zero T
		return zero
	}
}

func assertBrowserListingClosed(t *testing.T, listing *swathListing) {
	t.Helper()
	if _, err := listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); !errors.Is(err, seekparquet.ErrClosed) {
		t.Fatalf("discarded listing read = %v, want closed", err)
	}
}
