// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// StoredObject is one object of a fake S3 listing. Objects of no length
// are tested in internal/usage: a listing of S3 records every length.
type StoredObject struct {
	Key      string
	Size     int64
	Class    string
	Modified string
}

// StoredListing lists objects from a fake S3 Bucket into a new local
// listing, and returns its folder.
func StoredListing(t *testing.T, objects []StoredObject) string {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-kept</Name><IsTruncated>false</IsTruncated>`)
		for _, object := range objects {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>%s</LastModified><ETag>"e"</ETag><StorageClass>%s</StorageClass></Contents>`, object.Key, object.Size, object.Modified, object.Class)
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-kept", Connection: &source.Options{Endpoint: provider.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Output: location, Stderr: os.Stderr}); err != nil {
		t.Fatalf("fixture listing: %v", err)
	}
	return location
}

// StoredObjects is a small Bucket with nested registered paths (storedPaths),
// one an object's exact key and one holding nothing, objects under no
// registered path, mixed storage classes, folder markers, and
// modification times over several months.
var StoredObjects = []StoredObject{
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

// StoredPaths are the registered paths of storedObjects, with tags on
// some of them that the paths below inherit, and descriptions.
var StoredPaths = []string{
	`{"path":"a/","description":"atlas","tags":{"team":"maps","tier":"hot"},"refresh":false}`,
	`{"path":"a/b/","tags":{"tier":"cold"},"refresh":false}`,
	`{"path":"a/b/c/","tags":{"owner":"ana"},"refresh":false}`,
	`{"path":"a/x.txt","tags":{"tier":"warm"},"refresh":false}`,
	`{"path":"e/","description":"empty","refresh":false}`,
	`{"path":"n/m/","tags":{"owner":"bo"},"refresh":false}`,
}

// UseStoredListing puts the listing at location in use for bucket as the
// inventory id, recorded as whole and holding files files, as an import of a
// whole Bucket records it: no sum of lengths, every file unsized.
func UseStoredListing(t *testing.T, store *sqlite.Store, bucket extid.StorageID, location string, id byte, files int64, check CheckInventoryFunc) {
	t.Helper()
	ctx := t.Context()
	binding, err := store.InventoryAttachmentBinding(ctx, bucket)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := check(ctx, binding, location)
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
	if err := PutInventoryInUse(ctx, store, bucket, inventory, handle, now); err != nil {
		t.Fatal(err)
	}
}

// NewStoredRecord opens a record with the S3 Bucket priced of StoredObjects,
// its StoredPaths registered, the listing in use, and its figures counted.
func NewStoredRecord(t *testing.T, open OpenBackend, check CheckInventoryFunc) (*ListerRecord, extid.StorageID) {
	t.Helper()
	record := NewListerRecord(t, open)
	status, answer := record.Serve(http.MethodPost, "/api/v1/storage", `{"slug":"priced","uri":"s3://example-kept","options":{"region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: typed}
	UseStoredListing(t, record.Store, bucket, StoredListing(t, StoredObjects), 1, int64(len(StoredObjects)), check)
	for _, body := range StoredPaths {
		if status, answer := record.Serve(http.MethodPost, "/api/v1/storage/priced/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", body, status, answer)
		}
	}
	CountFigures(t, record)
	return record, bucket
}

// CountFigures triggers inventory analysis on the Bucket priced of record.
func CountFigures(t *testing.T, record *ListerRecord) {
	t.Helper()
	Analyzed(t, record.Serve, "priced", "")
}

// Analyze asks serve for an analysis of the inventory in use of storage, with
// body, and returns the inventory's analysis once it has ended.
func Analyze(t *testing.T, serve func(method, target, body string) (int, map[string]any), storage, body string) map[string]any {
	t.Helper()
	status, answer := serve(http.MethodPost, "/api/v1/storage/"+storage+"/inventories/analyze", body)
	if status != http.StatusOK {
		t.Fatalf("analyzeInventory %s = %d %v", body, status, answer)
	}
	inventory := answer["inventory"].(map[string]any)
	id := inventory["id"].(string)
	var analysis map[string]any
	Poll(t, "the analysis of "+id, func() bool {
		if analysis, _ = inventory["analysis"].(map[string]any); analysis == nil {
			t.Fatalf("the inventory %s has no analysis", id)
		}
		if analysis["status"] != "running" && analysis["status"] != "canceling" {
			return true
		}
		if status, inventory = serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
			t.Fatalf("getInventory of the inventory analyzed = %d %v", status, inventory)
		}
		return false
	})
	return analysis
}

// Analyzed is Analyze of an analysis that must complete, and returns its result.
func Analyzed(t *testing.T, serve func(method, target, body string) (int, map[string]any), storage, body string) map[string]any {
	t.Helper()
	analysis := Analyze(t, serve, storage, body)
	if analysis["status"] != "completed" {
		t.Fatalf("the analysis %s ended as %v, want it completed", body, analysis)
	}
	return analysis["result"].(map[string]any)
}

// LeaveFiguresIncomplete clears the stamp of the stored totals of priced, as a
// new version of its inventory in use does: they are no longer complete, while
// every figure stays stored.
func LeaveFiguresIncomplete(t *testing.T, record *ListerRecord) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec(`UPDATE inventory_selections SET figures_manifest_sha256 = NULL, figures_registration_generation = NULL
WHERE storage_pk = (SELECT storage_pk FROM storages WHERE slug = 'priced')`)
	if err != nil {
		t.Fatal(err)
	}
}
