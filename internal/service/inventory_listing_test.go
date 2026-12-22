// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// browseHarness holds one database and its contents producer, which serves
// a Bucket from its attached inventory and otherwise lists it live.
type browseHarness struct {
	database    string
	record      *v1Record
	inventories *explore.Service
	source      listingReads
}

func newBrowseHarness(t *testing.T) browseHarness {
	t.Helper()
	ctx := context.Background()
	home := Home(t.TempDir())
	database := home.DatabasePath()
	record := openV1RecordAt(t, home)

	store, found, err := storesqlite.OpenRead(ctx, database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	source := newListingReads(store, "")
	t.Cleanup(func() { _ = source.Close() })
	readers := explore.Readers{
		Children: localfs.NewSource("1"),
		Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		Buckets:  source,
		Usages:   source,
	}
	return browseHarness{
		database:    database,
		record:      record,
		inventories: teststorage.NewExplore(store, readers, nil),
		source:      source,
	}
}

// bucket adds the S3 Bucket name with live listing on (swathTestBucket).
func (harness browseHarness) bucket(t *testing.T, name string) extid.StorageID {
	t.Helper()
	return storageIDOf(t, harness.record.swathTestBucket(t, name))
}

// offlineBucket is bucket with live listing then turned off, so that
// registering a path the inventory lacks reads nothing live.
func (harness browseHarness) offlineBucket(t *testing.T, name string) extid.StorageID {
	t.Helper()
	id := harness.bucket(t, name)
	harness.setLiveListing(t, id, false)
	return id
}

// setLiveListing turns a storage's live listing on or off.
func (harness browseHarness) setLiveListing(t *testing.T, id extid.StorageID, on bool) {
	t.Helper()
	if _, err := harness.record.updateStorage(context.Background(), id.String(), apiv1.StoragePatch{LiveListing: wire.Of(on)}); err != nil {
		t.Fatal(err)
	}
}

// importSwath attaches directory, a swath listing of the whole Bucket, as
// the Bucket's inventory in use.
func (harness browseHarness) importSwath(t *testing.T, id extid.StorageID, directory string) {
	t.Helper()
	if _, err := attachBucketHandle(context.Background(), harness.database, id, directory); err != nil {
		t.Fatal(err)
	}
}

// contentsPage is one page of the rows directly beneath scope, as the
// Bucket reader under listEntries serves it.
func contentsPage(harness browseHarness, id extid.StorageID, scope string, limit int, cursor *string) (explore.BucketChildrenResult, error) {
	return harness.listChildren(id, explore.BucketChildrenRequest{Scope: scope, Limit: limit, Cursor: cursor})
}

// listChildren asks the Bucket reader under listEntries for one page.
func (harness browseHarness) listChildren(id extid.StorageID, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	ctx := context.Background()
	bucket, err := harness.record.backend.Store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		return explore.BucketChildrenResult{}, err
	}
	request.ID = id
	return harness.source.ListBucketChildren(ctx, bucket, request)
}

// browsedPage is one contents page reduced to its rows (childRow), with its
// evidence and the producer its next cursor names.
type browsedPage struct {
	items      []string
	more       bool
	producer   string
	source     storage.EntrySource
	observedAt time.Time
}

// childRow is what a contents row says about the objects beneath its scope:
// its path, type, whether it is navigable, and its exact object facts.
func childRow(item explore.BucketChild) string {
	row := fmt.Sprintf("%s %v %v", item.Path, item.Type, item.Navigable)
	if item.ExactBytes != nil {
		row += fmt.Sprintf(" %d", *item.ExactBytes)
		if item.ExactModifiedAt != nil {
			row += " " + item.ExactModifiedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return row
}

func deref[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// expectedChildren lists the rows directly beneath scope from a dataset's
// objects, independently of the reader's delimited listing: every object
// one level down, and every deeper prefix once, an object row when an object
// has exactly its key, all in key order.
func expectedChildren(t *testing.T, directory, scope string) []string {
	t.Helper()
	type row struct {
		object   bool
		bytes    int64
		modified *time.Time
	}
	rows := map[string]*row{}
	var order []string
	for _, object := range fixtureObjects(t, directory) {
		key := string(object.Key)
		if !strings.HasPrefix(key, scope) || key == scope {
			continue
		}
		path, marker := key, true
		if slash := strings.IndexByte(key[len(scope):], '/'); slash >= 0 {
			path = key[:len(scope)+slash+1]
			marker = key == path
		}
		current, seen := rows[path]
		if !seen {
			current = &row{}
			rows[path] = current
			order = append(order, path)
		}
		if marker {
			current.object, current.bytes, current.modified = true, object.Size, object.Modified
		}
	}

	slices.Sort(order)
	expected := make([]string, 0, len(order))
	for _, path := range order {
		current := rows[path]
		child := explore.BucketChild{Path: path, Type: explore.EntryKindPrefix, Navigable: true}
		if current.object {
			child.Type = explore.EntryKindObject
			child.Navigable = strings.HasSuffix(path, "/")
			child.ExactBytes = &current.bytes
			child.ExactModifiedAt = current.modified
		}
		expected = append(expected, childRow(child))
	}
	return expected
}

func browseAll(t *testing.T, harness browseHarness, id extid.StorageID, scope string, limit int) []browsedPage {
	t.Helper()
	var pages []browsedPage
	var cursor *string
	for {
		response, err := contentsPage(harness, id, scope, limit, cursor)
		if err != nil {
			t.Fatalf("children(%q, %d) page %d: %v", scope, limit, len(pages), err)
		}
		items := make([]string, len(response.Items))
		for index, item := range response.Items {
			items[index] = childRow(item)
		}
		if response.Truncated || response.Source == "" {
			t.Fatalf("children(%q, %d) = %+v, want a full page naming its source", scope, limit, response)
		}
		page := browsedPage{items: items, more: response.NextCursor != nil, source: response.Source, observedAt: response.ObservedAt}
		if response.NextCursor != nil {
			decoded, err := decodeBucketChildrenCursor(response.NextCursor)
			if err != nil {
				t.Fatal(err)
			}
			page.producer = decoded.Producer
		}
		pages = append(pages, page)
		if response.NextCursor == nil {
			return pages
		}
		cursor = response.NextCursor
	}
}

// swathFixtureKeys returns every object key in a dataset.
func swathFixtureKeys(t *testing.T, directory string) []string {
	t.Helper()
	var keys []string
	for _, object := range fixtureObjects(t, directory) {
		keys = append(keys, string(object.Key))
	}
	return keys
}

// browseScopes returns the root and every common prefix at any depth,
// including prefixes that are also the exact keys of objects.
func browseScopes(keys []string) []string {
	scopes := []string{""}
	for _, key := range keys {
		for index := range len(key) {
			if key[index] == '/' {
				scopes = append(scopes, key[:index+1])
			}
		}
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
}

func TestInventoryChildrenMatchTheirObjectsPageByPage(t *testing.T) {
	harness := newBrowseHarness(t)
	random := rand.New(rand.NewPCG(20261109, 3))
	directory := swathFixture(t, s3Fixture)
	publishedAt := fixturePublishedAt(t, directory)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, directory)
	scopes := browseScopes(swathFixtureKeys(t, directory))
	if !slices.Contains(scopes, "a/") || !slices.Contains(scopes, "bulk/") {
		t.Fatalf("scopes miss a prefix that is also an object or spans parts: %q", scopes)
	}

	check := func(scope string, limit int) {
		want := expectedChildren(t, directory, scope)
		var got []string
		pages := browseAll(t, harness, id, scope, limit)
		for index, page := range pages {
			if page.more && len(page.items) != limit {
				t.Fatalf("children(%q, %d) page %d holds %d rows before the last page", scope, limit, index, len(page.items))
			}
			if page.more && page.producer != "inventory" {
				t.Fatalf("children(%q, %d) producer = %q", scope, limit, page.producer)
			}
			if page.source != storage.EntrySourceInventory || !page.observedAt.Equal(publishedAt) {
				t.Fatalf("children(%q, %d) evidence = %q at %s", scope, limit, page.source, page.observedAt)
			}
			got = append(got, page.items...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("children(%q, %d):\ninventory %q\nobjects   %q", scope, limit, got, want)
		}
	}
	// Pages of 1 continue after every object and prefix; bulk/ crosses the
	// key page and part boundaries.
	for _, scope := range scopes {
		check(scope, 1)
	}
	check("bulk/", 100)
	check("bulk/", 200)
	for range 40 {
		check(scopes[random.IntN(len(scopes))], 2+random.IntN(7))
	}
}

func TestInventoryChildrenPagesAndTokens(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathFixture(t, s3Fixture)
	expected := loadFixtureExpectation(t, s3Fixture)
	id := harness.bucket(t, "fixture-bucket")
	if _, err := attachBucketHandle(context.Background(), harness.database, id, directory); err != nil {
		t.Fatal(err)
	}

	type row struct {
		path  string
		kind  explore.EntryKind
		count int64
		bytes int64
	}
	stats := func(prefix string) (int64, int64) { return expected.prefixTotals(t, prefix) }
	var want []row
	for _, path := range []string{"a", "a/", "ab/", "bulk/", "deep/", "nulls/", "z"} {
		item := row{path: path, kind: explore.EntryKindObject}
		if strings.HasSuffix(path, "/") {
			item.count, item.bytes = stats(path)
			if path != "a/" {
				item.kind = explore.EntryKindPrefix
			}
		}
		want = append(want, item)
	}

	// Pages of one row: every token resumes after the previous row, an
	// object by key and offset, a prefix by the prefix itself.
	var cursor *string
	for index, expected := range want {
		page, err := contentsPage(harness, id, "", 1, cursor)
		if err != nil {
			t.Fatalf("page %d: %v", index, err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("page %d = %+v", index, page.Items)
		}
		item := page.Items[0]
		if item.Path != expected.path || item.Type != expected.kind {
			t.Fatalf("page %d = %+v, want %+v", index, item, expected)
		}
		if expected.count == 0 && item.ListingStats != nil {
			t.Fatalf("object row %q has listing_stats %+v", item.Path, item.ListingStats)
		}
		if expected.count != 0 && (item.ListingStats == nil || item.ListingStats.Count != expected.count || item.ListingStats.Bytes == nil || *item.ListingStats.Bytes != expected.bytes) {
			t.Fatalf("row %q listing_stats = %+v, want %d objects of %d bytes", item.Path, item.ListingStats, expected.count, expected.bytes)
		}
		if (page.Total != nil) != (index == 0 && len(want) == 1) {
			t.Fatalf("page %d total = %v", index, page.Total)
		}
		if index == len(want)-1 {
			if page.NextCursor != nil {
				t.Fatalf("last page continues: %q", *page.NextCursor)
			}
			break
		}

		decoded, err := decodeBucketChildrenCursor(page.NextCursor)
		if err != nil || decoded.Producer != "inventory" || decoded.ProviderCursor == "" {
			t.Fatalf("page %d cursor = (%+v, %v), want the inventory's page token", index, decoded, err)
		}
		encoded, err := harness.source.encodeCursor(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := decodeBucketChildrenCursor(&encoded); err != nil || !reflect.DeepEqual(again, decoded) || !harness.source.verifyCursor(again) {
			t.Fatalf("token round trip = (%+v, %v), want %+v", again, err, decoded)
		}
		cursor = page.NextCursor
	}

	// A page that holds the whole scope has an exact total; the first page of
	// a scope starts after the object whose key is the scope.
	page, err := contentsPage(harness, id, "a/", 10, nil)
	if err != nil || page.NextCursor != nil || page.Total == nil || *page.Total != 3 {
		t.Fatalf("a/ page = (%+v, %v)", page, err)
	}
	var paths []string
	for _, item := range page.Items {
		paths = append(paths, item.Path)
	}
	if !reflect.DeepEqual(paths, []string{"a/b", "a/b0", "a/c/"}) {
		t.Fatalf("a/ children = %q", paths)
	}

	// A cursor the server issued, changed only to the format before the
	// reader cursor and signed again with the current key, is refused by the
	// decoder, before the handle is read.
	issued, err := contentsPage(harness, id, "", 1, nil)
	if err != nil || issued.NextCursor == nil {
		t.Fatalf("first page = (%+v, %v)", issued, err)
	}
	if _, err := contentsPage(harness, id, "", 1, issued.NextCursor); err != nil {
		t.Fatalf("issued cursor = %v", err)
	}
	legacy, err := decodeBucketChildrenCursor(issued.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Version = 1
	encoded, err := harness.source.encodeCursor(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeBucketChildrenCursor(&encoded); err == nil {
		t.Fatal("decoder accepted a version 1 cursor")
	}
	spy := &countingHandleReader{InventoryRepository: harness.source.inventories.handles}
	harness.source.inventories.handles = spy
	_, err = contentsPage(harness, id, "", 1, &encoded)
	assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
	if spy.reads != 0 {
		t.Fatalf("a version 1 cursor read the handle %d times", spy.reads)
	}
	harness.source.inventories.handles = spy.InventoryRepository

	// A malformed cursor is refused before any read, and a signed one whose
	// page token the inventory did not issue for this level when it reads it.
	for _, malformed := range []bucketChildrenCursor{
		{},
		{ProviderCursor: "inv1.not-this-level.x"},
	} {
		malformed.Version, malformed.Producer, malformed.Bucket, malformed.Inventory = bucketChildrenCursorVersion, "inventory", id.String(), legacy.Inventory
		encoded, err := harness.source.encodeCursor(malformed)
		if err != nil {
			t.Fatal(err)
		}
		_, err = contentsPage(harness, id, "", 1, &encoded)
		assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
	}
}

// countingHandleReader counts the inventory handle reads it passes through.
type countingHandleReader struct {
	storage.InventoryRepository
	reads int
}

func (reader *countingHandleReader) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	reader.reads++
	return reader.InventoryRepository.GetInventoryHandle(ctx, id)
}

func TestInventoryChildrenServeOnlyBucketsWithHandle(t *testing.T) {
	harness := newBrowseHarness(t)
	var cursors []*string
	providerCalls := 0
	harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		providerCalls++
		return recordingLister(&cursors), nil
	})
	directory := swathFixture(t, s3Fixture)
	retained := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, retained, directory)
	plain := harness.bucket(t, "plain-bucket")

	for _, test := range []struct {
		id   extid.StorageID
		want string
	}{{retained, "inventory"}, {plain, "live"}} {
		page, err := contentsPage(harness, test.id, "", 1, nil)
		if err != nil || page.NextCursor == nil {
			t.Fatalf("first page = (%+v, %v)", page, err)
		}
		cursor, err := decodeBucketChildrenCursor(page.NextCursor)
		if err != nil || cursor.Producer != test.want {
			t.Fatalf("producer = (%q, %v), want %q", cursor.Producer, err, test.want)
		}
	}

	// A one-page listing of the retained Bucket comes from its inventory
	// alone.
	providerCalls = 0
	page, err := contentsPage(harness, retained, "a/", 200, nil)
	if err != nil || page.NextCursor != nil || page.Total == nil || *page.Total != int64(len(page.Items)) || len(page.Items) != 3 || providerCalls != 0 {
		t.Fatalf("exhausted page = (%+v, %v), provider calls %d", page, err, providerCalls)
	}
}

func TestInventoryChildrenRefuseAChangedInventoryWithoutFallback(t *testing.T) {
	harness := newBrowseHarness(t)
	providerCalls := 0
	harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		providerCalls++
		return liveObjectLister(), nil
	})
	copied := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, copied)

	reencodeManifest(t, copied)
	_, err := contentsPage(harness, id, "", 10, nil)
	assertUnusableInventory(t, err)

	if err := os.Remove(filepath.Join(copied, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	_, err = contentsPage(harness, id, "", 10, nil)
	assertUnusableInventory(t, err)
	if providerCalls != 0 {
		t.Fatalf("a refused inventory fell back to the provider %d times", providerCalls)
	}
}

// assertUnusableInventory requires the v1 refusal of a recorded inventory
// whose listing cannot be read.
func assertUnusableInventory(t *testing.T, err error) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInventoryNotUsable || portable.Details()["reason"] != storage.UseRefusedUnreadable {
		t.Fatalf("error = %v, want INVENTORY_NOT_USABLE with reason unreadable", err)
	}
}

// assertRefusedHandle requires the refusal of an attached inventory, with the
// recovery.
func assertRefusedHandle(t *testing.T, err error) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || !strings.HasSuffix(portable.Error(), "; re-attach a Swath dataset") {
		t.Fatalf("error = %v, want an INVALID_REQUEST refusal with the recovery", err)
	}
}

func TestInventoryChildrenCursorStaysWithItsProducer(t *testing.T) {
	harness := newBrowseHarness(t)
	var cursors []*string
	harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return recordingLister(&cursors), nil
	})
	directory := swathFixture(t, s3Fixture)
	id := harness.bucket(t, "fixture-bucket")
	live, err := contentsPage(harness, id, "", 1, nil)
	if err != nil || live.NextCursor == nil {
		t.Fatalf("live page = (%+v, %v)", live, err)
	}

	harness.importSwath(t, id, directory)
	first, err := contentsPage(harness, id, "", 1, nil)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("inventory page = (%+v, %v)", first, err)
	}
	if _, err := contentsPage(harness, id, "", 1, first.NextCursor); err != nil {
		t.Fatalf("inventory cursor before re-import = %v", err)
	}
	if _, err := contentsPage(harness, id, "", 1, live.NextCursor); err != nil || len(cursors) != 2 || cursors[1] == nil {
		t.Fatalf("live cursor beside a handle = (%v, %#v)", err, cursors)
	}

	// Re-encoding the manifest keeps its content but changes its hash.
	reencoded := copySwathTestDataset(t, directory)
	reencodeManifest(t, reencoded)
	harness.importSwath(t, id, reencoded)
	_, err = contentsPage(harness, id, "", 1, first.NextCursor)
	assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
}

func TestInventoryChildrenDurationBudgetReturnsNoRows(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathFixture(t, s3Fixture)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, directory)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	seedBlockingInventory(t, harness.source.inventories, id)

	result, err := harness.source.ListBucketChildren(context.Background(), bucket, explore.BucketChildrenRequest{ID: id, Scope: "bulk/", Limit: 200, MaxDuration: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || len(result.Items) != 0 || result.NextCursor != nil || result.Total != nil || !result.ObservedAt.Equal(fixturePublishedAt(t, directory)) {
		t.Fatalf("truncated page = %+v", result)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := harness.source.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Scope: "bulk/", Limit: 200}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled page = %v", err)
	}
}

// TestInventoryChildrenDeadlineInSummarizeKeepsRows: a time limit that ends
// while the page's prefixes are summarized answers the page's rows, with no
// sizes.
func TestInventoryChildrenDeadlineInSummarizeKeepsRows(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	request := explore.BucketChildrenRequest{ID: id, Limit: 200}

	want, err := harness.source.ListBucketChildren(context.Background(), bucket, request)
	if err != nil {
		t.Fatal(err)
	}
	sized := 0
	for index := range want.Items {
		if want.Items[index].ListingStats != nil {
			sized++
		}
		want.Items[index].ListingStats = nil
	}
	if sized == 0 {
		t.Fatal("no prefix has sizes without a time limit")
	}

	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return stalledSubtrees{inventory}, err
	}
	request.MaxDuration = 200 * time.Millisecond
	got, err := harness.source.ListBucketChildren(context.Background(), bucket, request)
	if err != nil || got.Truncated || !reflect.DeepEqual(got.Items, want.Items) || got.Total == nil || *got.Total != *want.Total {
		t.Fatalf("page = (%+v, %v), want the rows of %+v without sizes", got, err, want)
	}
}

// stalledSubtrees is an inventory whose summaries of subtrees wait for their
// context to end.
type stalledSubtrees struct {
	swathsource.Inventory
}

func (inventory stalledSubtrees) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	if slices.ContainsFunc(targets, func(target listing.Target) bool { return target.Subtree }) {
		<-ctx.Done()
		return nil, listing.Evidence{}, ctx.Err()
	}
	return inventory.Inventory.Summarize(ctx, targets, options)
}

// seedBlockingInventory opens the Bucket's attached inventory through a source
// whose part opens wait for cancellation, and installs it as the browser's
// open inventory for the current handle.
func seedBlockingInventory(t *testing.T, browser *inventoryBrowser, id extid.StorageID) {
	t.Helper()
	seedInventory(t, browser, id, func(files dirSource) seekparquet.Source { return blockingPartSource{files} })
}

// seedInventory opens the Bucket's attached inventory through the source
// wrap makes of its directory, and installs it as the browser's open
// inventory for the current handle.
func seedInventory(t *testing.T, browser *inventoryBrowser, id extid.StorageID, wrap func(dirSource) seekparquet.Source) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	handle, found, err := browser.handle(ctx, id)
	if err != nil || !found {
		t.Fatalf("handle = (%t, %v)", found, err)
	}

	root, err := os.OpenRoot(handle.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	dataset, err := reader.Open(ctx, wrap(dirSource{root}), seekparquet.OpenOptions{})
	if err != nil {
		t.Fatalf("open seeded dataset (the seed must not read a Parquet part): %v", err)
	}

	browser.mu.Lock()
	defer browser.mu.Unlock()
	listing := &swathListing{dataset: dataset, published: handle.PublishedAt, manifest: handle.ManifestSHA256}
	browser.open[id.String()] = &inventoryEntry{openInventory: openInventory{location: handle.Location, manifestSHA256: handle.ManifestSHA256, listing: listing}}
}

// blockingPartSource passes the manifest through but holds every part open
// until the request's context ends.
type blockingPartSource struct {
	dirSource
}

func (source blockingPartSource) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if !strings.HasSuffix(name, ".parquet") {
		return source.dirSource.Open(ctx, name)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// unsupportedPartSource passes the manifest through and fails every part
// open with the reader's error for a feature it does not read.
type unsupportedPartSource struct {
	dirSource
}

func (source unsupportedPartSource) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if !strings.HasSuffix(name, ".parquet") {
		return source.dirSource.Open(ctx, name)
	}
	return nil, fmt.Errorf("open %s: %w", name, &seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part " + name})
}

// TestInventoryChildrenNameAnUnsupportedFeature reads an attached inventory
// whose part uses a feature the reader does not read: the page is
// UNAVAILABLE naming the feature, not refused, and the inventory stays open.
func TestInventoryChildrenNameAnUnsupportedFeature(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	seedInventory(t, harness.source.inventories, id, func(files dirSource) seekparquet.Source { return unsupportedPartSource{files} })

	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	_, err := harness.source.ListBucketChildren(context.Background(), bucket, explore.BucketChildrenRequest{ID: id, Scope: "bulk/", Limit: 10})
	assertBucketChildrenCode(t, err, apierr.CodeUnavailable)
	if !strings.Contains(err.Error(), "does not support") || !strings.Contains(err.Error(), "codec LZO") {
		t.Fatalf("unsupported page = %v, want the feature named", err)
	}
	if count := harness.source.inventories.openCount(); count != 1 {
		t.Fatalf("open inventories = %d, want the inventory kept", count)
	}
}

func TestInventoryChildrenHandleReadFailureIsUnavailable(t *testing.T) {
	source := newListingSource(failingHandleReader{})
	_, err := source.ListBucketChildren(context.Background(), testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 10})
	assertBucketChildrenCode(t, err, apierr.CodeUnavailable)
}

type failingHandleReader struct{}

func (failingHandleReader) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, false, errors.New("invalid stored timestamp")
}

func (failingHandleReader) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{}, errors.New("invalid stored timestamp")
}

func TestInventoryChildrenAfterCloseOpenNothing(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	if err := harness.source.Close(); err != nil {
		t.Fatal(err)
	}

	_, err := contentsPage(harness, id, "", 10, nil)
	assertBucketChildrenCode(t, err, apierr.CodeUnavailable)
	if count := harness.source.inventories.openCount(); count != 0 {
		t.Fatalf("open inventories after close = %d", count)
	}
}

// openCount reports how many inventories are current.
func (browser *inventoryBrowser) openCount() int {
	browser.mu.Lock()
	defer browser.mu.Unlock()

	return len(browser.open)
}

func TestInventoryChildrenCarryPrefixTotalsOnlyFromTheInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))

	fromInventory, err := contentsPage(harness, id, "", 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	totals := map[string]*storage.ListingStats{}
	for _, item := range fromInventory.Items {
		totals[item.Path] = item.ListingStats
	}
	if totals["a"] != nil || totals["z"] != nil {
		t.Fatalf("plain object listing_stats = %+v, %+v", totals["a"], totals["z"])
	}
}

func TestInventoryChildrenReplacesOpenInventoryWhenHandleChanges(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathFixture(t, s3Fixture)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, directory)
	if _, err := contentsPage(harness, id, "", 10, nil); err != nil {
		t.Fatal(err)
	}

	copied := copySwathTestDataset(t, directory)
	if _, err := attachBucketHandle(context.Background(), harness.database, id, copied); err != nil {
		t.Fatal(err)
	}
	if _, err := contentsPage(harness, id, "", 10, nil); err != nil {
		t.Fatal(err)
	}
	harness.source.inventories.mu.Lock()
	opened, count := harness.source.inventories.open[id.String()], len(harness.source.inventories.open)
	harness.source.inventories.mu.Unlock()
	if count != 1 || opened.location != copied {
		t.Fatalf("open inventories after reattachment = %d, location %q", count, opened.location)
	}
}

func TestInventoryChildrenSortedHoldTheSameRows(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathFixture(t, s3Fixture)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, directory)

	for _, scope := range []string{"", "a/"} {
		source := storage.EntrySourceInventory
		sorted, err := harness.inventories.ListEntries(context.Background(), id, scope, explore.EntriesRequest{Source: &source, Sort: explore.EntrySortModified, Descending: true, Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(sorted.Items))
		for index, item := range sorted.Items {
			got[index] = entryRow(item)
		}
		slices.Sort(got)
		want := expectedChildren(t, directory, scope)
		slices.Sort(want)
		if len(got) == 0 || !slices.Equal(got, want) || !strings.Contains(strings.Join(got, "\n"), " object ") {
			t.Fatalf("sorted %q:\ninventory %q\nobjects   %q", scope, got, want)
		}
	}

	// The grouped prefix bulk/ sorts by its listed total, first, instead of
	// last as a row without a size.
	sized, err := harness.inventories.ListEntries(context.Background(), id, "", explore.EntriesRequest{Sort: explore.EntrySortFileSize, Descending: true, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(sized.Items) == 0 || string(sized.Items[0].Key) != "bulk/" || sized.Items[0].Subtree == nil || sized.Items[0].Subtree.SizeBytes == nil {
		t.Fatalf("size order of a summed prefix = %+v", sized.Items)
	}
}

// entryRow is childRow of a listEntries entry of a Bucket: an object, a
// prefix, or both, with the object's exact facts.
func entryRow(entry explore.Entry) string {
	child := explore.BucketChild{Path: string(entry.Key), Type: entry.Kind, Navigable: entry.Kind != explore.EntryKindObject}
	if entry.Kind == explore.EntryKindObjectAndPrefix {
		child.Type = explore.EntryKindObject
	}
	if entry.Exact != nil {
		child.ExactBytes = entry.Exact.SizeBytes
		child.ExactModifiedAt = entry.Exact.ModifiedAt
	}
	return childRow(child)
}

func TestInventoryChildrenLogOneRecordPerPageWithoutListingContent(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathFixture(t, s3Fixture)
	copied := copySwathTestDataset(t, directory)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, copied)
	var output bytes.Buffer
	harness.source.inventories.logger = slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))

	if _, err := contentsPage(harness, id, "a/c/", 10, nil); err != nil {
		t.Fatal(err)
	}
	// Zeroing the open parts in place makes the next page's key reads fail.
	parts, err := filepath.Glob(filepath.Join(copied, "data", "*.parquet"))
	if err != nil || len(parts) == 0 {
		t.Fatalf("fixture parts = %v, %v", parts, err)
	}
	for _, part := range parts {
		info, err := os.Stat(part)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, make([]byte, info.Size()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err = contentsPage(harness, id, "bulk/", 10, nil)
	assertUnusableInventory(t, err)

	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		records = append(records, record)
	}
	if len(records) != 2 {
		t.Fatalf("log records = %v, want one per page", records)
	}
	for index, want := range []struct{ level, outcome string }{{"DEBUG", "ok"}, {"WARN", "invalid_inventory"}} {
		record := records[index]
		if record["msg"] != "Swath listing" || record["level"] != want.level || record["outcome"] != want.outcome || record["inventory_instance"] != float64(1) {
			t.Fatalf("record %d = %v, want %s %s from inventory instance 1", index, record, want.level, want.outcome)
		}
		if _, ok := record["duration_ms"]; !ok {
			t.Fatalf("record %d = %v, want its duration", index, record)
		}
	}

	// One-character keys would match field names, so only longer listing
	// content is checked.
	secrets := []string{copied, "fixture-bucket", "a/c/", "bulk/", "parquet"}
	for _, key := range swathFixtureKeys(t, directory) {
		if len(key) >= 3 {
			secrets = append(secrets, key)
		}
	}
	for _, secret := range secrets {
		if strings.Contains(output.String(), secret) {
			t.Fatalf("log %s holds listing content %q", output.String(), secret)
		}
	}
}

// TestExplicitLiveContentsBesideAnInventory covers a listing asked for
// live from the Bucket reader: it reads the provider although an inventory
// is attached and the Bucket's live listing is off, stays with its
// producer page to page, and never continues an inventory's cursor.
func TestExplicitLiveContentsBesideAnInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	var cursors []*string
	harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return recordingLister(&cursors), nil
	})
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))

	attached, err := harness.listChildren(id, explore.BucketChildrenRequest{Limit: 1})
	if err != nil || attached.Source != storage.EntrySourceInventory || attached.NextCursor == nil {
		t.Fatalf("contents beside an inventory = (%+v, %v)", attached, err)
	}

	// The listing is asked for explicitly, so the setting does not stop it,
	// on the first page or on the next.
	harness.setLiveListing(t, id, false)
	live, err := harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1})
	if err != nil || live.Source != storage.EntrySourceLive || live.NextCursor == nil || len(cursors) != 1 {
		t.Fatalf("explicit live contents = (%+v, %v), provider reads %d", live, err, len(cursors))
	}
	if _, err := harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1, Cursor: live.NextCursor}); err != nil || len(cursors) != 2 {
		t.Fatalf("second live page = (%v), provider reads %d", err, len(cursors))
	}
	if cursors[1] == nil {
		t.Fatal("the second live page did not continue the provider's cursor")
	}

	// An inventory's cursor is not continued live.
	_, err = harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1, Cursor: attached.NextCursor})
	assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)

	// Without the explicit request, a Bucket whose live listing is off and
	// which has no inventory is still refused.
	bare := harness.bucket(t, "other-bucket")
	harness.setLiveListing(t, bare, false)
	_, err = harness.listChildren(bare, explore.BucketChildrenRequest{Limit: 10})
	assertBucketChildrenCode(t, err, apierr.CodeInventoryRequired)
	if listed, err := harness.listChildren(bare, explore.BucketChildrenRequest{Live: true, Limit: 10}); err != nil || listed.Source != storage.EntrySourceLive {
		t.Fatalf("explicit live contents with live listing off = (%+v, %v)", listed, err)
	}
}

// TestAReadOfAnInventoryWhoseListingIsGoneIsRefused moves the listing of
// the inventory in use away from its recorded location: listing a level
// from it and the storage's usage report are refused with INVENTORY_NOT_USABLE,
// the reason unreadable and both IDs, as a refresh from it is, both by the
// server that read it before and holds it open and by one that opens the
// record afterwards and holds nothing of it open.
func TestAReadOfAnInventoryWhoseListingIsGoneIsRefused(t *testing.T) {
	ctx := t.Context()
	home := Home(t.TempDir())
	record := openV1RecordAt(t, home)
	created, err := record.addStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"})})
	if err != nil {
		t.Fatal(err)
	}
	id := storageIDOf(t, created.Storage)
	location := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	imported, err := record.importInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: location})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import = (%+v, %v), want an inventory in use", imported.Inventory, err)
	}
	if _, err := record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100}); err != nil {
		t.Fatalf("listEntries before the move = %v", err)
	}
	if err := os.Rename(location, location+".moved"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}

	want := map[string]any{"storage_id": id.String(), "inventory_id": string(imported.Inventory.ID), "reason": "unreadable"}
	assertListingGone(t, record, id, "warm", want)
	assertListingGone(t, openV1RecordAt(t, home), id, "reopened", want)
}

// assertListingGone checks that listing a level of id from its inventory in
// use and the storage's usage report are refused with INVENTORY_NOT_USABLE and
// details want.
func assertListingGone(t *testing.T, record *v1Record, id extid.StorageID, server string, want map[string]any) {
	t.Helper()

	ctx := t.Context()
	_, listed := record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	_, counted := record.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	for name, err := range map[string]error{"listEntries": listed, "usage": counted} {
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
			t.Errorf("%s server: %s = %v, want INVENTORY_NOT_USABLE with details %v", server, name, err, want)
		}
	}
}

// TestALoneSlashObjectIsAnObject reads a Bucket whose keys "a/" and "b/d/"
// have no key under them: each is an object, as a refresh of it says, in
// a contents page, in the usage report's children and direct, and in its
// largest view. "b/" has keys under it and stays object_and_prefix.
func TestALoneSlashObjectIsAnObject(t *testing.T) {
	client := pricedUsageClient(t, newListerRecord(t), []pricedUsageObject{
		{"a/", 5, "STANDARD"},
		{"b/", 7, "STANDARD"},
		{"b/c", 3, "STANDARD"},
		{"b/d/", 4, "STANDARD"},
		{"top", 2, "STANDARD"},
	})

	entries := func(level string) []string {
		t.Helper()
		response, err := client.ListEntriesWithResponse(t.Context(), "priced", &apiv1.ListEntriesParams{Path: &level})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("list %q: %v %s", level, err, response.Body)
		}
		var rows []string
		for _, item := range response.JSON200.Items {
			row := fmt.Sprintf("%s %s", *item.Path, item.Kind)
			if item.Subtree != nil {
				row += fmt.Sprintf(" subtree %d", item.Subtree.FileCount)
			}
			rows = append(rows, row)
		}
		return rows
	}
	if got, want := entries(""), []string{"a/ object", "b/ object_and_prefix subtree 3", "top object"}; !slices.Equal(got, want) {
		t.Fatalf("root entries = %q, want %q", got, want)
	}
	if got, want := entries("b/"), []string{"b/c object", "b/d/ object"}; !slices.Equal(got, want) {
		t.Fatalf("b/ entries = %q, want %q", got, want)
	}

	depth, view := 2, apiv1.UsageViewLargest
	body := fetchUsage(t, client, apiv1.GetUsageParams{Depth: &depth, View: &view})
	if body.Direct.FileCount == nil || *body.Direct.FileCount != 2 || body.Direct.SizeBytes == nil || *body.Direct.SizeBytes != 7 {
		t.Fatalf("direct = %+v, want a/ and top: 2 files, 7 bytes", body.Direct)
	}
	if len(body.Children) != 1 || body.Children[0].Path == nil || *body.Children[0].Path != "b/" || body.Children[0].Kind != apiv1.EntryKindObjectAndPrefix || body.Children[0].Subtree.FileCount == nil || *body.Children[0].Subtree.FileCount != 3 || len(body.Children[0].Children) != 0 {
		t.Fatalf("children = %+v, want b/ alone, object_and_prefix with 3 files and no children", body.Children)
	}
	if body.Largest == nil {
		t.Fatal("no largest view")
	}
	var largest []string
	for _, item := range *body.Largest {
		largest = append(largest, fmt.Sprintf("%s %s %d", item.Path, item.Kind, item.EntryCount))
	}
	want := []string{" prefix 3", "b/ object_and_prefix 2", "a/ object 0", "b/d/ object 0", "b/c object 0", "top object 0"}
	if !slices.Equal(largest, want) {
		t.Fatalf("largest = %q, want %q", largest, want)
	}
}
