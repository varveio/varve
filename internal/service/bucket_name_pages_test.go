// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathsource"
)

// keyListing is a Swath listing of the S3 Bucket fixture-bucket holding
// the objects of sizes, by key, each modified at the same time, listed
// from a server that answers as S3 does.
func keyListing(t *testing.T, sizes map[string]int64) string {
	t.Helper()
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range sizes {
			if !yield(key) {
				return
			}
		}
	})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><IsTruncated>false</IsTruncated>`)
		for _, key := range keys {
			fmt.Fprint(w, "<Contents><Key>")
			_ = xml.EscapeText(w, []byte(key))
			fmt.Fprintf(w, `</Key><Size>%d</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>STANDARD</StorageClass></Contents>`, sizes[key])
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()

	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{
		Source: "s3://fixture-bucket", EndpointURL: provider.URL, S3Region: "us-east-1",
		Anonymous: true, Output: location,
	}); err != nil {
		t.Fatal(err)
	}
	return location
}

// wideLevel is a root level of many children of every kind: prefixes
// holding one to three objects, objects, a folder marker with nothing
// under it, a folder marker with a key under it, and names with
// characters that need escaping or are not ASCII.
func wideLevel() map[string]int64 {
	sizes := map[string]int64{
		"marker/":         0,
		"kept/":           0,
		"kept/inside.txt": 5,
		"a b/x":           1,
		"c+d/x":           2,
		"e%41/x":          3,
		"f&g<h>/x":        4,
		"ü/日本.txt":        6,
		"x?y":             7,
		"x/":              0,
		"x/y":             8,
		// A name and a prefix of the same stem, the bytes on either side of
		// "/", and an empty segment.
		"a":     9,
		"a/x":   10,
		"a-1":   11,
		"a.txt": 12,
		"a0":    13,
		"e//x":  14,
		"e/y":   15,
	}
	for index := range 120 {
		for object := range index%3 + 1 {
			sizes[fmt.Sprintf("p%03d/o%d", index, object)] = int64(10*index + object)
		}
	}
	for index := range 60 {
		sizes[fmt.Sprintf("o%03d", index)] = int64(index)
	}
	return sizes
}

// namePages lists path from the inventory in name order, limit entries a
// page, following each page's cursor to the end.
func namePages(t *testing.T, service *explore.Service, id extid.StorageID, path string, limit int) []explore.EntryPage {
	t.Helper()
	var pages []explore.EntryPage
	request := explore.EntriesRequest{Sort: explore.EntrySortName, Limit: limit}
	for {
		page, err := service.ListEntries(t.Context(), id, path, request)
		if err != nil {
			t.Fatalf("page %d of %q = %v", len(pages), path, err)
		}
		pages = append(pages, page)
		if page.NextCursor == nil {
			return pages
		}
		if len(pages) > 1000 {
			t.Fatal("the pages do not end")
		}
		request.Cursor = page.NextCursor
	}
}

// TestBucketNamePagesAreTheLevelInOrder pages through a wide level in name
// order, a few entries at a time, and through each of its prefixes: the
// pages together are the level as one read of it all ordered by name
// gives it, each entry once, with the same kinds and figures, every
// prefix summed. Only the first page has a total, the level's, which it
// counts past itself for a level of a few entries.
func TestBucketNamePagesAreTheLevelInOrder(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, keyListing(t, wideLevel()))

	for _, path := range []string{"", "p007/", "kept/", "x/", "a/", "e/"} {
		whole, err := harness.inventories.ListEntries(t.Context(), id, path, explore.EntriesRequest{Sort: explore.EntrySortName, Descending: true, Limit: 1000})
		if err != nil || whole.NextCursor != nil || whole.Total == nil {
			t.Fatalf("whole level %q = %+v, %v", path, whole, err)
		}
		want := slices.Clone(whole.Items)
		slices.Reverse(want)

		for _, limit := range []int{1, 7, 1000} {
			var got []explore.Entry
			pages := namePages(t, harness.inventories, id, path, limit)
			for index, page := range pages {
				got = append(got, page.Items...)
				if (page.Total != nil) != (index == 0) || index == 0 && *page.Total != *whole.Total {
					t.Errorf("page %d of %d of %q by %d has total %v, want the level's %d on the first page alone", index, len(pages), path, limit, page.Total, *whole.Total)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("pages of %q by %d differ from the whole level:\n got %s\nwant %s", path, limit, entryNames(got), entryNames(want))
			}
		}
	}

	kinds := map[string]explore.EntryKind{}
	for _, entry := range namePages(t, harness.inventories, id, "", 1000)[0].Items {
		kinds[string(entry.Key)] = entry.Kind
		if (entry.Kind == explore.EntryKindPrefix || entry.Kind == explore.EntryKindObjectAndPrefix) && (entry.Subtree == nil || entry.NotSized) {
			t.Errorf("small prefix %q is not sized", entry.Key)
		}
	}
	for key, kind := range map[string]explore.EntryKind{"marker/": explore.EntryKindObject, "kept/": explore.EntryKindObjectAndPrefix, "p000/": explore.EntryKindPrefix, "o000": explore.EntryKindObject, "x?y": explore.EntryKindObject, "a b/": explore.EntryKindPrefix, "ü/": explore.EntryKindPrefix, "a": explore.EntryKindObject, "a/": explore.EntryKindPrefix, "a-1": explore.EntryKindObject, "a0": explore.EntryKindObject} {
		if kinds[key] != kind {
			t.Errorf("%q is a %q, want %q", key, kinds[key], kind)
		}
	}
}

func entryNames(entries []explore.Entry) string {
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = string(entry.Name)
	}
	return strings.Join(names, " ")
}

// countedReads is an inventory that counts its pages and the subtree
// targets it sums, and can stall the sums of chosen keys until their
// context ends.
type countedReads struct {
	swathsource.Inventory
	mu      *sync.Mutex
	pages   *int
	summed  *[]string
	stalled func(key string) bool
}

func (inventory countedReads) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	inventory.mu.Lock()
	*inventory.pages++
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
func countReads(harness browseHarness, stalled func(string) bool) (pages *int, summed *[]string, reset func()) {
	mu, pages, summed := new(sync.Mutex), new(int), new([]string)
	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return countedReads{Inventory: inventory, mu: mu, pages: pages, summed: summed, stalled: stalled}, err
	}
	return pages, summed, func() {
		mu.Lock()
		defer mu.Unlock()
		*pages, *summed = 0, nil
	}
}

// TestBucketNamePageReadsItsPageAlone lists the first few entries of a
// level of hundreds: one page of the inventory is read, and only the
// prefixes on the page are summed; the level's names past it are counted
// for its total, a page of names that sums nothing. Reading the whole
// level, as every order but name does, reads every page of it and sums
// every prefix.
func TestBucketNamePageReadsItsPageAlone(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, keyListing(t, wideLevel()))
	pages, summed, reset := countReads(harness, nil)

	page, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 5})
	if err != nil || len(page.Items) != 5 || page.NextCursor == nil || page.Total == nil || *page.Total <= 5 {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	// The first five names are "a", "a b/", "a-1", "a.txt" and "a/".
	if *pages != 2 || !reflect.DeepEqual(*summed, []string{"a b/", "a/"}) {
		t.Fatalf("the first page read %d pages and summed %q, want its page and one of names past it, and its two prefixes", *pages, *summed)
	}

	reset()
	if _, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortKind, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if len(*summed) < 120 {
		t.Fatalf("a sort by kind summed %d prefixes, want the whole level's", len(*summed))
	}
}

// TestBucketNamePageSizesWhatIsCheap gives a page's prefixes their totals
// by the three rules: a registered prefix its stored totals, with no sum;
// a prefix of at most the row limit the inventory's sum; any other none,
// NotSized, which a usage report of it still sums. The figures given are
// the inventory's own.
func TestBucketNamePageSizesWhatIsCheap(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	sizes := map[string]int64{"big/1": 1, "big/2": 2, "big/3": 3, "kept/1": 10, "kept/2": 20, "kept/3": 30, "kept/4": 40, "small/1": 100, "top": 7}
	if err := harness.record.importInUse(t.Context(), id.String(), keyListing(t, sizes)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.record.register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "kept/"}); err != nil {
		t.Fatal(err)
	}
	registered, err := harness.record.path(t.Context(), id.String(), "kept/")
	if err != nil || registered.Observation == nil || registered.Observation.InventoryID == nil {
		t.Fatalf("registered kept/ = %+v, %v, want an observation from the inventory", registered, err)
	}
	harness.source.sizeRows = 2
	_, summed, _ := countReads(harness, nil)

	page, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Limit: 10})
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

	usage, err := harness.record.usage(t.Context(), id.String(), apiv1.GetUsageParams{Path: new("big/")})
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
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, keyListing(t, map[string]int64{
		"s3/1": 1, "s3/2": 1, "s3/3": 1,
		"s1/1": 1,
		"s4/":  0, "s4/1": 1, "s4/2": 1, "s4/3": 1,
		"s2/1": 1, "s2/2": 1,
	}))
	harness.source.sizeTime, harness.source.sizeBatch = 200*time.Millisecond, 2
	_, summed, _ := countReads(harness, func(key string) bool { return key == "s3/" })

	started := time.Now()
	page, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Limit: 10})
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

// TestBucketSortOfALargeLevelIsRefused orders a level of few entries that
// holds more objects than a page in name order sums under one prefix, and
// refuses every order but name ascending of a level that holds more
// objects than a request reads to size its entries, or that has more
// entries than a sort orders, with SORT_READ_LIMIT and the reason; a
// smaller level is ordered as before.
func TestBucketSortOfALargeLevelIsRefused(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, keyListing(t, wideLevel()))
	harness.source.sizeRows = 3

	page, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 10})
	if err != nil || len(page.Items) != 10 || string(page.Items[0].Key) != "p119/" || page.Items[0].Subtree == nil {
		t.Fatalf("sort by size of the root, of more objects than a name page sums under a prefix = %+v, %v", page, err)
	}

	read := explore.UsageReadLimit
	t.Cleanup(func() { explore.UsageReadLimit = read })
	for _, limit := range []struct {
		reason string
		set    func(int64)
	}{
		{"files", func(limit int64) { explore.UsageReadLimit, harness.source.sortEntries = limit, sortEntryLimit }},
		{"entries", func(limit int64) { explore.UsageReadLimit, harness.source.sortEntries = read, limit }},
	} {
		limit.set(3)
		for _, request := range []explore.EntriesRequest{
			{Sort: explore.EntrySortSize, Limit: 10},
			{Sort: explore.EntrySortModified, Limit: 10, Descending: true},
			{Sort: explore.EntrySortName, Limit: 10, Descending: true},
		} {
			_, err := harness.inventories.ListEntries(t.Context(), id, "", request)
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeSortReadLimit || refusal.HTTPStatus() != 422 ||
				refusal.Details()["field"] != "sort" || refusal.Details()[map[string]string{"files": "limit_files", "entries": "limit_entries"}[limit.reason]] != int64(3) || refusal.Details()["reason"] != limit.reason {
				t.Errorf("%s: sort %s (descending %t) of the root = %v, want SORT_READ_LIMIT", limit.reason, request.Sort, request.Descending, err)
			}
		}

		page, err := harness.inventories.ListEntries(t.Context(), id, "p002/", explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 10})
		if err != nil || len(page.Items) != 3 || string(page.Items[0].Name) != "o2" {
			t.Fatalf("%s: sort by size of p002/, 3 objects = %+v, %v", limit.reason, page, err)
		}
		if _, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 10}); err != nil {
			t.Fatalf("%s: the root in name order = %v", limit.reason, err)
		}
	}
}

// TestBucketNamePageReportsACountingFailure sizes a page whose prefix has
// an object at its own key, and whose count of rows fails at once, long
// before the time to size ends: the page fails with the count's error,
// and is not answered with the prefix unsized as if its time had ended.
func TestBucketNamePageReportsACountingFailure(t *testing.T) {
	source := &listingSource{sizeRows: sizeRowLimit, sizeTime: time.Minute, sizeBatch: sizeBatchRows}
	failure := errors.New("the key pages of a part cannot be read")
	rows := func(context.Context, [][]byte) ([]int64, error) { return nil, failure }
	entries := []listing.Entry{{Key: []byte("s4/"), Kind: listing.KindPrefix}}
	objects := map[string]*listing.Entry{"s4/": {Key: []byte("s4/")}}

	_, _, unsized, err := source.boundedSummaries(t.Context(), t.Context(), nil, rows, explore.BucketChildrenRequest{BoundedSums: true}, entries, objects)
	if !errors.Is(err, failure) {
		t.Errorf("sizing = unsized %v, error %v, want the count's error", unsized, err)
	}
}

// TestReadOnlyKeepsNoPageItsTimeCutShort asks a read-only server twice for
// a page whose time to size its prefixes ends before one is summed: the
// page is answered with that prefix not sized, and not kept, so the second
// request reads it again and, the inventory now quick, sizes it.
func TestReadOnlyKeepsNoPageItsTimeCutShort(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	if err := harness.record.importInUse(t.Context(), id.String(), keyListing(t, map[string]int64{"d/s1/1": 1, "d/s2/1": 1, "d/s2/2": 1})); err != nil {
		t.Fatal(err)
	}
	harness.source.sizeTime = 100 * time.Millisecond
	var stall atomic.Bool
	stall.Store(true)
	countReads(harness, func(string) bool { return stall.Load() })

	// The read-only record a read-only server keeps answers over.
	store, found, err := storesqlite.OpenReadOnly(t.Context(), harness.database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := NewAPIHandler(server.Backend{ReadOnly: true, Service: harness.record.backend.Service, Explore: harness.inventories, Store: store})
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

// A first page in name order gives the level's total where the level has
// at most 10,000 entries, counting the names past the page, and none for
// a larger level, whose names it does not read on.
func TestBucketNamePageTotalOfALevelOfAFewEntries(t *testing.T) {
	for _, entries := range []int{10_000, 10_001} {
		sizes := make(map[string]int64, entries)
		for index := range entries {
			sizes[fmt.Sprintf("k%05d", index)] = 1
		}
		harness := newBrowseHarness(t)
		id := harness.bucket(t, "fixture-bucket")
		harness.importSwath(t, id, keyListing(t, sizes))

		page, err := harness.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 100})
		if err != nil || len(page.Items) != 100 || page.NextCursor == nil {
			t.Fatalf("%d entries: first page = %d items, %v", entries, len(page.Items), err)
		}
		if known := entries <= 10_000; (page.Total != nil) != known || known && *page.Total != int64(entries) {
			t.Errorf("%d entries: total %v, want the level's where it has at most 10,000", entries, page.Total)
		}
	}
}
