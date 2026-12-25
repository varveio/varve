// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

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
	handle, err := listingread.CheckInventoryForTest(ctx, binding, location)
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
	if err := swathtest.PutInventoryInUse(ctx, store, bucket, inventory, handle, now); err != nil {
		t.Fatal(err)
	}
}

// storedRecord is a record with the S3 Bucket priced of storedObjects,
// its paths registered, the listing in use, and its figures counted.
func storedRecord(t *testing.T) (*listerRecord, extid.StorageID) {
	t.Helper()
	record := newListerRecord(t)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","uri":"s3://example-kept","options":{"region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: typed}
	useStoredListing(t, record.store, bucket, swathtest.StoredListing(t, swathtest.StoredObjects), 1, int64(len(swathtest.StoredObjects)))
	for _, body := range swathtest.StoredPaths {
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

// getPathPatterns refuses a folder that is not registered, under which the
// record counts more files than it reads, before opening the listing, so
// before reading any row of it (entries_read 0), by the count the stored
// totals of the nearest registered path above it give it as one of its
// child folders. The root and a registered path answer from the patterns
// the count stored beside their profiles instead.
func TestPathPatternsRefuseByTheRecordedCountBeforeReading(t *testing.T) {
	record, _ := storedRecord(t)
	record.limits.SetSummaryRows(1)

	// The root and a registered path answer from the patterns the count
	// stored, with no read, whatever their files.
	for _, path := range []string{"", "a/"} {
		if status, answer := record.serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, ""); status != http.StatusOK || answer["estimate"] != nil {
			t.Errorf("path patterns of %q = %d %v, want the stored, counted patterns", path, status, answer)
		}
	}
	for path, files := range map[string]float64{"a/y/": 2} {
		status, answer := record.serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, "")
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusUnprocessableEntity || failure["code"] != "PATH_PATTERNS_READ_LIMIT" ||
			details["entries_read"] != float64(0) || details["file_count"] != files {
			t.Errorf("path patterns of %q = %d %v, want PATH_PATTERNS_READ_LIMIT before reading, with file_count %v", path, status, answer, files)
		}
	}
}
