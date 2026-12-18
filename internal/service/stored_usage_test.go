// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// storedObject is one object of a fake S3 listing. Objects of no length
// are tested in internal/usage: a listing of S3 records every length.
type storedObject struct {
	key      string
	size     int64
	class    string
	modified string
}

// storedListing lists objects from a fake S3 Bucket into a new local
// listing, and returns its folder.
func storedListing(t *testing.T, objects []storedObject) string {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-kept</Name><IsTruncated>false</IsTruncated>`)
		for _, object := range objects {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>%s</LastModified><ETag>"e"</ETag><StorageClass>%s</StorageClass></Contents>`, object.key, object.size, object.modified, object.class)
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-kept", EndpointURL: provider.URL, S3Region: "us-east-1", Anonymous: true, Output: location, Stderr: os.Stderr}); err != nil {
		t.Fatalf("fixture listing: %v", err)
	}
	return location
}

// useStoredListing puts the listing at location in use for bucket as the
// inventory id, recorded as whole and holding files files, as an import
// of a whole Bucket records it: no sum of lengths, every file unsized.
func useStoredListing(t *testing.T, store *sqlite.Store, bucket extid.StorageID, location string, id byte, files int64) {
	t.Helper()
	ctx := t.Context()
	binding, err := store.InventoryAttachmentBinding(ctx, bucket)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	inventory := extid.Payload{id}
	// The listing ends after every object's time, whatever the clock says,
	// so that the ages and the timeline count every object of the test.
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	handle.ListingFinishedAt = &now
	_, _, err = store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: location, ImportedAt: now,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingStartedAt: &now, ListingFinishedAt: now,
			ManifestSHA256: handle.ManifestSHA256, FileCount: &files,
			LeftOut: storage.LeftOut{UnsizedFiles: files},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.InventoryID = &inventory
	handle.AttachedAt = now
	if _, err := store.AttachInventoryHandle(ctx, bucket, handle, nil); err != nil {
		t.Fatal(err)
	}
}

// storedObjects is a small Bucket with nested registered paths (storedPaths),
// one an object's exact key and one holding nothing, objects under no
// registered path, mixed storage classes, folder markers, and
// modification times over several months.
var storedObjects = []storedObject{
	{"a/", 0, "STANDARD", "2025-12-30T10:00:00Z"},
	{"a/b/4.txt", 0, "", "2025-11-03T00:00:00Z"},
	{"a/b/c/1.parquet", 100, "STANDARD", "2026-11-20T00:00:00Z"},
	{"a/b/c/2.PARQUET", 200_000, "STANDARD_IA", "2026-10-02T00:00:00Z"},
	{"a/b/c/d/3.csv.gz", 4_000, "STANDARD_IA", "2026-06-15T00:00:00Z"},
	{"a/x.txt", 5, "STANDARD", "2026-11-23T00:00:00Z"},
	{"a/y/5.json", 3 << 20, "GLACIER_IR", "2026-08-01T00:00:00Z"},
	{"a/y/z/6.json", 70 << 20, "STANDARD_IA", "2026-05-01T00:00:00Z"},
	{"e", 1, "STANDARD", "2026-11-01T00:00:00Z"},
	{"m/", 0, "STANDARD", "2026-01-01T00:00:00Z"},
	{"n/m/", 0, "", "2026-02-01T00:00:00Z"},
	{"q/r/8.tif", 2_000, "STANDARD", "2026-09-09T00:00:00Z"},
	{"top.bin", 70 << 20, "", "2026-11-10T00:00:00Z"},
}

// storedPaths are the registered paths of storedObjects, with tags on
// some of them that the paths below inherit, and descriptions.
var storedPaths = []string{
	`{"path":"a/","description":"atlas","tags":{"team":"maps","tier":"hot"},"refresh":false}`,
	`{"path":"a/b/","tags":{"tier":"cold"},"refresh":false}`,
	`{"path":"a/b/c/","tags":{"owner":"ana"},"refresh":false}`,
	`{"path":"a/x.txt","tags":{"tier":"warm"},"refresh":false}`,
	`{"path":"e/","description":"empty","refresh":false}`,
	`{"path":"n/m/","tags":{"owner":"bo"},"refresh":false}`,
}

// storedRecord is a record with the S3 Bucket priced of storedObjects,
// its paths registered, the listing in use, and its figures counted.
func storedRecord(t *testing.T) (*listerRecord, extid.StorageID) {
	t.Helper()
	record := newListerRecord(t)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: typed}
	useStoredListing(t, record.backend.Store, bucket, storedListing(t, storedObjects), 1, int64(len(storedObjects)))
	for _, body := range storedPaths {
		if status, answer := record.serve("POST", "/api/v1/storage/priced/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", body, status, answer)
		}
	}
	countFigures(t, record)
	return record, bucket
}

func countFigures(t *testing.T, record *listerRecord) {
	t.Helper()
	if status, answer := record.serve("POST", "/api/v1/storage/priced/analysis", ""); status != http.StatusOK {
		t.Fatalf("inventory analyze: %d %v", status, answer)
	}
}

// storedQuery asks for the summary, the immediate children and every part
// stored totals hold.
const storedQuery = "depth=1&resolution=month&include=unfiltered&include=timeline&include=ages&include=size_bands&include=types&include=described&include=tags&include=kinds&include=space"

func usageOf(t *testing.T, record *listerRecord, path, query string) (int, map[string]any) {
	t.Helper()
	return record.serve("GET", "/api/v1/storage/priced/usage?path="+path+"&"+query, "")
}

// withScanLimit runs with storage.ScanFileLimit and storage.UsageReadLimit
// at limit.
func withScanLimit(t *testing.T, limit int64) {
	t.Helper()
	scan, read := storage.ScanFileLimit, storage.UsageReadLimit
	storage.ScanFileLimit, storage.UsageReadLimit = limit, limit
	t.Cleanup(func() { storage.ScanFileLimit, storage.UsageReadLimit = scan, read })
}

// defaultScanLimits puts storage.ScanFileLimit and storage.UsageReadLimit
// back at what a server has.
func defaultScanLimits() {
	storage.ScanFileLimit, storage.UsageReadLimit = storage.DefaultScanFileLimit, storage.DefaultUsageReadLimit
}

// leaveFiguresIncomplete clears the stamp of the stored totals of priced,
// as a new version of its inventory in use does: they are no longer
// complete, and every figure is still stored. Registering and
// unregistering a path keep them complete.
func leaveFiguresIncomplete(t *testing.T, record *listerRecord) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE inventory_handles SET figures_manifest_sha256 = NULL, figures_registration_generation = NULL
WHERE storage_pk = (SELECT storage_pk FROM storage_resources WHERE slug = 'priced')`)
	if err != nil {
		t.Fatal(err)
	}
}

// A usage report of the root and of each registered folder of a Bucket,
// answered from its stored totals, is the answer a read of the listing
// gives, member for member, costs included; with the figures not
// complete it is read from the listing again, and above the limit it is
// refused rather than given from figures that are not complete.
func TestStoredUsageMatchesTheListing(t *testing.T) {
	record, _ := storedRecord(t)
	paths := []string{"", "a/", "a/b/", "a/b/c/", "e/", "n/m/"}

	// Above the limit, every answer is from the stored totals or none.
	withScanLimit(t, 0)
	stored := map[string]map[string]any{}
	for _, path := range paths {
		status, answer := usageOf(t, record, path, storedQuery)
		if status != http.StatusOK {
			t.Fatalf("stored usage of %q: %d %v", path, status, answer)
		}
		if _, left := answer["unavailable_parts"]; left {
			t.Fatalf("stored usage of %q left out %v", path, answer["unavailable_parts"])
		}
		stored[path] = answer
	}

	if subtree := stored[""]["subtree"].(map[string]any); subtree["file_count"] != float64(len(storedObjects)) {
		t.Fatalf("root subtree = %v, want every object", subtree)
	}
	for _, band := range stored[""]["ages"].([]any) {
		if row := band.(map[string]any); row["label"] == "future" && row["subtree"].(map[string]any)["file_count"] != float64(0) {
			t.Fatalf("ages = %v, want no object after the listing's end", stored[""]["ages"])
		}
	}

	leaveFiguresIncomplete(t, record)
	status, answer := usageOf(t, record, "a/", storedQuery)
	if status != http.StatusUnprocessableEntity || errorReason(answer) != "not_analyzed" {
		t.Fatalf("usage with figures not complete above the limit = %d %v, want USAGE_READ_LIMIT not_analyzed", status, answer)
	}

	defaultScanLimits()
	for _, path := range paths {
		status, read := usageOf(t, record, path, storedQuery)
		if status != http.StatusOK {
			t.Fatalf("usage of %q read from the listing: %d %v", path, status, read)
		}
		if !reflect.DeepEqual(stored[path], read) {
			for member, value := range read {
				if !reflect.DeepEqual(stored[path][member], value) {
					t.Errorf("%q: %s from stored totals = %v\nfrom the listing = %v", path, member, stored[path][member], value)
				}
			}
			for member := range stored[path] {
				if _, ok := read[member]; !ok {
					t.Errorf("%q: %s only from stored totals", path, member)
				}
			}
		}
	}
}

func errorReason(answer map[string]any) string {
	failure, _ := answer["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	reason, _ := details["reason"].(string)
	return reason
}

// Above the limit, parts stored totals do not hold are left out and
// named; a filter, a deeper tree and the largest view are refused as
// needing each file, and a path that is not registered as not sized. At
// or below the limit the same requests read the listing.
func TestStoredUsageAboveTheLimit(t *testing.T) {
	record, _ := storedRecord(t)
	withScanLimit(t, 0)

	status, answer := usageOf(t, record, "a/", "include=largest_files&include=median_bytes&include=size_bands&include=panel_path&include=inspection&include=hints&resolution=day&include=timeline")
	if status != http.StatusOK {
		t.Fatalf("usage = %d %v", status, answer)
	}
	if got := fmt.Sprint(answer["unavailable_parts"]); got != "[timeline largest_files median_bytes inspection hints]" {
		t.Errorf("unavailable_parts = %s", got)
	}
	for _, member := range []string{"largest_files", "median_bytes", "inspection", "hints", "timeline"} {
		if _, ok := answer[member]; ok {
			t.Errorf("%s answered from stored totals", member)
		}
	}
	if _, ok := answer["size_bands"]; !ok || answer["panel_path"] != "a/" {
		t.Errorf("size_bands or panel_path missing: %v", answer)
	}

	for _, query := range []string{"query=ext:csv", "depth=2", "view=largest"} {
		status, answer := usageOf(t, record, "a/", query)
		if status != http.StatusUnprocessableEntity || errorReason(answer) != "not_in_stored_totals" {
			t.Errorf("%s = %d %v, want USAGE_READ_LIMIT not_in_stored_totals", query, status, answer)
		}
	}
	// m/ holds only its own key, which the profile of the root counts
	// among its direct objects and names no folder for: the inventory's
	// key index counts it.
	status, answer = usageOf(t, record, "m/", "")
	if status != http.StatusUnprocessableEntity || errorReason(answer) != "not_registered" {
		t.Errorf("unregistered m/ = %d %v, want USAGE_READ_LIMIT not_registered", status, answer)
	}
	if details := answer["error"].(map[string]any)["details"].(map[string]any); details["file_count"] != float64(1) || details["file_count_exact"] != true {
		t.Errorf("details of m/ = %v, want its one object", details)
	}
	// a/y/z/ is no child of a registered path: the record knows only the
	// count of the folder that holds it, and the key index its own.
	status, answer = usageOf(t, record, "a/y/z/", "")
	if details, _ := answer["error"].(map[string]any)["details"].(map[string]any); status != http.StatusUnprocessableEntity ||
		details["reason"] != "not_registered" || details["file_count"] != float64(1) || details["file_count_exact"] != true {
		t.Errorf("unregistered a/y/z/ = %d %v, want not_registered by its own count", status, answer)
	}

	defaultScanLimits()
	status, answer = usageOf(t, record, "a/", "include=largest_files&include=median_bytes&query=ext:csv")
	if status != http.StatusOK || answer["unavailable_parts"] != nil || answer["largest_files"] == nil {
		t.Errorf("usage at the limit = %d %v, want read from the listing", status, answer)
	}
}

// After another inventory is put in use, nothing is answered from the
// figures counted from the one before: above the limit the request is
// refused, and at it the new listing is read.
func TestStoredUsageAfterAnotherInventory(t *testing.T) {
	record, bucket := storedRecord(t)
	useStoredListing(t, record.backend.Store, bucket, storedListing(t, []storedObject{{"z/1", 7, "STANDARD", "2026-11-01T00:00:00Z"}}), 2, 1)

	withScanLimit(t, 0)
	status, answer := usageOf(t, record, "", "")
	if status != http.StatusUnprocessableEntity || errorReason(answer) != "not_analyzed" {
		t.Fatalf("root usage = %d %v, want USAGE_READ_LIMIT not_analyzed", status, answer)
	}

	defaultScanLimits()
	status, answer = usageOf(t, record, "", "")
	subtree, _ := answer["subtree"].(map[string]any)
	if status != http.StatusOK || subtree["file_count"] != float64(1) || subtree["size_bytes"] != float64(7) {
		t.Fatalf("root usage = %d %v, want the new listing's one object", status, answer)
	}
	if !strings.Contains(fmt.Sprint(answer["children"]), "z/") {
		t.Errorf("children = %v", answer["children"])
	}
}

// Grouped totals of a Bucket add each registered path's stored own
// totals by its effective value: every object once, under its nearest
// registered path, a tag inherited from above included. Registering and
// unregistering a path through the operation keep them. When the figures
// are not complete for the paths registered now, no value has a figure:
// none is a stale count or a zero.
func TestGroupedTotalsFromStoredFigures(t *testing.T) {
	record, bucket := storedRecord(t)
	groups := func() map[string]map[string]any {
		t.Helper()
		status, answer := record.serve("POST", "/api/v1/paths/query", `{"include":["groups"],"group_by":["tier"],"filter":{"storage_ids":["`+bucket.String()+`"]}}`)
		if status != http.StatusOK {
			t.Fatalf("grouped query = %d %v", status, answer)
		}
		group := answer["groups"].(map[string]any)["tier"].(map[string]any)
		if group["basis"] != "partition" {
			t.Fatalf("basis = %v, want partition", group["basis"])
		}
		values := map[string]map[string]any{}
		for _, value := range group["values"].([]any) {
			row := value.(map[string]any)
			name, _ := row["value"].(string)
			values[name] = row
		}
		return values
	}
	// e/, registered after the listing ended, of which it lists nothing,
	// was never measured: nothing says what it holds, so it adds nothing
	// and is counted never refreshed, not a 0 (PathGroup).
	want := map[string][3]float64{
		"cold": {4, 204_100, 0},
		"hot":  {3, 3<<20 + 70<<20, 0},
		"warm": {1, 5, 0},
		"":     {5, 70<<20 + 2_000 + 1, 1},
	}
	check := func() {
		t.Helper()
		values := groups()
		for name, figures := range want {
			row := values[name]
			if row["file_count"] != figures[0] || row["size_bytes"] != figures[1] || row["unobserved_count"] != figures[2] || row["estimated_storage_cost"] == nil {
				t.Errorf("%q = %v, want %v files, bytes and unobserved paths", name, row, figures)
			}
		}
	}
	check()

	// A registration as any client sends it keeps the figures counted:
	// a/y/ takes its two objects from a/, and gives them back when
	// unregistered.
	if status, answer := record.serve("POST", "/api/v1/storage/priced/paths", `{"path":"a/y/","tags":{"tier":"cold"},"refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register a/y/: %d %v", status, answer)
	}
	counted := want
	want = map[string][3]float64{
		"cold": {6, 204_100 + 3<<20 + 70<<20, 0},
		"hot":  {1, 0, 0},
		"warm": {1, 5, 0},
		"":     {5, 70<<20 + 2_000 + 1, 1},
	}
	check()
	if status, answer := record.serve("DELETE", "/api/v1/storage/priced/path?path=a/y/&force=true", ""); status != http.StatusOK {
		t.Fatalf("unregister a/y/: %d %v", status, answer)
	}
	want = counted
	check()

	leaveFiguresIncomplete(t, record)
	for name, row := range groups() {
		// The paths of unknown figures are the paths the row counts: those
		// the list leaves out are counted in none.
		if row["file_count"] != nil || row["size_bytes"] != nil || row["without_totals_count"] != row["path_count"] || row["unobserved_count"] != float64(0) || row["estimated_storage_cost"] != nil {
			t.Errorf("%q with figures not counted = %v, want no figure", name, row)
		}
	}

	countFigures(t, record)
	check()
}

// Registering a path of a Bucket that the record counts more files under
// than a request reads one by one reads it from the inventory in use, as
// a smaller one is: it gets its first observation, and its stored totals,
// which answer a usage report of it.
func TestRegisteringAboveTheLimitMeasuresThePath(t *testing.T) {
	record, _ := storedRecord(t)
	withScanLimit(t, 0)

	status, answer := record.serve("POST", "/api/v1/storage/priced/paths", `{"path":"a/b/c/d/"}`)
	if status != http.StatusCreated {
		t.Fatalf("register a/b/c/d/: %d %v", status, answer)
	}
	if refresh := answer["refresh"].(map[string]any); refresh["outcome"] != "succeeded" || refresh["source"] != "inventory" {
		t.Errorf("a/b/c/d/ = %v, want it measured from the inventory", answer)
	}
	subtree, _ := answer["registration"].(map[string]any)["observation"].(map[string]any)["subtree"].(map[string]any)
	if subtree["file_count"] != float64(1) {
		t.Errorf("a/b/c/d/ observation = %v, want its object", subtree)
	}
	status, usage := usageOf(t, record, "a/b/c/d/", storedQuery)
	if status != http.StatusOK || usage["subtree"].(map[string]any)["file_count"] != float64(1) {
		t.Errorf("usage of a/b/c/d/ = %d %v, want its object from its stored totals", status, usage)
	}
}

// A request that says refresh: true for a path registered already reads
// it from the inventory in use, however many files the record counts
// under it, as a new path is read.
func TestRefreshingARegisteredPathAboveTheLimitReadsIt(t *testing.T) {
	record, _ := storedRecord(t)
	withScanLimit(t, 1)

	if status, answer := record.serve("POST", "/api/v1/storage/priced/paths", `{"path":"a/y/","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register a/y/: %d %v", status, answer)
	}
	status, answer := record.serve("POST", "/api/v1/storage/priced/paths", `{"path":"a/y/","refresh":true}`)
	refresh, _ := answer["refresh"].(map[string]any)
	observation, _ := answer["registration"].(map[string]any)["observation"].(map[string]any)
	subtree, _ := observation["subtree"].(map[string]any)
	if status != http.StatusOK || refresh["outcome"] != "succeeded" || refresh["source"] != "inventory" || refresh["reason"] != nil || subtree["file_count"] != float64(2) {
		t.Errorf("a/y/ refreshed = %d %v, want its two objects read from the inventory", status, answer)
	}
}

// Registering a path of a Bucket whose figures are not counted reads it
// from the inventory in use, however many files the inventory lists: only
// stored totals of the path, or of a registered path above it, leave a
// path unmeasured.
func TestRegisteringBeforeACountReadsThePath(t *testing.T) {
	record := newListerRecord(t)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	useStoredListing(t, record.backend.Store, extid.StorageID{ID: typed}, storedListing(t, storedObjects), 1, int64(len(storedObjects)))
	withScanLimit(t, 1)

	status, answer = record.serve("POST", "/api/v1/storage/priced/paths", `{"path":"q/"}`)
	if refresh, _ := answer["refresh"].(map[string]any); status != http.StatusCreated || refresh["outcome"] != "succeeded" || refresh["reason"] != nil {
		t.Errorf("q/ of a Bucket of %d objects with no count = %d %v, want it measured from the inventory", len(storedObjects), status, answer)
	}
}

// Registering a path while a listing of one prefix is in use reads it from
// that listing, however many files it lists: an inventory analysis, which
// that listing refuses, cannot measure it.
func TestRegisteringUnderAPrefixListingReadsThePath(t *testing.T) {
	record := openV1Record(t)
	bucket, err := record.addStorage(t.Context(), apiv1.CreateStorageRequest{
		Slug: new("archive"), Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}), LiveListing: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := bucket.Storage.ID
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/storage/v1/b/fixture-gcs" {
			fmt.Fprint(w, `{"kind":"storage#bucket","name":"fixture-gcs"}`)
			return
		}
		fmt.Fprint(w, `{"kind":"storage#objects","items":[`+
			`{"name":"lab/a.dat","bucket":"fixture-gcs","size":"3","updated":"2026-11-20T00:00:00Z","storageClass":"STANDARD","generation":"1700000000000000","etag":"fixture"},`+
			`{"name":"lab/b.dat","bucket":"fixture-gcs","size":"4","updated":"2026-11-20T00:00:00Z","storageClass":"STANDARD","generation":"1700000000000000","etag":"fixture"},`+
			`{"name":"lab/small/c.dat","bucket":"fixture-gcs","size":"5","updated":"2026-11-20T00:00:00Z","storageClass":"STANDARD","generation":"1700000000000000","etag":"fixture"}]}`)
	}))
	defer provider.Close()
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "gs://fixture-gcs/lab/", Output: dataset, EndpointURL: provider.URL, Anonymous: true}); err != nil {
		t.Fatal(err)
	}
	if err := record.importInUse(t.Context(), id, dataset); err != nil {
		t.Fatal(err)
	}
	withScanLimit(t, 1)

	result, err := record.register(t.Context(), id, apiv1.CreatePathRequest{Path: "lab/small/"})
	if err != nil || result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded ||
		result.Registration == nil || result.Registration.Observation == nil || result.Registration.Observation.Subtree.FileCount != 1 {
		t.Errorf("lab/small/ under a listing of lab/ = %+v, %v, want it measured from that listing", result, err)
	}
}

// Putting a whole Bucket's listing of more files than a request reads one
// by one in use measures no path; an inventory analysis then measures every
// one, the root included, in one read.
func TestALargeListingInUseIsMeasuredByACount(t *testing.T) {
	for _, limit := range []int64{100, 1_000_000} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			withScanLimit(t, limit)
			record := newWiredRecord(t)
			bucket := record.addGCSBucket(t, "fixture-gcs")
			if status, body := record.call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/paths", `{"path":"bulk/","refresh":false}`); status != http.StatusCreated {
				t.Fatalf("register bulk/ = %d %v", status, body)
			}
			if status, body := record.importing(t, bucket, map[string]any{"location": gcsListing(t)}); status != http.StatusCreated {
				t.Fatalf("importInventory = %d %v", status, body)
			}
			observed := func(path string) any {
				_, answer := record.call(t, http.MethodGet, "/api/v1/storage/"+bucket+"/path?path="+path, "")
				return answer["observation"]
			}
			if measured := observed("bulk/") != nil && observed("") != nil; measured != (limit == 1_000_000) {
				t.Fatalf("limit %d: bulk/ %v, root %v after the listing went in use", limit, observed("bulk/"), observed(""))
			}

			if status, build := record.call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/analysis", ""); status != http.StatusOK {
				t.Fatalf("analyzeInventory = %d %v", status, build)
			}
			bulk, _ := observed("bulk/").(map[string]any)
			subtree, _ := bulk["subtree"].(map[string]any)
			if subtree["file_count"] != float64(1100) || observed("") == nil {
				t.Errorf("after an inventory analysis: bulk/ %v, root %v", bulk, observed(""))
			}
		})
	}
}

// getPathPatterns refuses a folder that is not registered, under which the
// record counts more files than it reads, before opening the listing, so
// before reading any row of it (entries_read 0), by the count the stored
// totals of the nearest registered path above it give it as one of its
// child folders. The root and a registered path answer from the patterns
// the count stored beside their profiles instead.
func TestPathPatternsRefuseByTheRecordedCountBeforeReading(t *testing.T) {
	previous := summaryRowLimit
	summaryRowLimit = 1
	t.Cleanup(func() { summaryRowLimit = previous })
	record, _ := storedRecord(t)

	// The root and a registered path answer from the patterns the count
	// stored, with no read, whatever their files.
	for _, path := range []string{"", "a/"} {
		if status, answer := record.serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, ""); status != http.StatusOK || answer["estimate"] != nil {
			t.Errorf("file patterns of %q = %d %v, want the stored, counted patterns", path, status, answer)
		}
	}
	for path, files := range map[string]float64{"a/y/": 2} {
		status, answer := record.serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, "")
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusUnprocessableEntity || failure["code"] != "PATH_PATTERNS_READ_LIMIT" ||
			details["entries_read"] != float64(0) || details["file_count"] != files {
			t.Errorf("file patterns of %q = %d %v, want PATH_PATTERNS_READ_LIMIT before reading, with file_count %v", path, status, answer, files)
		}
	}
}

// interleavedStore is the record, with between runs once, as a usage
// report reads its stored totals: after the report read its inventory
// handle and its registered paths, and before its figures.
type interleavedStore struct {
	*sqlite.Store
	between func()
}

func (store *interleavedStore) StoredFigures(ctx context.Context, id extid.StorageID, path string, every bool) (storage.StoredFigures, error) {
	if between := store.between; between != nil {
		store.between = nil
		between()
	}
	return store.Store.StoredFigures(ctx, id, path, every)
}

// interleavedRecord is storedRecord over an interleavedStore.
func interleavedRecord(t *testing.T) (*interleavedStore, func(method, target, body string) (int, map[string]any), extid.StorageID) {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &interleavedStore{Store: store}
	record := composeOver(store, wrapped, thisMachine("test"), home, "test", nil)
	backend := record.backend()
	t.Cleanup(func() { _ = closeAfterListings(backend, record.close)() })
	serve := wiredServer(t, backend)

	status, answer := serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: typed}
	useStoredListing(t, store, bucket, storedListing(t, storedObjects), 1, int64(len(storedObjects)))
	for _, body := range storedPaths {
		if status, answer := serve("POST", "/api/v1/storage/priced/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", body, status, answer)
		}
	}
	if status, answer := serve("POST", "/api/v1/storage/priced/analysis", ""); status != http.StatusOK {
		t.Fatalf("inventory analyze: %d %v", status, answer)
	}
	return wrapped, serve, bucket
}

// A path registered, and the figures counted again, between a usage
// report's read of the registered paths and its read of the stored
// totals: the answer is counted by the registered paths of the figures'
// own snapshot, so the new path's objects are in its registered paths and
// tags, and nothing is left out of them.
func TestStoredUsageCountsByTheRegistrationsOfItsSnapshot(t *testing.T) {
	store, serve, _ := interleavedRecord(t)
	withScanLimit(t, 0)
	store.between = func() {
		if status, answer := serve("POST", "/api/v1/storage/priced/paths", `{"path":"a/y/","tags":{"tier":"new"},"refresh":false}`); status != http.StatusCreated {
			t.Errorf("register a/y/: %d %v", status, answer)
		}
		if status, answer := serve("POST", "/api/v1/storage/priced/analysis", ""); status != http.StatusOK {
			t.Errorf("inventory analyze: %d %v", status, answer)
		}
	}

	status, answer := serve("GET", "/api/v1/storage/priced/usage?path=&include=tags&include=described", "")
	if status != http.StatusOK {
		t.Fatalf("usage = %d %v", status, answer)
	}
	if !strings.Contains(fmt.Sprint(answer["registered"]), "a/y/") || !strings.Contains(fmt.Sprint(answer["tags"]), "value:new") {
		t.Errorf("registered %v, tags %v: want a/y/ and its tier, which the figures count", answer["registered"], answer["tags"])
	}
}

// Another inventory put in use, and counted, between a usage report's
// read of the inventory in use and its read of the stored totals: the
// report is read again, all of it of the new inventory, and none of it of
// the old one's handle beside the new one's figures.
func TestStoredUsageIsOfOneInventory(t *testing.T) {
	store, serve, bucket := interleavedRecord(t)
	withScanLimit(t, 0)
	store.between = func() {
		useStoredListing(t, store.Store, bucket, storedListing(t, []storedObject{{"z/1", 7, "STANDARD", "2026-11-01T00:00:00Z"}}), 2, 1)
		if status, answer := serve("POST", "/api/v1/storage/priced/analysis", ""); status != http.StatusOK {
			t.Errorf("inventory analyze: %d %v", status, answer)
		}
	}

	status, answer := serve("GET", "/api/v1/storage/priced/usage?path=", "")
	subtree, _ := answer["subtree"].(map[string]any)
	if status != http.StatusOK || answer["inventory_id"] != extid.NewInventoryID(extid.Payload{2}).String() || subtree["file_count"] != float64(1) {
		t.Errorf("usage = %d, inventory %v, subtree %v; want the new inventory's one object", status, answer["inventory_id"], subtree)
	}
}

// A path above the limit with more child folders than its profile names:
// its answer lists the 256 largest by size and counts the rest in
// children_left_out, as many and as large as a read of the listing finds
// them; another order of the children is refused, since those 256 are not
// the first of it, and at the limit the listing is read for it whole and
// lists every one.
func TestStoredUsageLeavesOutTheSmallerFolders(t *testing.T) {
	record := newListerRecord(t)
	if status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`); status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	_, answer := record.serve("GET", "/api/v1/storage/priced", "")
	typed, err := extid.Parse(answer["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var objects []storedObject
	for index := range 300 {
		objects = append(objects, storedObject{fmt.Sprintf("f%03d/x", index), int64(1000 + index), "STANDARD", "2026-11-01T00:00:00Z"})
	}
	useStoredListing(t, record.backend.Store, extid.StorageID{ID: typed}, storedListing(t, objects), 1, int64(len(objects)))
	countFigures(t, record)

	withScanLimit(t, 0)
	status, answer := usageOf(t, record, "", "")
	left, _ := answer["children_left_out"].(map[string]any)
	if status != http.StatusOK || len(answer["children"].([]any)) != 256 || left["folder_count"] != float64(44) ||
		left["subtree"].(map[string]any)["file_count"] != float64(44) {
		t.Fatalf("usage = %d, %d children, left out %v", status, len(answer["children"].([]any)), left)
	}
	if status, answer := usageOf(t, record, "", "sort=files"); status != http.StatusUnprocessableEntity || errorReason(answer) != "not_in_stored_totals" {
		t.Errorf("sort=files above the limit = %d %v, want USAGE_READ_LIMIT not_in_stored_totals", status, answer)
	}

	// At the limit the listing is read, and every folder listed by name.
	defaultScanLimits()
	status, answer = usageOf(t, record, "", "sort=name")
	children := answer["children"].([]any)
	if status != http.StatusOK || len(children) != 300 || children[0].(map[string]any)["path"] != "f000/" || answer["children_left_out"] != nil {
		t.Errorf("sort=name at the limit = %d with %d children, left out %v; want every one by name", status, len(children), answer["children_left_out"])
	}
}

// An import that counted the objects of a Bucket without summing their
// lengths lists its inventory with no size, every file unsized; an
// inventory analyze gives it the sum of the lengths, as the root's
// observation from the same listing has it.
func TestAnInventoryCountSumsTheLengthsOfAnImport(t *testing.T) {
	record := newListerRecord(t)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	useStoredListing(t, record.backend.Store, extid.StorageID{ID: typed}, storedListing(t, storedObjects), 1, int64(len(storedObjects)))
	result := func() map[string]any {
		t.Helper()
		status, page := record.serve("GET", "/api/v1/inventories?storage=priced", "")
		if status != http.StatusOK {
			t.Fatalf("listInventories = %d %v", status, page)
		}
		items := page["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("listInventories = %v, want one inventory", page)
		}
		return items[0].(map[string]any)["result"].(map[string]any)
	}

	files := float64(len(storedObjects))
	if before := result(); before["size_bytes"] != nil || before["unsized_files"] != files || before["file_count"] != files {
		t.Fatalf("imported inventory = %v, want no size and every file unsized", before)
	}
	var bytes int64
	for _, object := range storedObjects {
		bytes += object.size
	}
	countFigures(t, record)
	if after := result(); after["size_bytes"] != float64(bytes) || after["unsized_files"] != float64(0) || after["file_count"] != files {
		t.Fatalf("counted inventory = %v, want %d bytes and no file unsized", after, bytes)
	}
	_, root := usageOf(t, record, "", "depth=0")
	if subtree := root["subtree"].(map[string]any); subtree["size_bytes"] != float64(bytes) {
		t.Fatalf("root subtree = %v, want %d bytes", subtree, bytes)
	}
}

// Above the limit, a folder that is not registered and that the stored
// totals of the registered path above it name as a child folder is
// counted whole from that entry, as a read of the listing counts it,
// without its direct files and its folders; at the limit the listing is
// read.
func TestAnUnregisteredFolderIsCountedWholeAboveTheLimit(t *testing.T) {
	record, _ := storedRecord(t)
	// a/y/ lies in the registered a/, with tags; n/ holds the registered
	// n/m/; q/ holds one folder. The count registered n/, above n/m/: its
	// row is deleted, as no request deletes an automatic registration, and
	// the figures are counted again without that rule.
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DELETE FROM paths WHERE path = 'n/' AND registration_method = 'parent'`)
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("unregister n/: %v, %v", err, closeErr)
	}
	if status, answer := record.serve("POST", "/api/v1/storage/priced/analysis", `{"register_parents": false}`); status != http.StatusOK {
		t.Fatalf("inventory analyze: %d %v", status, answer)
	}
	paths := []string{"a/y/", "n/", "q/"}
	whole := []string{"subtree", "folder_markers", "estimated_storage_cost", "classes", "registered", "unregistered", "described", "tags", "unfiltered", "kinds"}

	withScanLimit(t, 0)
	stored := map[string]map[string]any{}
	for _, path := range paths {
		status, answer := usageOf(t, record, path, storedQuery)
		if status != http.StatusOK {
			t.Fatalf("usage of %q above the limit = %d %v", path, status, answer)
		}
		if answer["totals_only"] != true || len(answer["children"].([]any)) != 0 || answer["children_left_out"] != nil {
			t.Errorf("%q: totals_only %v, children %v, left out %v; want totals only and no children", path, answer["totals_only"], answer["children"], answer["children_left_out"])
		}
		if direct := answer["direct"].(map[string]any); direct["file_count"] != nil || direct["size_bytes"] != nil || direct["estimated_storage_cost"] != nil {
			t.Errorf("%q: direct = %v, want no figure", path, direct)
		}
		if got := fmt.Sprint(answer["unavailable_parts"]); got != "[timeline ages size_bands types]" {
			t.Errorf("%q: unavailable_parts = %s", path, got)
		}
		stored[path] = answer
	}
	if registered := stored["n/"]["registered"].([]any); len(registered) != 1 || registered[0].(map[string]any)["path"] != "n/m/" {
		t.Errorf("registered under n/ = %v, want n/m/", registered)
	}
	for _, query := range []string{"query=ext:json", "depth=2", "view=largest"} {
		status, answer := usageOf(t, record, "a/y/", query)
		if status != http.StatusUnprocessableEntity || errorReason(answer) != "not_in_stored_totals" {
			t.Errorf("a/y/ with %s = %d %v, want USAGE_READ_LIMIT not_in_stored_totals", query, status, answer)
		}
	}

	defaultScanLimits()
	for _, path := range paths {
		status, read := usageOf(t, record, path, storedQuery)
		if status != http.StatusOK || read["totals_only"] != nil {
			t.Fatalf("usage of %q at the limit = %d %v, want read from the listing", path, status, read)
		}
		for _, member := range whole {
			if !reflect.DeepEqual(stored[path][member], read[member]) {
				t.Errorf("%q: %s counted whole = %v\nfrom the listing = %v", path, member, stored[path][member], read[member])
			}
		}
	}
}

// A usage report read from the listing lists every child folder, as the
// previous release did. One from stored totals lists 256 at most, the
// first in the order asked, and counts the rest; with all_children it is
// read from the listing instead where that read is within the limit, and
// above it is the stored answer still.
func TestAUsageReportListsTheFirstChildFolders(t *testing.T) {
	record := newListerRecord(t)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// f000/ holds the most and f299/ the least.
	const folders = 300
	objects := make([]storedObject, folders)
	for index := range objects {
		objects[index] = storedObject{fmt.Sprintf("f%03d/x", index), int64(folders - index), "STANDARD", "2026-01-01T00:00:00Z"}
	}
	useStoredListing(t, record.backend.Store, extid.StorageID{ID: typed}, storedListing(t, objects), 1, folders)

	for _, sort := range []string{"size", "name", "files"} {
		status, answer := usageOf(t, record, "", "depth=1&sort="+sort)
		if children, _ := answer["children"].([]any); status != http.StatusOK || len(children) != folders || answer["children_left_out"] != nil {
			t.Fatalf("by %s from the listing = %d, %d children, left out %v; want every one", sort, status, len(children), answer["children_left_out"])
		}
	}

	countFigures(t, record)
	withScanLimit(t, 0)
	for _, query := range []string{"depth=1&sort=size", "depth=1&sort=size&all_children=true", "depth=1&sort=file_size"} {
		status, answer := usageOf(t, record, "", query)
		if status != http.StatusOK {
			t.Fatalf("%s = %d %v", query, status, answer)
		}
		children := answer["children"].([]any)
		left, _ := answer["children_left_out"].(map[string]any)
		if len(children) != 256 || left == nil || left["folder_count"] != float64(44) {
			t.Fatalf("%s: %d children, left out %v; want 256 and 44", query, len(children), left)
		}
		// The stored folders are the largest: f000/ to f255/.
		if first, last := children[0].(map[string]any)["path"], children[255].(map[string]any)["path"]; first != "f000/" || last != "f255/" {
			t.Errorf("%s: children run from %v to %v, want f000/ to f255/", query, first, last)
		}
		if subtree := left["subtree"].(map[string]any); subtree["file_count"] != float64(44) || subtree["size_bytes"] != float64(44*45/2) {
			t.Errorf("%s: left out %v, want the 44 smallest", query, subtree)
		}
	}

	defaultScanLimits()
	if status, answer := usageOf(t, record, "", "depth=1"); answer["children_left_out"] == nil {
		t.Fatalf("stored answer = %d %v, want 256 children and the rest left out", status, answer)
	}
	status, answer = usageOf(t, record, "", "depth=1&all_children=true")
	if children, _ := answer["children"].([]any); status != http.StatusOK || len(children) != folders || answer["children_left_out"] != nil {
		t.Fatalf("all_children = %d, %d children, left out %v; want every one, read from the listing", status, len(children), answer["children_left_out"])
	}
}
