// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// bucketRecord is a record with the S3 Bucket lake, read live at store,
// anonymously, with its registered paths and a managed inventory in use.
type bucketRecord struct {
	lister *listerRecord
	store  *testobjectstore.Store
	id     extid.StorageID
}

// newBucketRecord adds lake over a store holding objects, registers each
// of registered with the tag team=keep, and makes a managed inventory of
// lake, which completes in use.
func newBucketRecord(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	for _, key := range slices.Sorted(maps.Keys(objects)) {
		store.Put(key, objects[key].Size, objects[key].Class)
	}
	return newBucketRecordOn(t, store, registered...)
}

// newBucketRecordOn is newBucketRecord over a store that holds its
// objects already, which another record may read too.
func newBucketRecordOn(t *testing.T, store *testobjectstore.Store, registered ...string) bucketRecord {
	t.Helper()
	record := bucketRecord{lister: newListerRecord(t), store: store}
	body := `{"slug": "lake", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-lake", "region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	status, added := record.lister.serve(http.MethodPost, "/api/v1/storage", body)
	if status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}
	record.id = id

	for _, path := range registered {
		record.register(t, path)
	}
	record.list(t)
	return record
}

func (record bucketRecord) register(t *testing.T, path string) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}, "refresh": false}`, path)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

// list makes a managed listing of the whole Bucket, which completes in
// use, and answers its ID.
func (record bucketRecord) list(t *testing.T) string {
	t.Helper()
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/inventories", "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := swathtest.At(answer, "inventory.id").(string)
	if ended := record.lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

func (record bucketRecord) handle(t *testing.T) storage.InventoryHandleRecord {
	t.Helper()
	handle, attached, err := record.lister.store.GetInventoryHandle(t.Context(), record.id)
	if err != nil || !attached {
		t.Fatalf("handle = %v, %v", attached, err)
	}
	return handle
}

// refresh refreshes path through the record's refresher, as refreshPath
// does.
func (record bucketRecord) refresh(t *testing.T, path string) storage.PathRefreshResult {
	t.Helper()
	result, err := record.lister.backend.Refresher.RefreshPath(t.Context(), record.id, path, storage.PathRefreshRequest{})
	if err != nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	return result
}

// volatile are the members a read of the same objects may answer
// otherwise after another listing: when something was listed or
// observed, and which listing or read it came from.
var volatile = []string{"inventory_id", "next_cursor", "source", "run"}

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
		status, answer := record.lister.serve(http.MethodGet, target, "")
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
		status, answer := record.lister.serve(http.MethodPost, target, `{"source": "inventory"}`)
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", target, status, answer)
		}
		reads["lookup "+key] = normalized(swathtest.At(answer, "registration.observation"))
	}

	filter := `"filter": {"storage_ids": ["` + record.id.String() + `"]}`
	for name, body := range map[string]string{
		"find":    `{` + filter + `}`,
		"grouped": `{"include": ["groups"], "group_by": ["team"], ` + filter + `}`,
	} {
		status, answer := record.lister.serve(http.MethodPost, "/api/v1/paths/query", body)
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
		status, page := record.lister.serve(http.MethodGet, target, "")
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
	record.list(t)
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
	before := record.handle(t)

	record.store.Put("a/b/new", 200000, "STANDARD_IA")
	record.store.Put("a/b/changed", 23, "GLACIER")
	record.store.Remove("a/b/gone")
	record.refresh(t, "a/b/")

	after := record.handle(t)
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
			before := record.handle(t)

			test.change(record.store)
			for _, path := range test.refresh {
				record.refresh(t, path)
			}

			after := record.handle(t)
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
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-lake/a/", Output: listing, Connection: &source.Options{Endpoint: record.store.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	served := swathtest.Wired{Handler: NewAPIHandler(record.lister.backend)}
	status, answer := served.Importing(t, "lake", map[string]any{"location": listing, "use": false})
	if status != http.StatusCreated || swathtest.At(answer, "inventory.refreshable") != false {
		t.Fatalf("import of a/ = %d %v, want it not refreshable", status, answer)
	}
	if status, answer := served.PatchStorage(t, "lake", `{"inventory_id": "`+swathtest.At(answer, "inventory.id").(string)+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	before := record.handle(t)
	record.store.Put("a/b/new", 37, "STANDARD")
	record.store.Put("a/new/one", 41, "STANDARD")

	for _, prefix := range []string{"a/new/", "a/", "e/"} {
		status, answer := served.Call(t, http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+prefix, "{}")
		if status != http.StatusNotFound || swathtest.At(answer, "error.code") != "PATH_NOT_REGISTERED" {
			t.Errorf("refresh of %s, not registered = %d %v, want PATH_NOT_REGISTERED", prefix, status, answer)
		}
	}
	if status, answer := served.Call(t, http.MethodPost, "/api/v1/storage/lake/path/refresh?path=a/b/", `{"source": "live"}`); status != http.StatusOK || answer["updated_count"] != 1.0 {
		t.Errorf("refresh of a/b/, registered = %d %v, want its row updated", status, answer)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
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
				record.store.Put("e/", 61, "STANDARD")
				record.list(t)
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
			test.change(record.store)

			refreshed := refreshInto(t, record.lister, record.id, test.path, refreshOptions{})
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
				record.store.RefuseOnce("a/b/keep")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/", "a/b")
			if test.prepare != nil {
				test.prepare(t, record)
			}
			record.store.Put("a/b/more", 53, "STANDARD")
			record.store.Put("a/b", 59, "STANDARD")
			before := record.handle(t)
			files := swathtest.FolderFiles(t, before.Location)

			result, err := record.lister.backend.Refresher.RefreshPath(t.Context(), record.id, test.path, test.request)
			if err != nil {
				t.Fatalf("refresh %s: %v", test.path, err)
			}
			record.keptAsItWas(t, before, files)
			row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), test.path)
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

// keptAsItWas fails unless the inventory in use is still at before's
// version and its folder holds files, no more.
func (record bucketRecord) keptAsItWas(t *testing.T, before storage.InventoryHandleRecord, files map[string]bool) {
	t.Helper()
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 || !after.PublishedAt.Equal(before.PublishedAt) {
		t.Errorf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if written, _ := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); len(written) != 0 {
		t.Errorf("written into the inventory's folder: %v", written)
	}
}

// TestBucketPrefixRefreshWithoutAManagedInventory: a Bucket with no
// inventory in use, or with one imported, is refreshed as before.
func TestBucketPrefixRefreshWithoutAManagedInventory(t *testing.T) {
	t.Run("no inventory in use", func(t *testing.T) {
		store := testobjectstore.New(t, "example-lake")
		store.Put("a/b/one", 3, "STANDARD")
		record := bucketRecord{lister: newListerRecord(t), store: store}
		body := `{"slug": "lake", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-lake", "region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
		status, added := record.lister.serve(http.MethodPost, "/api/v1/storage", body)
		if status != http.StatusCreated {
			t.Fatalf("add lake: %d %v", status, added)
		}
		id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
		if err != nil {
			t.Fatal(err)
		}
		record.id = id
		record.register(t, "a/b/")

		result := record.refresh(t, "a/b/")
		if result.Source != storage.EntrySourceLive || result.UpdatedCount != 1 {
			t.Fatalf("refresh = %+v, want one path from a live read", result)
		}
	})

	t.Run("an imported inventory", func(t *testing.T) {
		record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
		location := filepath.Join(t.TempDir(), "listing")
		if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-lake", Connection: &source.Options{Endpoint: record.store.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Output: location, Stderr: io.Discard}); err != nil {
			t.Fatalf("listing: %v", err)
		}
		store := record.lister.store
		binding, err := store.InventoryAttachmentBinding(t.Context(), record.id)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := checkInventory(t.Context(), binding, location)
		if err != nil {
			t.Fatal(err)
		}
		inventory, now := extid.Payload{9, 9, 9}, time.Now().UTC()
		_, _, err = store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
			ID: inventory, StorageID: record.id, Location: location, ImportedAt: now,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &now, ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := swathtest.PutInventoryInUse(t.Context(), store, record.id, inventory, handle, now); err != nil {
			t.Fatal(err)
		}
		files := swathtest.FolderFiles(t, location)

		record.store.Put("a/b/more", 53, "STANDARD")
		result := record.refresh(t, "a/b/")
		if result.Source != storage.EntrySourceLive {
			t.Fatalf("refresh = %+v, want a live read", result)
		}
		record.keptAsItWas(t, handle, files)
	})
}

// TestBucketPrefixRefreshLosesARaceAndWalksAgain: two refreshes of a/b/
// prepare against one version. The one that publishes second finds the
// version moved, walks the prefix again and publishes against the new
// version; the record ends as a fresh listing has it.
func TestBucketPrefixRefreshLosesARaceAndWalksAgain(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
	record.store.Put("a/b/one", 1, "STANDARD")
	backend := record.lister.backend

	held := &holdingStore{Store: record.lister.store, reached: make(chan struct{}), release: make(chan struct{})}
	reads := listingread.New(record.lister.store, listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	loser := storage.NewRefresher(held, reads.Resolver("test"), backend.Service, nil)

	done := make(chan error, 1)
	go func() {
		_, err := loser.RefreshPath(t.Context(), record.id, "a/b/", storage.PathRefreshRequest{})
		done <- err
	}()
	select {
	case <-held.reached:
	case err := <-done:
		t.Fatalf("the first refresh ended before it published a version: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("the first refresh never reached its publication")
	}

	record.store.Put("a/b/three", 3, "GLACIER")
	record.refresh(t, "a/b/")
	won := record.handle(t).ManifestSHA256
	record.store.Put("a/b/four", 4, "STANDARD")

	close(held.release)
	if err := <-done; err != nil {
		t.Fatalf("the first refresh: %v", err)
	}
	if publishes := held.publishes.Load(); publishes != 2 {
		t.Fatalf("the first refresh published %d times, want a refused one and a second", publishes)
	}
	if final := record.handle(t).ManifestSHA256; final == won {
		t.Fatal("the first refresh published no version after the one that won")
	}
	record.sameAsFreshListing(t, []string{"a/b/", "a/", ""}, nil)
}

// TestRemovingARefreshedBucketInventoryRemovesItsVersions: a Bucket's
// inventory that a refresh of a/b/ versioned, deleted once another is in
// use, leaves nothing of it.
func TestRemovingARefreshedBucketInventoryRemovesItsVersions(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
	listed := record.handle(t)
	record.store.Put("a/b/new", 3, "STANDARD")
	record.refresh(t, "a/b/")
	if versioned := record.handle(t); versioned.ManifestSHA256 == listed.ManifestSHA256 {
		t.Fatalf("the refresh of a/b/ wrote no version: %+v", versioned)
	}

	id := extid.NewInventoryID(*listed.InventoryID).String()
	record.list(t)
	if status, answer := record.lister.serve(http.MethodDelete, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
		t.Fatalf("deleteInventory = %d %v", status, answer)
	}
	if _, err := os.Lstat(listed.Location); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the inventory's folder after its removal: %v, want it gone", err)
	}
	if left := swathtest.FilesOf(swathtest.FilesUnder(t, record.lister.home.InventoriesDirectory()), id); len(left) != 0 {
		t.Fatalf("files of the inventory after its removal: %q, want none", left)
	}
}
