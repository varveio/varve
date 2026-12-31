// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// countedReads is an inventory that notes of each page whether it was asked
// for names alone, and the subtree targets it sums, and can stall the sums
// of chosen keys until their context ends.
type countedReads struct {
	swathsource.Inventory
	mu      *sync.Mutex
	named   *[]bool
	summed  *[]string
	stalled func(key string) bool
}

func (inventory countedReads) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	inventory.mu.Lock()
	*inventory.named = append(*inventory.named, request.OmitValues)
	inventory.mu.Unlock()
	return inventory.Inventory.Page(ctx, request)
}

func (inventory countedReads) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	for _, target := range targets {
		if !target.Subtree {
			continue
		}
		inventory.mu.Lock()
		*inventory.summed = append(*inventory.summed, string(target.Key))
		inventory.mu.Unlock()
		if inventory.stalled != nil && inventory.stalled(string(target.Key)) {
			<-ctx.Done()
			return nil, listing.Evidence{}, ctx.Err()
		}
	}
	return inventory.Inventory.Summarize(ctx, targets, options)
}

// countReads makes the harness's inventory a countedReads.
func countReads(harness browseHarness, stalled func(string) bool) (named *[]bool, summed *[]string, reset func()) {
	mu, named, summed := new(sync.Mutex), new([]bool), new([]string)
	listingread.SetOpenInventoryForTest(harness.Source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return countedReads{Inventory: inventory, mu: mu, named: named, summed: summed, stalled: stalled}, err
	})
	return named, summed, func() {
		mu.Lock()
		defer mu.Unlock()
		*named, *summed = nil, nil
	}
}

// TestBucketNamePageReadsItsPageAlone reads a page in name order with only its
// own prefixes summed, and names alone past it for the total. Any other order
// sums every prefix of the level.
func TestBucketNamePageReadsItsPageAlone(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	named, summed, reset := countReads(harness, nil)

	page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 5})
	if err != nil || len(page.Items) != 5 || page.NextCursor == nil || page.Total == nil || *page.Total != 195 {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	// The first five names are "a", "a b/", "a-1", "a.txt" and "a/".
	if !reflect.DeepEqual(*named, []bool{false, true}) || !reflect.DeepEqual(*summed, []string{"a b/", "a/"}) {
		t.Fatalf("the first page read pages of names alone %t and summed %q, want its page and one of names past it, and its two prefixes", *named, *summed)
	}

	reset()
	if _, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortKind, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if len(*summed) < 120 {
		t.Fatalf("a sort by kind summed %d prefixes, want the whole level's", len(*summed))
	}
}

// TestBucketSortCountsNamesAlone sorts a level exactly at the entry limit: the
// limit is checked on names alone, before any value is read.
func TestBucketSortCountsNamesAlone(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	listingread.SetSortEntriesForTest(harness.Source, 195)
	named, _, _ := countReads(harness, nil)

	page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 10})
	if err != nil || len(page.Items) != 10 || page.Total == nil || *page.Total != 195 {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if !reflect.DeepEqual(*named, []bool{true, false}) {
		t.Fatalf("the sort read pages of names alone %t, want one of names, then one with values", *named)
	}
}

// TestBucketSortedPageOfAClosedListing asks for the next page of a sorted
// level, whose rows are kept, after four other listings closed its own: it
// answers while the listing is intact, and is refused, as any read that opens
// the listing is, once a part is deleted.
func TestBucketSortedPageOfAClosedListing(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	harness.ImportSwath(t, id, directory)
	bySize := explore.EntriesRequest{Sort: explore.EntrySortSize, Limit: 1}
	first, err := harness.Inventories.ListEntries(t.Context(), id, "", bySize)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	var others []extid.StorageID
	for _, name := range []string{"other-1", "other-2", "other-3", "other-4"} {
		other := harness.Bucket(t, name)
		listed := swathtest.Copy(t, directory)
		swathtest.SetSourceBucket(t, listed, name)
		harness.ImportSwath(t, other, listed)
		others = append(others, other)
	}
	browseOthers := func() {
		t.Helper()
		for _, other := range others {
			if _, err := contentsPage(harness, other, "", 1, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	browseOthers()
	bySize.Cursor = first.NextCursor
	next, err := harness.Inventories.ListEntries(t.Context(), id, "", bySize)
	if err != nil || len(next.Items) != 1 {
		t.Fatalf("next page of the intact listing = %+v, %v, want one entry", next, err)
	}

	browseOthers()
	if err := os.Remove(filepath.Join(directory, "data", "part-00001.parquet")); err != nil {
		t.Fatal(err)
	}

	_, err = harness.Inventories.ListEntries(t.Context(), id, "", bySize)
	swathtest.AssertUnusableInventory(t, err)
}

// invalidSize gives the object at key a negative size: as swath does, it
// refuses a page that holds the object unless the page is of names alone.
type invalidSize struct {
	swathsource.Inventory
	key string
}

func (inventory invalidSize) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	page, err := inventory.Inventory.Page(ctx, request)
	for _, entry := range page.Entries {
		if string(entry.Key) == inventory.key && !request.OmitValues {
			negative := &reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("negative")}
			return listing.Page{}, fmt.Errorf("%w: %w", listing.ErrInvalidPage, negative)
		}
	}
	return page, err
}

// TestBucketLevelWithAnInvalidSize counts an object of an invalid size in the
// total, and refuses only the reads that need the size.
func TestBucketLevelWithAnInvalidSize(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, map[string]int64{"a": 1, "b/1": 1, "b/2": 1, "c": 1, "d": 1}))
	listingread.SetSortEntriesForTest(harness.Source, 4) // under the 5 objects, so a sort counts names first
	listingread.SetOpenInventoryForTest(harness.Source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return invalidSize{Inventory: inventory, key: "d"}, err
	})

	byName := explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 2}
	first, err := harness.Inventories.ListEntries(t.Context(), id, "", byName)
	if err != nil || len(first.Items) != 2 || first.NextCursor == nil || first.Total == nil || *first.Total != 4 {
		t.Fatalf("first page = %+v, %v, want 2 of 4 entries", first, err)
	}

	byName.Cursor = first.NextCursor
	for name, request := range map[string]explore.EntriesRequest{
		"the page that shows it": byName,
		"a sort by size":         {Sort: explore.EntrySortSize, Limit: 2},
	} {
		page, err := harness.Inventories.ListEntries(t.Context(), id, "", request)
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != "unreadable" {
			t.Errorf("%s = %+v, %v, want INVENTORY_NOT_USABLE for unreadable", name, page, err)
		}
	}
}

// TestBucketNamePageSizesWhatIsCheap gives a page's prefixes their totals
// by the three rules: a registered prefix its stored totals, with no sum;
// a prefix of at most the row limit the inventory's sum; any other none,
// NotSized, which a usage report of it still sums. The figures given are
// the inventory's own.
func TestBucketNamePageSizesWhatIsCheap(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.OfflineBucket(t, "fixture-bucket")
	sizes := map[string]int64{"big/1": 1, "big/2": 2, "big/3": 3, "kept/1": 10, "kept/2": 20, "kept/3": 30, "kept/4": 40, "small/1": 100, "top": 7}
	if err := harness.Record.ImportInUse(t.Context(), id.String(), swathtest.KeyListing(t, sizes)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.Record.Register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "kept/"}); err != nil {
		t.Fatal(err)
	}
	registered, err := harness.Record.Path(t.Context(), id.String(), "kept/")
	if err != nil || registered.Observation == nil || registered.Observation.InventoryID == nil {
		t.Fatalf("registered kept/ = %+v, %v, want an observation from the inventory", registered, err)
	}
	listingread.SetSizeRowsForTest(harness.Source, 2)
	_, summed, _ := countReads(harness, nil)

	page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]explore.Entry{}
	for _, entry := range page.Items {
		entries[string(entry.Key)] = entry
	}
	if big := entries["big/"]; big.Subtree != nil || !big.NotSized {
		t.Errorf("big/, 3 objects over a limit of 2 = %+v, want it not sized", big)
	}
	if kept := entries["kept/"]; kept.Subtree == nil || kept.Subtree.Files != 4 || kept.Subtree.SizeBytes == nil || *kept.Subtree.SizeBytes != 100 || kept.NotSized || kept.Registration == nil {
		t.Errorf("registered kept/ = %+v, want its stored 4 objects of 100 bytes", kept)
	}
	if small := entries["small/"]; small.Subtree == nil || small.Subtree.Files != 1 || *small.Subtree.SizeBytes != 100 || small.NotSized {
		t.Errorf("small/ = %+v, want 1 object of 100 bytes", small)
	}
	if !reflect.DeepEqual(*summed, []string{"small/"}) {
		t.Errorf("summed %q, want small/ alone", *summed)
	}

	usage, err := harness.Record.Usage(t.Context(), id.String(), apiv1.GetUsageParams{Path: new("big/")})
	if err != nil || usage.Subtree.FileCount == nil || *usage.Subtree.FileCount != 3 || usage.Subtree.SizeBytes == nil || *usage.Subtree.SizeBytes != 6 {
		t.Fatalf("usage of big/ = %+v, %v, want its 3 objects of 6 bytes", usage.Subtree, err)
	}
}

// TestBucketNamePageSumsWithinItsTime sums a page's prefixes smallest
// first, in batches, until the page's time ends: the batches summed before
// keep their figures, and every prefix after is not sized, with no figure,
// a key that is an object and a prefix as well; the page answers soon
// after the time ends.
func TestBucketNamePageSumsWithinItsTime(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, map[string]int64{
		"s3/1": 1, "s3/2": 1, "s3/3": 1,
		"s1/1": 1,
		"s4/":  0, "s4/1": 1, "s4/2": 1, "s4/3": 1,
		"s2/1": 1, "s2/2": 1,
	}))
	listingread.SetSizeTimeBatchForTest(harness.Source, 200*time.Millisecond, 2)
	_, summed, _ := countReads(harness, func(key string) bool { return key == "s3/" })

	started := time.Now()
	page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the page took %s", elapsed)
	}
	if !reflect.DeepEqual(*summed, []string{"s1/", "s2/", "s3/"}) {
		t.Fatalf("summed %q, want s1/, s2/ and s3/, one batch each, smallest first, and nothing after the time ended", *summed)
	}
	want := map[string]bool{"s1/": true, "s2/": true, "s3/": false, "s4/": false}
	for _, entry := range page.Items {
		sized, ok := want[string(entry.Key)]
		if !ok {
			t.Fatalf("unexpected entry %q", entry.Key)
		}
		if (entry.Subtree != nil) != sized || entry.NotSized == sized {
			t.Errorf("%q = %+v, want sized %t", entry.Key, entry, sized)
		}
	}
	if kind := page.Items[3].Kind; kind != explore.EntryKindObjectAndPrefix {
		t.Errorf("s4/ is a %q, want an object and a prefix", kind)
	}
}

// TestBucketNamePageEndsWithItsCaller ends the request while the page sums
// its prefixes, before the page's time does: the page ends as canceled, and
// is not answered with the prefixes not sized.
func TestBucketNamePageEndsWithItsCaller(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, map[string]int64{"s1/1": 1, "s2/1": 1}))
	ctx, leave := context.WithCancel(t.Context())
	countReads(harness, func(string) bool { leave(); return true })

	page, err := harness.Inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 10})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("page = %+v, %v, want the request's cancellation", page, err)
	}
}

// TestBucketSortOfALargeLevelIsRefused orders a level of few entries that
// holds more objects than a page in name order sums under one prefix, and
// refuses every order but name ascending of a level that holds more
// objects than a request reads to size its entries, or that has more
// entries than a sort orders, with SORT_READ_LIMIT and the reason; a
// smaller level is ordered as before.
func TestBucketSortOfALargeLevelIsRefused(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	listingread.SetSizeRowsForTest(harness.Source, 3)

	page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 10})
	if err != nil || len(page.Items) != 10 || string(page.Items[0].Key) != "p119/" || page.Items[0].Subtree == nil {
		t.Fatalf("sort by size of the root, of more objects than a name page sums under a prefix = %+v, %v", page, err)
	}

	store := harness.Backend.Store.(*storesqlite.Store)
	for _, limit := range []struct {
		reason  string
		options listingread.Options
	}{
		{"files", listingread.Options{Usage: &explore.UsageLimits{Rows: 3, Folders: explore.UsageFolderLimit}}},
		{"entries", listingread.Options{SortEntries: 3}},
	} {
		reads := listingread.New(store, limit.options)
		t.Cleanup(func() { _ = reads.Close() })
		explorer := teststorage.NewExplore(store, explore.Readers{Buckets: reads, Usages: reads}, nil)
		for _, request := range []explore.EntriesRequest{
			{Sort: explore.EntrySortSize, Limit: 10},
			{Sort: explore.EntrySortModified, Limit: 10, Descending: true},
			{Sort: explore.EntrySortName, Limit: 10, Descending: true},
		} {
			_, err := explorer.ListEntries(t.Context(), id, "", request)
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeSortReadLimit || refusal.HTTPStatus() != 422 ||
				refusal.Details()["field"] != "sort" || refusal.Details()[map[string]string{"files": "limit_files", "entries": "limit_entries"}[limit.reason]] != int64(3) || refusal.Details()["reason"] != limit.reason {
				t.Errorf("%s: sort %s (descending %t) of the root = %v, want SORT_READ_LIMIT", limit.reason, request.Sort, request.Descending, err)
			}
		}

		page, err := explorer.ListEntries(t.Context(), id, "p002/", explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 10})
		if err != nil || len(page.Items) != 3 || string(page.Items[0].Name) != "o2" {
			t.Fatalf("%s: sort by size of p002/, 3 objects = %+v, %v", limit.reason, page, err)
		}
		if _, err := explorer.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 10}); err != nil {
			t.Fatalf("%s: the root in name order = %v", limit.reason, err)
		}
	}
}

// TestReadOnlyKeepsNoPageItsTimeCutShort asks a read-only server twice for
// a page whose time to size its prefixes ends before one is summed: the
// page is answered with that prefix not sized, and not kept, so the second
// request reads it again and, the inventory now quick, sizes it.
func TestReadOnlyKeepsNoPageItsTimeCutShort(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.OfflineBucket(t, "fixture-bucket")
	if err := harness.Record.ImportInUse(t.Context(), id.String(), swathtest.KeyListing(t, map[string]int64{"d/s1/1": 1, "d/s2/1": 1, "d/s2/2": 1})); err != nil {
		t.Fatal(err)
	}
	listingread.SetSizeTimeBatchForTest(harness.Source, 100*time.Millisecond, 0)
	var stall atomic.Bool
	stall.Store(true)
	countReads(harness, func(string) bool { return stall.Load() })

	// The read-only record a read-only server keeps answers over.
	store, found, err := storesqlite.OpenReadOnly(t.Context(), harness.Database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetListingHome(string(harness.Home))
	handler := apiHandler(server.Backend{ReadOnly: true, Service: harness.Backend.Service, Explore: harness.Inventories, Store: store})
	sized := func() bool {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/storage/"+id.String()+"/entries?path=d/", nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("entries = %d %s", response.Code, response.Body)
		}
		return !strings.Contains(response.Body.String(), `"code":"not_summed"`)
	}

	if sized() {
		t.Fatal("a page whose time to size ended sized its prefixes")
	}
	stall.Store(false)
	if !sized() {
		t.Error("the page cut short was answered again from what was kept")
	}
}
