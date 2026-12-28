// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

type bucketRecord struct {
	swathtest.BucketRecord
}

// withLimits returns a bucketRecord serving the same home with immutable
// operational read limits.
func (record bucketRecord) withLimits(t *testing.T, limits ReadLimits) bucketRecord {
	t.Helper()
	lister := *record.Lister
	options := testOptions()
	options.Limits = limits
	_, backend, closeRecord, err := openCompositionWith(t.Context(), Home(record.Lister.Home), "test", newCursorSecret(), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	lister.Backend = backend
	lister.Store = swathtest.RecordStore(t, backend)
	lister.CloseRecord = closeRecord
	lister.ServeFunc = wiredServer(t, backend)
	lister.Lister = swathtest.Lister{Served: &lister}
	return bucketRecord{BucketRecord: swathtest.BucketRecord{Lister: &lister, Store: record.Store, ID: record.ID}}
}

func newBucketRecord(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	return newBucketRecordWithLimits(t, ReadLimits{}, objects, registered...)
}

func newBucketRecordWithLimits(t *testing.T, limits ReadLimits, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	return bucketRecord{BucketRecord: swathtest.NewBucketRecord(t, openListerBackendWithLimits(limits), objects, registered...)}
}

func newBucketRecordOn(t *testing.T, store *testobjectstore.Store, registered ...string) bucketRecord {
	t.Helper()
	return bucketRecord{BucketRecord: swathtest.NewBucketRecordOn(t, openListerBackend, store, registered...)}
}

// volatile are the members a read of the same objects may answer
// otherwise after another listing: when something was listed or
// observed, and which listing or read it came from.
var volatile = []string{"inventory_id", "next_cursor", "observed_from", "source", "run", "current_through"}

// normalized is value without its volatile members, nor any member named
// for a time ("_at") but the time a file or object was last modified.
func normalized(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		kept := make(map[string]any, len(typed))
		for name, member := range typed {
			if strings.HasSuffix(name, "_at") && !strings.HasSuffix(name, "modified_at") || slices.Contains(volatile, name) {
				continue
			}
			kept[name] = normalized(member)
		}
		return kept
	case []any:
		kept := make([]any, len(typed))
		for index, member := range typed {
			kept[index] = normalized(member)
		}
		return kept
	}
	return value
}

// reads is every read the inventory in use answers at each of paths and
// at each registered key of keys, normalized, by the name of the read: the
// entries of each path, page by page; its usage report and its summary; the
// observation a refresh of each key from the inventory reads, by a lookup;
// the registered paths, found plainly and grouped by team.
func (record bucketRecord) reads(t *testing.T, paths, keys []string) map[string]any {
	t.Helper()
	reads := make(map[string]any)
	get := func(name, target string) {
		status, answer := record.Lister.Serve(http.MethodGet, target, "")
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", target, status, answer)
		}
		reads[name] = normalized(answer)
	}

	for _, path := range paths {
		escaped := url.QueryEscape(path)
		reads["ls "+path] = record.entries(t, escaped)
		get("usage report "+path, "/api/v1/storage/lake/usage?depth=3&path="+escaped)
		get("du "+path, "/api/v1/storage/lake/path-patterns?path="+escaped)
	}
	for _, key := range keys {
		target := "/api/v1/storage/lake/path/refresh?path=" + url.QueryEscape(key)
		status, answer := record.Lister.Serve(http.MethodPost, target, `{"source": "inventory"}`)
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", target, status, answer)
		}
		reads["lookup "+key] = normalized(swathtest.At(answer, "registration.observation"))
	}

	filter := `"filter": {"storage_ids": ["` + record.ID.String() + `"]}`
	for name, body := range map[string]string{
		"find":    `{` + filter + `}`,
		"grouped": `{"include": ["groups"], "group_by": ["team"], ` + filter + `}`,
	} {
		status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", body)
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", name, status, answer)
		}
		reads[name] = normalized(answer)
	}
	return reads
}

// entries are the rows of every page of path's entries, two a page. A
// prefix the inventory has no key under has none to page through: its
// read is listEntries' refusal, not_in_inventory.
func (record bucketRecord) entries(t *testing.T, path string) []any {
	t.Helper()
	var rows []any
	target := "/api/v1/storage/lake/entries?limit=2&path=" + path
	for {
		status, page := record.Lister.Serve(http.MethodGet, target, "")
		if reason := swathtest.At(page, "error.details.reason"); status == http.StatusBadRequest && rows == nil && reason == "not_in_inventory" {
			return []any{reason}
		}
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", target, status, page)
		}
		items, _ := page["items"].([]any)
		rows = append(rows, normalized(items).([]any)...)
		next, _ := page["next_cursor"].(string)
		if next == "" {
			return rows
		}
		target = "/api/v1/storage/lake/entries?limit=2&path=" + path + "&cursor=" + url.QueryEscape(next)
	}
}

// sameAsFreshListing fails unless every read of paths and keys answers,
// now, what it answers after a fresh listing of the whole Bucket is put in
// use.
func (record bucketRecord) sameAsFreshListing(t *testing.T, paths, keys []string) {
	t.Helper()
	refreshed := record.reads(t, paths, keys)
	record.List(t)
	fresh := record.reads(t, paths, keys)
	for name, read := range refreshed {
		got, _ := json.Marshal(read)
		want, _ := json.Marshal(fresh[name])
		if string(got) != string(want) {
			t.Errorf("%s after the refresh:\n  %s\nafter a fresh listing:\n  %s", name, got, want)
		}
	}
}

// TestBucketPrefixRefreshWritesTheInventory refreshes a/b/ after objects
// under it were added, removed and overwritten with another size and
// class: the refresh writes a version of the inventory in use, and every
// read of a/b/, of the registered a/ and the unregistered a/ … above it,
// and of the Bucket, answers what a fresh listing answers.
func TestBucketPrefixRefreshWritesTheInventory(t *testing.T) {
	record := newBucketRecord(t, map[string]testobjectstore.Object{
		"a":           {Size: 1, Class: "STANDARD"},
		"a/b":         {Size: 3, Class: "STANDARD"},
		"a/b/keep":    {Size: 5, Class: "STANDARD"},
		"a/b/gone":    {Size: 7, Class: "STANDARD"},
		"a/b/changed": {Size: 11, Class: "STANDARD"},
		"a/b.txt":     {Size: 13, Class: "STANDARD"},
		"a/c/x":       {Size: 17, Class: "GLACIER"},
		"z":           {Size: 19, Class: "STANDARD_IA"},
	}, "a/", "a/b/", "a/b/new", "a/b/gone", "a/b/changed", "a/b")
	before := record.Handle(t)

	record.Store.Put("a/b/new", 200000, "STANDARD_IA")
	record.Store.Put("a/b/changed", 23, "GLACIER")
	record.Store.Remove("a/b/gone")
	record.Refresh(t, "a/b/")

	after := record.Handle(t)
	if after.ManifestSHA256 == before.ManifestSHA256 || *after.InventoryID != *before.InventoryID {
		t.Fatalf("the handle after the refresh = %+v, want a new version of %+v", after, before)
	}
	if current := currentOf(t, after.Location); current != "" {
		t.Fatalf("CURRENT after the Bucket refresh = %q, want it absent", current)
	}
	record.sameAsFreshListing(t, []string{"a/b/", "a/", ""}, []string{"a/b/new", "a/b/gone", "a/b/changed", "a/b"})
}

// TestBucketPrefixRefreshCases refreshes prefixes after the Bucket
// changed in each way, with every read made once before the change so
// that what the readers hold is of the version replaced. After the
// refreshes the inventory in use is a later version of the one listed,
// and every read answers what a fresh listing of the Bucket answers.
func TestBucketPrefixRefreshCases(t *testing.T) {
	for _, test := range []struct {
		name     string
		register []string
		change   func(store *testobjectstore.Store)
		refresh  []string
	}{
		{
			name:    "a prefix emptied",
			change:  func(store *testobjectstore.Store) { store.Remove("a/b/", "a/b/keep", "a/b/old") },
			refresh: []string{"a/b/"},
		},
		{
			name:     "the only objects under a registered path removed",
			register: []string{"e/", "e/f/"},
			change:   func(store *testobjectstore.Store) { store.Remove("e/f/only") },
			refresh:  []string{"e/f/"},
		},
		{
			name:     "a new prefix",
			register: []string{"n/"},
			change: func(store *testobjectstore.Store) {
				store.Put("n/one", 31, "STANDARD")
				store.Put("n/deep/two", 200000, "STANDARD_IA")
			},
			refresh: []string{"n/"},
		},
		{
			name: "a/b/ and then a/",
			change: func(store *testobjectstore.Store) {
				store.Put("a/b/new", 37, "GLACIER")
				store.Put("a/c/y", 41, "STANDARD")
				store.Remove("a/b/old")
			},
			refresh: []string{"a/b/", "a/"},
		},
		{
			name: "the same prefix twice",
			change: func(store *testobjectstore.Store) {
				store.Put("a/b/new", 37, "GLACIER")
				store.Put("a/b/keep", 43, "STANDARD_IA")
			},
			refresh: []string{"a/b/", "a/b/"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			registered := append([]string{"a/", "a/b/"}, test.register...)
			record := newBucketRecord(t, swathtest.LakeObjects(), registered...)
			paths := append([]string{"a/b/", "a/", "e/", "e/f/", "n/", ""}, test.register...)
			record.reads(t, paths, nil)
			before := record.Handle(t)

			test.change(record.Store)
			for _, path := range test.refresh {
				record.Refresh(t, path)
			}

			after := record.Handle(t)
			if after.ManifestSHA256 == before.ManifestSHA256 || *after.InventoryID != *before.InventoryID {
				t.Fatalf("the handle after the refreshes = %+v, want a later version of %+v", after, before)
			}
			record.sameAsFreshListing(t, paths, nil)
		})
	}
}

// TestARefreshWritesIntoNoListingOfOnePrefix refreshes live with the copy of a
// listing of one prefix in use, which is not refreshable
// (api/v1/spec/api/schemas/Inventory.md#refreshable). A prefix that is not
// registered is refused inside it and outside it. A registered one takes the
// measurement, and the listing stays as it was.
func TestARefreshWritesIntoNoListingOfOnePrefix(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
	listing := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-lake/a/", Output: listing, Connection: &source.Options{Endpoint: record.Store.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	served := swathtest.Wired{Handler: NewAPIHandler(record.Lister.Backend)}
	status, answer := served.Importing(t, "lake", map[string]any{"location": listing, "use": false})
	if status != http.StatusCreated || swathtest.At(answer, "inventory.refreshable") != false {
		t.Fatalf("import of a/ = %d %v, want it not refreshable", status, answer)
	}
	if status, answer := served.PatchStorage(t, "lake", `{"inventory_id": "`+swathtest.At(answer, "inventory.id").(string)+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	before := record.Handle(t)
	record.Store.Put("a/b/new", 37, "STANDARD")
	record.Store.Put("a/new/one", 41, "STANDARD")

	for _, prefix := range []string{"a/new/", "a/", "e/"} {
		status, answer := served.Call(t, http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+prefix, "{}")
		if status != http.StatusNotFound || swathtest.At(answer, "error.code") != "PATH_NOT_REGISTERED" {
			t.Errorf("refresh of %s, not registered = %d %v, want PATH_NOT_REGISTERED", prefix, status, answer)
		}
	}
	if status, answer := served.Call(t, http.MethodPost, "/api/v1/storage/lake/path/refresh?path=a/b/", `{"source": "live"}`); status != http.StatusOK || answer["updated_count"] != 1.0 {
		t.Errorf("refresh of a/b/, registered = %d %v, want its row updated", status, answer)
	}
	if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Errorf("the listing's manifest is %s after the refreshes, want %s", after.ManifestSHA256, before.ManifestSHA256)
	}
}

// TestBucketPrefixRefreshSettlesParentsFromTheirSavedFigures: the figures
// of a/ and of the Bucket, read from the inventory in use, are settled
// from them and the prefix's old and new rows; e/'s, once the prefix under
// it is emptied, is measured again: by the guard on the newest time when
// its newest object went, and by the guard on its kind when only its own
// object, the newest, is left. Either way they are what a fresh listing
// gives them.
func TestBucketPrefixRefreshSettlesParentsFromTheirSavedFigures(t *testing.T) {
	for _, test := range []struct {
		name    string
		path    string
		before  func(t *testing.T, record bucketRecord)
		change  func(store *testobjectstore.Store)
		settled map[string]bool
	}{
		{
			name: "objects added, removed and overwritten",
			path: "a/b/",
			change: func(store *testobjectstore.Store) {
				store.Put("a/b/new", 200000, "STANDARD_IA")
				store.Put("a/b/keep", 47, "GLACIER")
				store.Remove("a/b/old")
			},
			settled: map[string]bool{"a/": true, "": true},
		},
		{
			name:    "the prefix under e/ emptied",
			path:    "e/f/",
			change:  func(store *testobjectstore.Store) { store.Remove("e/f/only") },
			settled: map[string]bool{"e/": false, "": true},
		},
		{
			name: "the prefix under e/ emptied, e/ keeping its own object",
			path: "e/f/",
			before: func(t *testing.T, record bucketRecord) {
				record.Store.Put("e/", 61, "STANDARD")
				record.List(t)
			},
			change:  func(store *testobjectstore.Store) { store.Remove("e/f/only") },
			settled: map[string]bool{"e/": false, "": true},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/", "e/", "e/f/")
			if test.before != nil {
				test.before(t, record)
			}
			test.change(record.Store)

			refreshed := refreshInto(t, record.Lister, record.ID, test.path, refreshOptions{})
			if refreshed.Version == nil {
				t.Fatal("the read was written into no version")
			}
			if settled := settledFromSaved(*refreshed.Version); !maps.Equal(settled, test.settled) {
				t.Fatalf("settled from saved figures = %v, want %v", settled, test.settled)
			}
			record.sameAsFreshListing(t, []string{test.path, "a/", "e/", ""}, nil)
		})
	}
}

// TestBucketPrefixRefreshFallsBackToFiguresAlone: a refresh that cannot
// write its read into the inventory in use publishes the read alone, as
// before, with no error: the inventory stays at its version, nothing is
// written into its folder, and the figure is a live read's.
func TestBucketPrefixRefreshFallsBackToFiguresAlone(t *testing.T) {
	many := int64(1000)
	for _, test := range []struct {
		name    string
		path    string
		prepare func(t *testing.T, record bucketRecord)
		request storage.PathRefreshRequest
	}{
		{name: "a read under an entry limit", path: "a/b/", request: storage.PathRefreshRequest{MaxEntries: &many}},
		{name: "a read under a time limit", path: "a/b/", request: storage.PathRefreshRequest{MaxDuration: new(time.Hour)}},
		{name: "an exact key", path: "a/b"},
		{
			name: "a walk that failed a page",
			path: "a/b/",
			prepare: func(_ *testing.T, record bucketRecord) {
				record.Store.RefuseOnce("a/b/keep")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/", "a/b")
			if test.prepare != nil {
				test.prepare(t, record)
			}
			record.Store.Put("a/b/more", 53, "STANDARD")
			record.Store.Put("a/b", 59, "STANDARD")
			before := record.Handle(t)
			files := swathtest.FolderFiles(t, before.Location)

			result, err := record.Lister.Backend.Refresher.RefreshPath(t.Context(), record.ID, test.path, test.request)
			if err != nil {
				t.Fatalf("refresh %s: %v", test.path, err)
			}
			record.KeptAsItWas(t, before, files)
			row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), test.path)
			if err != nil || row.Observation == nil {
				t.Fatalf("%s = (%+v, %v)", test.path, row, err)
			}
			if result.Source != storage.EntrySourceLive || row.Observation.Source != storage.ObservationSourceLive || row.Observation.InventoryID != nil {
				t.Errorf("the refresh answered %s and saved a figure from %s, want a live read's", result.Source, row.Observation.Source)
			}
			want := map[string]int64{"a/b/": 4, "a/b": 0}[test.path]
			if stats := row.Observation.Stats; want > 0 && (stats == nil || stats.Count != want) {
				t.Errorf("%s = %+v, want the %d objects under it now", test.path, row.Observation, want)
			}
			if exact := row.Observation.Exact; test.path == "a/b" && (exact == nil || exact.Bytes != 59) {
				t.Errorf("a/b = %+v, want the object of 59 bytes written now", row.Observation)
			}
		})
	}
}

// TestBucketPrefixRefreshWithoutAManagedInventory: a Bucket with no
// inventory in use, or with one imported, is refreshed as before.
func TestBucketPrefixRefreshWithoutAManagedInventory(t *testing.T) {
	t.Run("no inventory in use", func(t *testing.T) {
		store := testobjectstore.New(t, "example-lake")
		store.Put("a/b/one", 3, "STANDARD")
		record := bucketRecord{BucketRecord: swathtest.BucketRecord{Lister: swathtest.NewListerRecord(t, openListerBackend), Store: store}}
		body := `{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
		status, added := record.Lister.Serve(http.MethodPost, "/api/v1/storage", body)
		if status != http.StatusCreated {
			t.Fatalf("add lake: %d %v", status, added)
		}
		id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
		if err != nil {
			t.Fatal(err)
		}
		record.ID = id
		record.Register(t, "a/b/")

		result := record.Refresh(t, "a/b/")
		if result.Source != storage.EntrySourceLive || result.UpdatedCount != 1 {
			t.Fatalf("refresh = %+v, want one path from a live read", result)
		}
	})

	t.Run("an imported inventory", func(t *testing.T) {
		record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
		location := filepath.Join(t.TempDir(), "listing")
		if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-lake", Connection: &source.Options{Endpoint: record.Store.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Output: location, Stderr: io.Discard}); err != nil {
			t.Fatalf("listing: %v", err)
		}
		store := record.Lister.Store
		binding, err := store.InventoryAttachmentBinding(t.Context(), record.ID)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := checkInventory(t.Context(), binding, location)
		if err != nil {
			t.Fatal(err)
		}
		inventory, now := extid.Payload{9, 9, 9}, time.Now().UTC()
		_, _, err = store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
			ID: inventory, StorageID: record.ID, Location: location, ImportedAt: now,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &now, ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := swathtest.PutInventoryInUse(t.Context(), store, record.ID, inventory, handle, now); err != nil {
			t.Fatal(err)
		}
		files := swathtest.FolderFiles(t, location)

		record.Store.Put("a/b/more", 53, "STANDARD")
		result := record.Refresh(t, "a/b/")
		if result.Source != storage.EntrySourceLive {
			t.Fatalf("refresh = %+v, want a live read", result)
		}
		record.KeptAsItWas(t, handle, files)
	})
}

// TestBucketPrefixRefreshLosesARaceAndWalksAgain: two refreshes of a/b/
// prepare against one version. The one that publishes second finds the
// version moved, walks the prefix again and publishes against the new
// version; the record ends as a fresh listing has it.
func TestBucketPrefixRefreshLosesARaceAndWalksAgain(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
	record.Store.Put("a/b/one", 1, "STANDARD")
	backend := record.Lister.Backend

	held := &holdingStore{Store: record.Lister.Store, reached: make(chan struct{}), release: make(chan struct{})}
	reads := listingread.New(record.Lister.Store, listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	loser := storage.NewRefresher(held, reads.Resolver("test"), backend.Service, nil)

	done := make(chan error, 1)
	go func() {
		_, err := loser.RefreshPath(t.Context(), record.ID, "a/b/", storage.PathRefreshRequest{})
		done <- err
	}()
	select {
	case <-held.reached:
	case err := <-done:
		t.Fatalf("the first refresh ended before it published a version: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("the first refresh never reached its publication")
	}

	record.Store.Put("a/b/three", 3, "GLACIER")
	record.Refresh(t, "a/b/")
	won := record.Handle(t).ManifestSHA256
	record.Store.Put("a/b/four", 4, "STANDARD")

	close(held.release)
	if err := <-done; err != nil {
		t.Fatalf("the first refresh: %v", err)
	}
	if publishes := held.publishes.Load(); publishes != 2 {
		t.Fatalf("the first refresh published %d times, want a refused one and a second", publishes)
	}
	if final := record.Handle(t).ManifestSHA256; final == won {
		t.Fatal("the first refresh published no version after the one that won")
	}
	record.sameAsFreshListing(t, []string{"a/b/", "a/", ""}, nil)
}

// TestRemovingARefreshedBucketInventoryRemovesItsVersions: a Bucket's
// inventory that a refresh of a/b/ versioned, deleted once another is in
// use, leaves nothing of it.
func TestRemovingARefreshedBucketInventoryRemovesItsVersions(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
	listed := record.Handle(t)
	record.Store.Put("a/b/new", 3, "STANDARD")
	record.Refresh(t, "a/b/")
	if versioned := record.Handle(t); versioned.ManifestSHA256 == listed.ManifestSHA256 {
		t.Fatalf("the refresh of a/b/ wrote no version: %+v", versioned)
	}

	id := extid.NewInventoryID(*listed.InventoryID).String()
	record.List(t)
	if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
		t.Fatalf("deleteInventory = %d %v", status, answer)
	}
	if _, err := os.Lstat(listed.Location); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the inventory's folder after its removal: %v, want it gone", err)
	}
	if left := swathtest.FilesOf(swathtest.FilesUnder(t, record.Lister.InventoriesDirectory()), id); len(left) != 0 {
		t.Fatalf("files of the inventory after its removal: %q, want none", left)
	}
}

// readS3SnapshotRows decodes every swath/s3-objects/v1 Parquet row of handle
// in exact on-disk Parquet order without resorting, preserving all nullable
// columns (including ETag, size, storage class, and last_modified).
func readS3SnapshotRows(t *testing.T, handle storage.InventoryHandleRecord) []reader.S3Object {
	t.Helper()
	dataset := swathtest.OpenSnapshot(t, handle.Location, handle.ManifestSHA256)
	spec, ok := reader.Schema(dataset.Metadata().SchemaID)
	if !ok {
		t.Fatalf("unknown schema %q", dataset.Metadata().SchemaID)
	}
	raw, err := dataset.SeekParquet().Rows(t.Context(), seekparquet.Query{
		Limit:   1 << 20,
		Columns: spec.ColumnNames(),
	}, nil)
	if err != nil {
		t.Fatalf("Rows(%s): %v", handle.ManifestSHA256, err)
	}

	rows := make([]reader.S3Object, 0, len(raw))
	for i, r := range raw {
		obj, err := reader.DecodeS3Object(r)
		if err != nil {
			t.Fatalf("DecodeS3Object(%s) row %d: %v", handle.ManifestSHA256, i, err)
		}
		obj.Key = bytes.Clone(obj.Key)
		if obj.ETag == nil || *obj.ETag == "" {
			t.Fatalf("row %d (%q) missing ETag", i, obj.Key)
		}
		if i > 0 && bytes.Compare(rows[i-1].Key, obj.Key) >= 0 {
			t.Fatalf("Parquet rows out of strict UTF-8 byte order at %d: %q >= %q", i, rows[i-1].Key, obj.Key)
		}
		rows = append(rows, obj)
	}
	return rows
}

// serveR2TLS serves store over TLS for host, routing both child listing
// processes (via HTTPS_PROXY and AWS_CA_BUNDLE) and in-process live reads (via
// http.DefaultTransport.DialContext) to the local listener without touching
// DNS or the network.
func serveR2TLS(t *testing.T, host string, store *testobjectstore.Store) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	trustedFile := filepath.Join(t.TempDir(), "r2-ca.pem")
	if err := os.WriteFile(trustedFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	origin := httptest.NewUnstartedServer(store)
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	origin.StartTLS()
	t.Cleanup(origin.Close)

	originAddr := origin.Listener.Addr().String()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.Dial("tcp", originAddr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(upstream, client)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}))
	t.Cleanup(proxy.Close)

	t.Setenv("AWS_CA_BUNDLE", trustedFile)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Cleanup(swathsource.UseHostLookup(func(context.Context, string) ([]string, error) {
		return []string{"192.0.2.1"}, nil
	}))

	prevTransport := http.DefaultTransport
	cloned := prevTransport.(*http.Transport).Clone()
	origDial := cloned.DialContext
	if origDial == nil {
		var dialer net.Dialer
		origDial = dialer.DialContext
	}
	origProxy := cloned.Proxy
	cloned.Proxy = func(req *http.Request) (*url.URL, error) {
		if req.URL.Hostname() == host {
			return nil, nil
		}
		if origProxy != nil {
			return origProxy(req)
		}
		return nil, nil
	}
	cloned.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == host+":443" {
			return origDial(ctx, network, originAddr)
		}
		return origDial(ctx, network, addr)
	}
	http.DefaultTransport = cloned
	t.Cleanup(func() { http.DefaultTransport = prevTransport })
}

// assertR2FolderWalk verifies that every ListObjectsV2 query recorded since
// from stayed under wantPrefix, used delimiter "/", and never sent start-after
// (proving Swath's R2 folder walk ran for wantPrefix rather than the key-range
// engine or a whole-bucket relist).
func assertR2FolderWalk(t *testing.T, store *testobjectstore.Store, from int, wantPrefix string) {
	t.Helper()
	queries := store.Queries()
	if len(queries) <= from {
		t.Fatalf("expected ListObjectsV2 requests during refresh, got none (total=%d)", len(queries))
	}
	for _, q := range queries[from:] {
		if !strings.HasPrefix(q.Get("prefix"), wantPrefix) {
			t.Errorf("R2 refresh query %v prefix %q is outside %q", q, q.Get("prefix"), wantPrefix)
		}
		if q.Get("delimiter") != "/" {
			t.Errorf("R2 refresh query %v lacked delimiter=/", q)
		}
		if q.Has("start-after") {
			t.Errorf("R2 refresh query %v sent start-after (range engine instead of folder walk)", q)
		}
	}
}

// TestR2BucketPrefixRefreshMatchesFreshListing refreshes prefixes on a
// Cloudflare R2 Bucket serving ListObjectsV2 in R2 non-byte order, both by
// *.r2.cloudflarestorage.com host detection and by custom host with compat=r2.
// Both mutating keys under a registered prefix and emptying a prefix advance
// the inventory in use to a new patched version whose raw Parquet rows, ls
// pages, du/usage figures, path-patterns, lookups and find/grouped totals
// match a fresh full listing of the mutated R2 Bucket identically.
func TestR2BucketPrefixRefreshMatchesFreshListing(t *testing.T) {
	const r2Host = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"

	initialObjects := map[string]testobjectstore.Object{
		"a":                 {Size: 1, Class: "STANDARD"},
		"a/b":               {Size: 3, Class: "STANDARD"},
		"a/b/":              {Size: 0, Class: "STANDARD"},
		"a/b/0":             {Size: 4, Class: "STANDARD"},
		"a/b/A":             {Size: 6, Class: "STANDARD"},
		"a/b/_":             {Size: 8, Class: "STANDARD"},
		"a/b/a":             {Size: 10, Class: "STANDARD"},
		"a/b/file.jpg":      {Size: 12, Class: "STANDARD"},
		"a/b/file.jpg.orig": {Size: 14, Class: "STANDARD"},
		"a/b/e\u0301a":      {Size: 16, Class: "STANDARD"},
		"a/b/f":             {Size: 18, Class: "STANDARD"},
		"a/b/\uFF01":        {Size: 20, Class: "STANDARD"},
		"a/b/\U00010000":    {Size: 22, Class: "STANDARD"},
		"a/b/changed":       {Size: 11, Class: "STANDARD"},
		"a/b/gone":          {Size: 7, Class: "STANDARD"},
		"a/b/sub/keep":      {Size: 5, Class: "STANDARD"},
		"a/b.txt":           {Size: 13, Class: "STANDARD"},
		"a/b0":              {Size: 2, Class: "STANDARD"},
		"a/c/x":             {Size: 17, Class: "GLACIER"},
		"e/f/only":          {Size: 29, Class: "STANDARD_IA"},
		"e/f/only.orig":     {Size: 31, Class: "STANDARD_IA"},
		"z":                 {Size: 19, Class: "STANDARD_IA"},
	}

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (*testobjectstore.Store, string)
	}{
		{
			name: "r2.cloudflarestorage.com host",
			setup: func(t *testing.T) (*testobjectstore.Store, string) {
				store := testobjectstore.NewHandler("example-lake")
				store.SetKeyOrder(testobjectstore.R2KeyOrder)
				serveR2TLS(t, r2Host, store)
				body := fmt.Sprintf(`{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "auto", "endpoint_url": "https://%s", "path_style": true}, "anonymous": true, "live_listing": true}`, r2Host)
				return store, body
			},
		},
		{
			name: "custom host with compat=r2",
			setup: func(t *testing.T) (*testobjectstore.Store, string) {
				store := testobjectstore.New(t, "example-lake")
				store.SetKeyOrder(testobjectstore.R2KeyOrder)
				body := fmt.Sprintf(`{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "auto", "endpoint_url": %q, "path_style": true, "compat": "r2"}, "anonymous": true, "live_listing": true}`, store.URL)
				return store, body
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, addBody := tc.setup(t)
			for _, key := range slices.Sorted(maps.Keys(initialObjects)) {
				obj := initialObjects[key]
				store.Put(key, obj.Size, obj.Class)
			}
			if slices.IsSorted(store.Keys()) {
				t.Fatal("fixture keys are in UTF-8 byte order; R2 non-byte order is not exercised")
			}

			lister := swathtest.NewListerRecord(t, openListerBackend)
			status, added := lister.Serve(http.MethodPost, "/api/v1/storage", addBody)
			if status != http.StatusCreated {
				t.Fatalf("addStorage = %d %v", status, added)
			}
			id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
			if err != nil {
				t.Fatal(err)
			}
			record := bucketRecord{BucketRecord: swathtest.BucketRecord{Lister: lister, Store: store, ID: id}}
			for _, path := range []string{"a/", "a/b/", "a/b/new.jpg", "a/b/gone", "a/b/changed", "a/b", "e/", "e/f/"} {
				record.Register(t, path)
			}
			record.List(t)

			paths := []string{"a/b/", "a/b/sub/", "a/", "a/c/", "e/", "e/f/", ""}
			keys := []string{"a/b/new.jpg", "a/b/gone", "a/b/changed", "a/b"}
			record.reads(t, paths, keys)
			before := record.Handle(t)

			// 1. Mutate keys under a/b/: add, modify size/etag/class, delete; leave siblings untouched.
			store.Put("a/b/new.jpg", 200000, "STANDARD_IA")
			store.Put("a/b/new.jpg.orig", 41, "STANDARD")
			store.Put("a/b/sub/added", 43, "STANDARD")
			store.Put("a/b/\U00010001", 47, "STANDARD")
			store.Put("a/b/changed", 23, "GLACIER")
			store.Remove("a/b/gone")

			beforeQueries := len(store.Queries())
			result := record.Refresh(t, "a/b/")
			assertR2FolderWalk(t, store, beforeQueries, "a/b/")

			after := record.Handle(t)
			if after.ManifestSHA256 == before.ManifestSHA256 || *after.InventoryID != *before.InventoryID {
				t.Fatalf("handle after R2 refresh of a/b/ = %+v, want new version of %+v", after, before)
			}
			if result.InventoryID == nil || *result.InventoryID != *before.InventoryID {
				t.Fatalf("refresh result inventory_id = %v, want %v", result.InventoryID, *before.InventoryID)
			}
			patchedRows := readS3SnapshotRows(t, after)
			record.sameAsFreshListing(t, paths, keys)
			freshRows := readS3SnapshotRows(t, record.Handle(t))
			if !reflect.DeepEqual(patchedRows, freshRows) {
				t.Fatalf("R2 patched Parquet rows differ from fresh full listing:\n got: %+v\nwant: %+v", patchedRows, freshRows)
			}

			// 2. Empty e/f/ completely and refresh it.
			beforeEmpty := record.Handle(t)
			store.Remove("e/f/only", "e/f/only.orig")
			beforeEmptyQueries := len(store.Queries())
			emptyRes := record.Refresh(t, "e/f/")
			assertR2FolderWalk(t, store, beforeEmptyQueries, "e/f/")

			afterEmpty := record.Handle(t)
			if afterEmpty.ManifestSHA256 == beforeEmpty.ManifestSHA256 || *afterEmpty.InventoryID != *beforeEmpty.InventoryID {
				t.Fatalf("handle after R2 refresh emptying e/f/ = %+v, want new version of %+v", afterEmpty, beforeEmpty)
			}
			if emptyRes.InventoryID == nil || *emptyRes.InventoryID != *beforeEmpty.InventoryID {
				t.Fatalf("empty refresh result inventory_id = %v, want %v", emptyRes.InventoryID, *beforeEmpty.InventoryID)
			}
			emptyPatchedRows := readS3SnapshotRows(t, afterEmpty)
			record.sameAsFreshListing(t, paths, keys)
			emptyFreshRows := readS3SnapshotRows(t, record.Handle(t))
			if !reflect.DeepEqual(emptyPatchedRows, emptyFreshRows) {
				t.Fatalf("R2 emptied-folder Parquet rows differ from fresh full listing:\n got: %+v\nwant: %+v", emptyPatchedRows, emptyFreshRows)
			}
		})
	}
}
