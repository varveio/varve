// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

func TestGroupPartStatsCountsEachFileOnce(t *testing.T) {
	dir := t.TempDir()
	file := seekparquet.PartFile{Path: "part.parquet", Rows: 2}
	if err := os.WriteFile(filepath.Join(dir, file.Path), []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}

	metadata := reader.Metadata{Manifest: seekparquet.Metadata{Parts: []seekparquet.PartEntry{
		{File: file, Rows: 1},
		{File: file, FirstRow: 1, Rows: 1},
	}}}
	parts, stable := groupPartStats(storage.InventoryHandleRecord{Location: dir}, metadata)
	if !stable || len(parts) != 1 {
		t.Fatalf("groupPartStats = %d file stats, stable %t, want one stable file stat", len(parts), stable)
	}
}

type groupedCacheFixture struct {
	source    *listingSource
	backend   server.Backend
	handler   http.Handler
	id        extid.StorageID
	selection storage.GroupInventory
	part      string
}

func newGroupedCacheFixture(t *testing.T, location string) groupedCacheFixture {
	t.Helper()
	record := newWiredRecord(t)
	status, body := record.call(t, "POST", "/api/v1/storage", `{"kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != 201 {
		t.Fatalf("create bucket = %d %v", status, body)
	}
	id, err := extid.ParseStorageID(body["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	status, body = record.call(t, "POST", "/api/v1/storage/"+id.String()+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`)
	if status != 200 {
		t.Fatalf("register root = %d %v", status, body)
	}
	backend := record.backend
	seedGroupInventory(t, backend, id, location)
	store := backend.Store
	handle, ok, err := store.GetInventoryHandle(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("read handle = %v %v", ok, err)
	}
	binding, err := store.InventoryAttachmentBinding(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	source := newListingSource(store)
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	backend.Service = storage.New(store, thisMachine("test"), storage.Readers{Buckets: source}, nil, nil)
	return groupedCacheFixture{
		source:    source,
		backend:   backend,
		handler:   NewAPIHandler(backend),
		id:        id,
		selection: storage.GroupInventory{Handle: handle, Binding: binding, Paths: []string{""}, Matches: []string{""}},
		part:      groupedPart(t, location),
	}
}

func makeGroupedListing(t *testing.T, size, rows int) string {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-kept</Name><IsTruncated>false</IsTruncated>`)
		for i := range rows {
			fmt.Fprintf(w, `<Contents><Key>bulk/object-%08d</Key><Size>%d</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>STANDARD_IA</StorageClass></Contents>`, i, size)
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()
	location := filepath.Join(t.TempDir(), "listing")
	_, err := swath.List(t.Context(), swath.ListOptions{
		Source: "s3://example-kept", EndpointURL: provider.URL, S3Region: "us-east-1",
		Anonymous: true, Output: location,
	})
	if err != nil {
		t.Fatal(err)
	}
	return location
}

func groupedPart(t *testing.T, location string) string {
	t.Helper()
	opened, err := openDataset(t.Context(), location, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	parts := opened.dataset.Metadata().Manifest.Parts
	if len(parts) != 1 {
		t.Fatalf("listing has %d parts, want one", len(parts))
	}
	return filepath.Join(location, parts[0].File.Path)
}

func (fixture groupedCacheFixture) query() *httptest.ResponseRecorder {
	request := httptest.NewRequest("POST", "/api/v1/paths/query", strings.NewReader(
		`{"filter":{},"include":["groups"],"group_by":["team"],"group_sort":"path_count","group_limit":20}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	fixture.handler.ServeHTTP(response, request)
	return response
}

func groupedSize(t *testing.T, response *httptest.ResponseRecorder) int64 {
	t.Helper()
	var result apiv1.PathQueryResult
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("group query = %d %s", response.Code, response.Body)
	}
	values := result.Groups["team"].Values
	if len(values) != 1 || values[0].SizeBytes == nil {
		t.Fatalf("missing grouped size: %s", response.Body)
	}
	return *values[0].SizeBytes
}

type countedGroupWalk struct {
	swathsource.Inventory
	before func() error
}

func (inventory countedGroupWalk) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if err := inventory.before(); err != nil {
		return listing.WalkSummary{}, err
	}
	return inventory.Inventory.Walk(ctx, request, emit)
}

func (fixture groupedCacheFixture) countWalks(before func(int32) error) *atomic.Int32 {
	count := new(atomic.Int32)
	fixture.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		if err != nil {
			return nil, err
		}
		return countedGroupWalk{inventory, func() error {
			n := count.Add(1)
			if before != nil {
				return before(n)
			}
			return nil
		}}, nil
	}
	return count
}

func (fixture groupedCacheFixture) read(t *testing.T, selection storage.GroupInventory) map[string]*storage.GroupOwn {
	t.Helper()
	own, err := fixture.source.ReadGroupOwn(t.Context(), fixture.id, selection)
	if err != nil {
		t.Fatal(err)
	}
	return own
}

func TestGroupedCacheJSON(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	info, err := os.Stat(fixture.part)
	if err != nil {
		t.Fatal(err)
	}
	walks := fixture.countWalks(func(n int32) error {
		if n == 1 {
			// A changed part identity makes the first walk return its raw result.
			mtime := info.ModTime().Add(time.Second)
			return os.Chtimes(fixture.part, mtime, mtime)
		}
		return nil
	})

	uncached := fixture.query()
	fixture.source.inventories.forget(fixture.id)
	cold := fixture.query()
	warm := fixture.query()
	if size := groupedSize(t, uncached); size != 7 {
		t.Fatalf("uncached size = %d, want 7", size)
	}
	if !bytes.Equal(uncached.Body.Bytes(), cold.Body.Bytes()) || !bytes.Equal(uncached.Body.Bytes(), warm.Body.Bytes()) {
		t.Fatalf("group JSON differs\nuncached: %s\ncold: %s\nwarm: %s", uncached.Body, cold.Body, warm.Body)
	}
	if got := walks.Load(); got != 2 {
		t.Fatalf("walks = %d, want independent baseline and cold fill only", got)
	}
}

func TestGroupedCacheInvalidation(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	walks := fixture.countWalks(nil)
	selection := fixture.selection
	if own := fixture.read(t, selection)[""]; own.SizeBytes != 7 {
		t.Fatalf("root = %+v, want 7 bytes", own)
	}
	selection.Paths = []string{"", "bulk/"}
	if own := fixture.read(t, selection)[""]; own.SizeBytes != 0 {
		t.Fatalf("root after adding owner = %+v, want zero bytes", own)
	}
	selection.Matches = selection.Paths
	if own := fixture.read(t, selection)["bulk/"]; own == nil || own.SizeBytes != 7 {
		t.Fatalf("new match = %+v, want 7 bytes", own)
	}
	selection.Matches = []string{"bulk/"}
	fixture.read(t, selection)
	if got := walks.Load(); got != 3 {
		t.Fatalf("walks = %d, want three after adding an owner, widening, then narrowing", got)
	}

	selection.Paths = []string{"bulk/", ""}
	fixture.read(t, selection)
	if got := walks.Load(); got != 4 {
		t.Fatalf("walks = %d, want four after reordering owners", got)
	}
	selection.Handle.ListingFinishedAt = new(time.Now().UTC().Add(time.Hour))
	if own := fixture.read(t, selection)["bulk/"]; !own.Observed.Equal(*selection.Handle.ListingFinishedAt) {
		t.Fatalf("observed = %v, want %v", own.Observed, selection.Handle.ListingFinishedAt)
	}
	prices, err := objprice.S3(new("us-east-1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	selection.Pricing = prices
	if got := fixture.read(t, selection)["bulk/"].Classes["STANDARD_IA"].Billable; got != 128*1024 {
		t.Fatalf("billable after pricing change = %d, want 128 KiB", got)
	}

	// Import at a new location to get a different inventory ID. Keep the
	// original opening and finish time in the next read to isolate the ID.
	next := copySwathTestDataset(t, selection.Handle.Location)
	other, _, err := fixture.backend.Inventories.Import(t.Context(), fixture.id, storage.InventoryImportRequest{Location: next})
	if err != nil {
		t.Fatal(err)
	}
	selection.Handle.InventoryID = &other.ID
	fixture.read(t, selection)
	if got := walks.Load(); got != 7 {
		t.Fatalf("walks = %d, want seven after changing finish time, billing minimums and inventory ID", got)
	}

	handles := &groupedCoverageReader{inventoryHandleReader: fixture.backend.Store, coverage: storage.InventoryCoverageTruncated}
	fixture.source.inventories.handles = handles
	if own := fixture.read(t, selection)["bulk/"]; !own.Truncated {
		t.Fatalf("own with truncated coverage = %+v", own)
	}
}

type groupedCoverageReader struct {
	inventoryHandleReader
	coverage storage.InventoryCoverage
	onRead   func()
}

func (handles *groupedCoverageReader) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	if handles.onRead != nil {
		handles.onRead()
	}
	return storage.InventoryRecord{Result: &storage.InventoryResult{Coverage: handles.coverage}}, nil
}

func TestGroupedCacheLocalReplacement(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	walks := fixture.countWalks(nil)
	for range 2 {
		if size := groupedSize(t, fixture.query()); size != 7 {
			t.Fatalf("initial size = %d, want 7", size)
		}
	}

	replacement := groupedPart(t, makeGroupedListing(t, 9, 1))
	before, err := os.Stat(fixture.part)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() || os.SameFile(before, after) {
		t.Fatalf("replacement must have the same size and a different inode: %d and %d bytes", before.Size(), after.Size())
	}
	if err := os.Chtimes(replacement, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := renameHeldFixture(replacement, fixture.part); err != nil {
		t.Fatal(err)
	}
	if size := groupedSize(t, fixture.query()); size != 9 {
		t.Fatalf("size after replacing part = %d, want 9", size)
	}
	if got := walks.Load(); got != 2 {
		t.Fatalf("walks = %d, want initial fill and a fresh walk for the replacement", got)
	}
}

func TestGroupedCacheUnavailable(t *testing.T) {
	for _, member := range []string{"part", "manifest"} {
		t.Run(member, func(t *testing.T) {
			fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
			walks := fixture.countWalks(nil)
			groupedSize(t, fixture.query())
			groupedSize(t, fixture.query())
			if walks.Load() != 1 {
				t.Fatal("warm read did not hit the cache")
			}
			path := fixture.part
			if member == "manifest" {
				path = filepath.Join(fixture.selection.Handle.Location, "manifest.json")
			}
			if err := os.Rename(path, path+".moved"); err != nil {
				t.Fatal(err)
			}
			response := fixture.query()
			if response.Code == 200 || !bytes.Contains(response.Body.Bytes(), []byte(`"INVENTORY_NOT_USABLE"`)) {
				t.Fatalf("query after moving %s = %d %s", member, response.Code, response.Body)
			}
		})
	}
}

func TestGroupedCacheChangedDuringWalk(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	info, err := os.Stat(fixture.part)
	if err != nil {
		t.Fatal(err)
	}
	walks := fixture.countWalks(func(n int32) error {
		if n == 1 {
			mtime := info.ModTime().Add(time.Second)
			return os.Chtimes(fixture.part, mtime, mtime)
		}
		return nil
	})
	groupedSize(t, fixture.query())
	// Restore the original identity so a result wrongly kept under it would hit.
	if err := os.Chtimes(fixture.part, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	groupedSize(t, fixture.query())
	groupedSize(t, fixture.query())
	if got := walks.Load(); got != 2 {
		t.Fatalf("walks = %d, want unstable result discarded and stable refill reused", got)
	}
}

func TestGroupedCacheConcurrentFill(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	secondRead := make(chan struct{})
	readers := new(atomic.Int32)
	fixture.source.inventories.handles = &groupedCoverageReader{
		inventoryHandleReader: fixture.backend.Store,
		coverage:              storage.InventoryCoverageFull,
		onRead: func() {
			if readers.Add(1) == 2 {
				close(secondRead)
			}
		},
	}
	walks := fixture.countWalks(func(n int32) error {
		if n == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})

	results := make(chan error, 2)
	read := func() {
		own, err := fixture.source.ReadGroupOwn(ctx, fixture.id, fixture.selection)
		if err == nil && (own[""] == nil || own[""].SizeBytes != 7) {
			err = fmt.Errorf("wrong figures: %v", own)
		}
		results <- err
	}
	go read()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first walk never entered the hold")
	}
	browser := fixture.source.inventories
	browser.mu.Lock()
	groups := &browser.open[fixture.id.String()].groups
	browser.mu.Unlock()
	unlocked := groups.mu.TryLock()
	if unlocked {
		groups.mu.Unlock()
	}

	go read()
	select {
	case <-secondRead:
	case <-ctx.Done():
		t.Fatal("second read did not reach the inventory during the hold")
	}
	pending := 2
	if unlocked {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
			pending--
		case <-ctx.Done():
			t.Fatal("second walk did not complete with no fill lock")
		}
	}
	close(release)
	for range pending {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if got := walks.Load(); got != 1 || unlocked {
		t.Fatalf("walks = %d, fill lock held = %v, want one shared walk", got, !unlocked)
	}
}

func TestGroupedCacheFailedFill(t *testing.T) {
	fixture := newGroupedCacheFixture(t, makeGroupedListing(t, 7, 1))
	failure := errors.New("walk failed")
	walks := fixture.countWalks(func(n int32) error {
		if n == 1 {
			return failure
		}
		return nil
	})

	if _, err := fixture.source.ReadGroupOwn(t.Context(), fixture.id, fixture.selection); !errors.Is(err, failure) {
		t.Fatalf("failed walk returned %v, want %v", err, failure)
	}
	for range 2 {
		if size := groupedSize(t, fixture.query()); size != 7 {
			t.Fatalf("size after failed fill = %d, want 7", size)
		}
	}
	if got := walks.Load(); got != 2 {
		t.Fatalf("walks = %d, want failed walk and successful refill", got)
	}
}
