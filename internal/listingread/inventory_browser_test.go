// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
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

// Callers that ask at once for one inventory wait for one opening of it, and
// each holds a lease of its own.
func TestInventoryBrowserConcurrentCallersShareOneOpening(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	id := browserBucketID(1)
	first := startBrowserOpen(t, browser, source, id, handle)
	listing := waitForBrowser(t, first.opened, "first open")
	second := startBrowserOpen(t, browser, source, id, handle)
	third := startBrowserOpen(t, browser, source, id, handle)
	waitForBrowser(t, second.waiting, "second caller")
	waitForBrowser(t, third.waiting, "third caller")

	first.resume()
	var leases []*inventoryLease
	for _, pending := range []pendingBrowserOpen{first, second, third} {
		result := waitForBrowser(t, pending.result, "acquisition")
		if result.err != nil || result.lease.listing != listing {
			t.Fatalf("acquisition = %+v, want the one opening's listing", result)
		}
		leases = append(leases, result.lease)
	}
	if len(second.opened)+len(third.opened) != 0 || browser.instances != 1 || browser.leases != 3 || browser.openCount() != 1 {
		t.Fatalf("%d openings gave %d leases and %d current, want 1, 3 and 1", browser.instances, browser.leases, browser.openCount())
	}
	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}
	leases[0].release()
	leases[2].release()
	if _, err := listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); err != nil {
		t.Fatalf("shared listing with one lease remaining: %v", err)
	}
	leases[1].release()
	assertBrowserListingClosed(t, listing)
}

// The caller that began an opening leaves it to the one that still waits.
func TestInventoryBrowserOpeningOutlivesItsFirstCaller(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	first := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	listing := waitForBrowser(t, first.opened, "first open")
	second := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	waitForBrowser(t, second.waiting, "second caller")

	first.cancel()
	if result := waitForBrowser(t, first.result, "the canceled acquisition"); !errors.Is(result.err, context.Canceled) {
		t.Fatalf("canceled acquisition = %+v, want its cancellation", result)
	}
	first.resume()
	if result := waitForBrowser(t, second.result, "second acquisition"); result.err != nil || result.lease.listing != listing {
		t.Fatalf("second acquisition = %+v, want the first's listing", result)
	}
}

// Once every caller has left, the opening is ended, and the last to leave
// returns with what it had read closed. The next call opens again.
func TestInventoryBrowserEndsAnOpeningNobodyWaitsFor(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	first := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	listing := waitForBrowser(t, first.opened, "first open")
	second := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	waitForBrowser(t, second.waiting, "second caller")

	first.cancel()
	waitForBrowser(t, first.result, "first acquisition")
	second.cancel()
	if result := waitForBrowser(t, second.result, "second acquisition"); !errors.Is(result.err, context.Canceled) {
		t.Fatalf("canceled acquisition = %+v, want its cancellation", result)
	}
	assertBrowserListingClosed(t, listing)
	if len(browser.openings) != 0 || browser.openCount() != 0 {
		t.Fatalf("%d openings and %d inventories remain, want none", len(browser.openings), browser.openCount())
	}

	lease, err := browser.acquireWith(t.Context(), source, browserBucketID(1), handle, openForTest)
	if err != nil {
		t.Fatal(err)
	}
	lease.release()
}

// Every caller of an opening that fails has its failure, and the next call
// opens again.
func TestInventoryBrowserFailedOpeningIsTriedAgain(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	failure := errors.New("the store did not answer")
	proceed := make(chan struct{})
	results := make(chan error, 2)
	for range cap(results) {
		ctx, waiting := newWaitingContext(t.Context())
		go func() {
			_, err := browser.acquireWith(ctx, source, browserBucketID(1), handle, func(context.Context, storage.InventoryHandleRecord, inventorySource, *objfile.ByteCache) (*swathListing, error) {
				<-proceed
				return nil, failure
			})
			results <- err
		}()
		waitForBrowser(t, waiting, "a caller")
	}
	close(proceed)
	for range cap(results) {
		if err := waitForBrowser(t, results, "a failed acquisition"); !errors.Is(err, failure) {
			t.Fatalf("acquisition = %v, want %v", err, failure)
		}
	}
	lease, err := browser.acquireWith(t.Context(), source, browserBucketID(1), handle, openForTest)
	if err != nil {
		t.Fatal(err)
	}
	lease.release()
}

// An inventory forgotten while it is opened is read by the caller that
// waits, and does not become the storage's open inventory.
func TestInventoryBrowserForgetDuringOpen(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	pending := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	listing := waitForBrowser(t, pending.opened, "pending open")
	browser.forget(browserBucketID(1))
	pending.resume()
	result := waitForBrowser(t, pending.result, "acquisition")
	if result.err != nil || result.lease.listing != listing || browser.openCount() != 0 {
		t.Fatalf("acquisition = %+v with %d inventories open, want its listing and none", result, browser.openCount())
	}
	result.lease.release()
	assertBrowserListingClosed(t, listing)
}

// An opening of the inventory a storage had before, which ends after the
// opening of the one it has now, does not take its place, nor does a caller
// that joins it.
func TestInventoryBrowserLateOpeningKeepsTheNewerInventory(t *testing.T) {
	browser, source, older := browserOpenFixture(t)
	id := browserBucketID(1)
	newer := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	first := startBrowserOpen(t, browser, source, id, older)
	old := waitForBrowser(t, first.opened, "the older inventory's open")
	second := startBrowserOpen(t, browser, source, id, newer)
	current := waitForBrowser(t, second.opened, "the newer inventory's open")
	second.resume()
	waitForBrowser(t, second.result, "the newer inventory's acquisition").lease.release()

	third := startBrowserOpen(t, browser, source, id, older)
	waitForBrowser(t, third.waiting, "a caller of the older inventory")
	first.resume()
	for _, pending := range []pendingBrowserOpen{first, third} {
		result := waitForBrowser(t, pending.result, "the older inventory's acquisition")
		if result.err != nil || result.lease.listing != old {
			t.Fatalf("the older inventory's acquisition = %+v, want its listing", result)
		}
		result.lease.release()
	}
	assertBrowserListingClosed(t, old)
	if entry := browser.open[id.String()]; entry == nil || entry.listing != current {
		t.Fatalf("the storage's open inventory is %+v, want the newer one", entry)
	}
}

// A caller that joins an opening checks the manifest again, which the
// opening can have read before the call.
func TestInventoryBrowserJoinedOpeningChecksTheManifest(t *testing.T) {
	browser, source, _ := browserOpenFixture(t)
	handle := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	first := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	waitForBrowser(t, first.opened, "first open")
	if err := os.Remove(filepath.Join(handle.Location, seekparquet.ManifestName)); err != nil {
		t.Fatal(err)
	}
	second := startBrowserOpen(t, browser, source, browserBucketID(1), handle)
	waitForBrowser(t, second.waiting, "second caller")
	first.resume()
	if result := waitForBrowser(t, second.result, "second acquisition"); !errors.Is(result.err, errDatasetMissing) || result.lease != nil {
		t.Fatalf("second acquisition = %+v, want a missing manifest", result)
	}
}

// Each caller is refused for itself: one refused neither joins an opening
// nor disturbs it.
func TestInventoryBrowserRefusesBeforeJoining(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	refused := errors.New("not this caller")
	browser.limits = &settings{checkRemote: func(ctx context.Context, _ string) error {
		if ctx.Value(refusedCaller{}) != nil {
			return refused
		}
		return nil
	}}
	remote := handle
	remote.Location = "s3://fixture-bucket/listing/"
	open := func(ctx context.Context) error {
		lease, err := browser.acquireWith(ctx, source, browserBucketID(1), remote, func(ctx context.Context, _ storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		lease.release()
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	ctx, waiting := newWaitingContext(ctx)
	first := make(chan error, 1)
	go func() { first <- open(ctx) }()
	waitForBrowser(t, waiting, "first caller")
	if err := open(context.WithValue(t.Context(), refusedCaller{}, true)); !errors.Is(err, refused) {
		t.Errorf("a refused caller = %v, want its refusal", err)
	}
	browser.mu.Lock()
	if len(browser.openings) != 1 || browser.openings[0].waiting != 1 {
		t.Errorf("openings = %+v, want one that the first caller waits for", browser.openings)
	}
	browser.mu.Unlock()
	cancel()
	if err := waitForBrowser(t, first, "first acquisition"); !errors.Is(err, context.Canceled) {
		t.Errorf("first acquisition = %v, want its cancellation", err)
	}
}

type refusedCaller struct{}

// An opening the store never answers ends at its own limit, though its
// caller has none.
func TestInventoryBrowserOpeningEndsAtItsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
		began := time.Now()
		_, err := browser.acquireWith(t.Context(), inventorySource{}, browserBucketID(1), storage.InventoryHandleRecord{}, func(ctx context.Context, _ storage.InventoryHandleRecord, _ inventorySource, _ *objfile.ByteCache) (*swathListing, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) != inventoryOpenLimit {
			t.Errorf("acquisition = %v after %v, want the limit's end after %v", err, time.Since(began), inventoryOpenLimit)
		}
	})
}

// A panic of an opening is its caller's, which a server answers for that
// request alone.
func TestInventoryBrowserOpeningPanicsInItsCaller(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	defer func() {
		if value, ok := recover().(string); !ok || !strings.HasPrefix(value, "a broken reader\n") {
			t.Errorf("recovered %v, want the opening's panic", value)
		}
		if len(browser.openings) != 0 {
			t.Error("the opening is still under way")
		}
	}()
	_, _ = browser.acquireWith(t.Context(), source, browserBucketID(1), handle, func(context.Context, storage.InventoryHandleRecord, inventorySource, *objfile.ByteCache) (*swathListing, error) {
		panic("a broken reader")
	})
}

// openForTest opens handle as inventoryBrowser.reopen does.
func openForTest(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
	return reopenSwathListing(ctx, handle, source, cache, DatasetReads{})
}

// waitingContext says when a call first waits for its end, which a caller of
// acquireWith does once an opening counts it.
type waitingContext struct {
	context.Context
	waits func()
}

func (ctx waitingContext) Done() <-chan struct{} {
	ctx.waits()
	return ctx.Context.Done()
}

func newWaitingContext(ctx context.Context) (context.Context, <-chan struct{}) {
	waiting := make(chan struct{})
	return waitingContext{ctx, sync.OnceFunc(func() { close(waiting) })}, waiting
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
	return browser, source, fixtureHandle(t, swathtest.Dataset(t, swathtest.S3Objects))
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
	cancel func()
	// waiting is closed once the caller waits for an opening.
	waiting <-chan struct{}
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
	ctx, waiting := newWaitingContext(ctx)

	t.Cleanup(func() {
		cancel()
		<-done
		lease.release()
	})
	go func() {
		defer close(done)
		var err error
		lease, err = browser.acquireWith(ctx, source, id, handle, func(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
			listing, err := reopenSwathListing(ctx, handle, source, cache, DatasetReads{})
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
	return pendingBrowserOpen{opened, result, resume, cancel, waiting}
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

// TestInventoryBrowserReleasesALeaseOnce gives one lease back twice while
// another lease holds the same inventory, which the browser has retired:
// the inventory stays open for that lease, and is closed when it is given
// back.
func TestInventoryBrowserReleasesALeaseOnce(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	id := browserBucketID(1)
	first, err := browser.acquire(t.Context(), source, id, handle)
	if err != nil {
		t.Fatal(err)
	}
	second, err := browser.acquire(t.Context(), source, id, handle)
	if err != nil {
		t.Fatal(err)
	}
	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}

	first.release()
	first.release()
	if _, err := second.listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); err != nil {
		t.Fatalf("an inventory a lease holds was closed: %v", err)
	}
	second.release()
	assertBrowserListingClosed(t, second.listing)
}

// TestInventoryBrowserKeepsFewInventoriesOpen opens one more inventory than
// the browser keeps open. While a lease holds each, none is closed. Opened
// again with no lease held but on the newest, the least recently leased is
// closed and maxOpenInventories stay open, all on one byte cache.
func TestInventoryBrowserKeepsFewInventoriesOpen(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	lease := func(id byte) *inventoryLease {
		t.Helper()
		lease, err := browser.acquire(t.Context(), source, browserBucketID(id), handle)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	readable := func(lease *inventoryLease) error {
		_, err := lease.listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil)
		return err
	}

	held := make([]*inventoryLease, maxOpenInventories+1)
	for i := range held {
		held[i] = lease(byte(i + 1))
	}
	if open := browser.openCount(); open != maxOpenInventories+1 {
		t.Fatalf("%d inventories open while each is leased, want %d", open, maxOpenInventories+1)
	}
	for i, lease := range held {
		if err := readable(lease); err != nil {
			t.Fatalf("leased inventory %d was closed: %v", i+1, err)
		}
	}
	for _, lease := range held {
		lease.release()
	}
	if open := browser.openCount(); open != maxOpenInventories {
		t.Fatalf("%d inventories open once no lease holds them, want %d", open, maxOpenInventories)
	}

	// Inventory 1 was closed as the least recently leased; 2 is now.
	assertBrowserListingClosed(t, held[0].listing)
	lease(3).release()
	newest := lease(byte(maxOpenInventories + 2))
	defer newest.release()
	if open := browser.openCount(); open != maxOpenInventories {
		t.Fatalf("%d inventories open, want %d", open, maxOpenInventories)
	}
	assertBrowserListingClosed(t, held[1].listing)
	for i, lease := range append(held[2:], newest) {
		if lease.entry.cache != browser.cache || browser.cache == nil {
			t.Errorf("inventory %d has a byte cache of its own", i+3)
		}
		if err := readable(lease); err != nil {
			t.Errorf("inventory %d, leased more recently, was closed: %v", i+3, err)
		}
	}
}

// TestInventoryBrowserClosesTheNewestWhenOnlyItIsFree holds a lease on
// maxOpenInventories inventories and gives back one on a newer one: that
// one, the only one no lease holds, is closed, and those leased stay open.
func TestInventoryBrowserClosesTheNewestWhenOnlyItIsFree(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	held := make([]*inventoryLease, maxOpenInventories)
	for i := range held {
		lease, err := browser.acquire(t.Context(), source, browserBucketID(byte(i+1)), handle)
		if err != nil {
			t.Fatal(err)
		}
		held[i] = lease
		defer lease.release()
	}
	newest, err := browser.acquire(t.Context(), source, browserBucketID(maxOpenInventories+1), handle)
	if err != nil {
		t.Fatal(err)
	}
	newest.release()

	if open := browser.openCount(); open != maxOpenInventories {
		t.Fatalf("%d inventories open, want %d", open, maxOpenInventories)
	}
	assertBrowserListingClosed(t, newest.listing)
	for i, lease := range held {
		if _, err := lease.listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); err != nil {
			t.Errorf("leased inventory %d was closed: %v", i+1, err)
		}
	}
}

// TestInventoryBrowserClosesNoInventoryALeaseHolds leases and gives back
// inventories of more storages than it keeps open, from many goroutines at
// once, and reads each while it holds the lease: no read finds its
// inventory closed, and at most maxOpenInventories stay open after.
func TestInventoryBrowserClosesNoInventoryALeaseHolds(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	var wait sync.WaitGroup
	for worker := range 8 {
		wait.Go(func() {
			for i := range 40 {
				id := browserBucketID(byte(1 + (worker+i)%(2*maxOpenInventories)))
				lease, err := browser.acquire(t.Context(), source, id, handle)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := lease.listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil); err != nil {
					t.Errorf("a read under a lease found its inventory closed: %v", err)
				}
				lease.release()
			}
		})
	}
	wait.Wait()
	if open := browser.openCount(); open > maxOpenInventories {
		t.Errorf("%d inventories open, want at most %d", open, maxOpenInventories)
	}
}

// partOfDeep is the part of the fixture's two that a read of deep/ reads
// alone.
const partOfDeep = "data/part-00001.parquet"

// TestInventoryBrowserReadsEachStoragesOwnBytes opens two remote inventories
// whose files have the same names and stored versions, at two locations,
// and reads one's part into the byte cache they share. The other's part,
// then changed at the store under the same version, is read from its own
// location, never from the bytes cached for the first.
func TestInventoryBrowserReadsEachStoragesOwnBytes(t *testing.T) {
	ctx := t.Context()
	t.Setenv("AWS_CA_BUNDLE", "")
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	remote.ServeAlso(t, "copy", directory)
	first := remoteFixtureHandle(ctx, t, "s3://datasets/run/")
	second := remoteFixtureHandle(ctx, t, "s3://datasets/copy/")
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	defer func() { _ = browser.Close() }()
	source := bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket")
	list := func(id byte, handle storage.InventoryHandleRecord) error {
		lease, err := browser.acquire(ctx, source, browserBucketID(id), handle)
		if err != nil {
			return err
		}
		defer lease.release()
		_, err = lease.listing.dataset.SeekParquet().List(ctx, seekparquet.ListQuery{Prefix: []byte("deep/"), Limit: 10, Columns: []string{"size"}}, nil)
		return err
	}

	if err := list(1, first); err != nil {
		t.Fatal(err)
	}
	part, err := os.ReadFile(filepath.Join(directory, partOfDeep))
	if err != nil {
		t.Fatal(err)
	}
	remote.ReplaceIn("copy", partOfDeep, make([]byte, len(part)), `"original"`)
	if err := list(2, second); err == nil {
		t.Error("the second inventory's part was read from the bytes cached for the first")
	}
	if err := list(1, first); err != nil {
		t.Errorf("the first inventory, read again: %v", err)
	}
}

// TestInventoryBrowserClosesAReplacedInventoryFirst opens a storage's
// inventory, then the storage's next one: the first, which no lease holds,
// is closed as the second is read, not once it has been.
func TestInventoryBrowserClosesAReplacedInventoryFirst(t *testing.T) {
	browser, source, handle := browserOpenFixture(t)
	id := browserBucketID(1)
	old, err := browser.acquire(t.Context(), source, id, handle)
	if err != nil {
		t.Fatal(err)
	}
	old.release()

	next := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	lease, err := browser.acquireWith(t.Context(), source, id, next, func(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
		untilClosed(t, old.listing)
		return reopenSwathListing(ctx, handle, source, cache, DatasetReads{})
	})
	if err != nil {
		t.Fatal(err)
	}
	lease.release()
}

// untilClosed waits at most five seconds for listing to be closed.
func untilClosed(t *testing.T, listing *swathListing) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := listing.dataset.SeekParquet().List(t.Context(), seekparquet.ListQuery{Limit: 1}, nil)
		if errors.Is(err, seekparquet.ErrClosed) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the listing replaced read = %v, want closed", err)
		}
		time.Sleep(time.Millisecond)
	}
}

// A private browser, which an unsigned read of a remote inventory reads
// through, opens a recorded dataset with its browser's limits and shares
// none of its open inventories.
func TestAPrivateBrowserReadsWithItsBrowsersLimits(t *testing.T) {
	browser := newInventoryBrowser(noHandles{})
	t.Cleanup(func() { _ = browser.Close() })
	browser.limits = &settings{recordedIndex: 1}

	private := browser.private()
	t.Cleanup(func() { _ = private.Close() })
	if private.limits != browser.limits {
		t.Errorf("a private browser reads with the limits %+v, want its browser's %+v", private.limits, browser.limits)
	}
	if private == browser || len(private.open) != 0 {
		t.Errorf("a private browser shares its browser's open inventories")
	}
}

// TestAPrivateBrowserReadsAsItsBrowserDoes builds the reads LocalOnly and
// with a manifest limit of one byte, and asks the private browser of
// their browser, which an anonymous first measurement of a remote
// inventory reads through, for an inventory kept in an object store and a
// local one: the first is refused READ_ONLY before the store is asked
// anything, and the second past the limit, as the browser itself refuses
// them.
func TestAPrivateBrowserReadsAsItsBrowserDoes(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	home := t.TempDir()
	store, err := sqlite.Open(ctx, filepath.Join(home, "db", "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reads := New(store, Options{RecordHome: home, LocalOnly: true, Datasets: DatasetReads{Limits: seekparquet.Limits{ManifestBytes: 1}}})
	t.Cleanup(func() { _ = reads.Close() })

	private := reads.listingSource.inventories.private()
	t.Cleanup(func() { _ = private.Close() })
	source := bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket")
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}

	remoteHandle := storage.InventoryHandleRecord{Location: "s3://datasets/run/", Snapshot: []byte("pins"), ManifestSHA256: strings.Repeat("0", 64)}
	_, err = private.acquire(ctx, source, id, remoteHandle)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly {
		t.Errorf("a remote inventory = %v, want READ_ONLY", err)
	}
	if got := remote.ConnectionCount(); got != 0 {
		t.Errorf("%d connections reached the object store, want none", got)
	}

	lease, err := private.acquire(ctx, source, id, fixtureHandle(t, directory))
	if err == nil {
		lease.release()
		t.Error("a local inventory past the manifest limit was read")
	}
}

// noHandles is a record with no inventory in use.
type noHandles struct{}

func (noHandles) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, false, nil
}

func (noHandles) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{}, storage.ErrInventoryNotFound
}
