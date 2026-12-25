// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"net/http"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"

	"github.com/varveio/varve/internal/swathtest"
)

// lowerRecordedIndexLimit lets a recorded dataset opened again under
// limits keep one byte of key indexes, so that its first read past the
// manifest meets the index limit.
func lowerRecordedIndexLimit(limits *settings) {
	limits.recordedIndex = 1
}

// TestRecordedReadsKeepAGiBOfKeyIndexes pins the number that
// api/v1/spec/api/commitInventory-checks.md#what-the-server-reads gives for
// each later read of a listing kept in place. A host's lower one applies.
func TestRecordedReadsKeepAGiBOfKeyIndexes(t *testing.T) {
	for name, test := range map[string]struct {
		limits *settings
		want   int64
	}{
		"no settings":          {nil, 1_073_741_824},
		"a host with none":     {&settings{}, 1_073_741_824},
		"a host with a lower":  {&settings{datasets: seekparquet.Limits{IndexMemory: 1000}}, 1000},
		"a host with a higher": {&settings{datasets: seekparquet.Limits{IndexMemory: 2 << 30}}, 1_073_741_824},
	} {
		t.Run(name, func(t *testing.T) {
			if got := test.limits.recordedReads().Limits.IndexMemory; got != test.want {
				t.Errorf("IndexMemory = %d, want %d", got, test.want)
			}
			if got := (&inventoryBrowser{limits: test.limits}).recordedReads().Limits.IndexMemory; got != test.want {
				t.Errorf("a browser's IndexMemory = %d, want %d", got, test.want)
			}
		})
	}
}

// TestImportWithUseMeetsTheIndexLimit imports a listing that putting in
// use cannot read within the index limit: the import stands, not in use,
// with the use_error index_too_large, and the inventory is answered by
// getInventory and listInventories.
func TestImportWithUseMeetsTheIndexLimit(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")
	lowerRecordedIndexLimit(record.limits)

	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t)})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, answer)
	}
	inventory := answer["inventory"].(map[string]any)
	useError, _ := inventory["use_error"].(map[string]any)
	if inventory["in_use"] != false || useError == nil || useError["details"].(map[string]any)["reason"] != "index_too_large" {
		t.Fatalf("imported inventory = %v, want it not in use with the use_error index_too_large", inventory)
	}

	if status, got := record.Call(t, http.MethodGet, "/api/v1/inventories/"+inventory["id"].(string), ""); status != http.StatusOK {
		t.Errorf("getInventory = %d %v", status, got)
	}
	if page := record.Inventories(t, ""); page["total"] != float64(1) {
		t.Errorf("listInventories total = %v, want 1", page["total"])
	}
}

// TestReadsInUseMeetTheIndexLimit reads an inventory in use, kept in an
// object store, whose key indexes need more than a read keeps: reopened
// through its pins, it reads no part until the path patterns of the
// Bucket scan it, which are refused with the reason index_too_large. A grouped
// query of a Bucket reads its stored totals, and no listing.
func TestReadsInUseMeetTheIndexLimit(t *testing.T) {
	swathtest.ServeS3(t, swathtest.GCSListing(t))
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`); status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("registerPath = %d %v", status, answer)
	}
	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": "s3://datasets/run/"})
	if status != http.StatusCreated || answer["inventory"].(map[string]any)["in_use"] != true {
		t.Fatalf("commitInventory = %d %v, want it in use", status, answer)
	}

	// A backend opened afresh opens the inventory again, within the lower limit.
	composed, backend, closeRecord, err := openComposition(t.Context(), record.home, "test")
	if err != nil {
		t.Fatal(err)
	}
	lowerRecordedIndexLimit(composed.reads.settings())
	t.Cleanup(func() { _ = closeRecord() })
	fresh := wiredRecord{Wired: swathtest.Wired{Handler: apiHandler(backend)}, backend: backend, home: record.home}

	for name, call := range map[string]func() (int, map[string]any){
		"path patterns": func() (int, map[string]any) {
			return fresh.Call(t, http.MethodGet, "/api/v1/storage/fixture-gcs/path-patterns?path=", "")
		},
	} {
		status, answer := call()
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" || details["reason"] != "index_too_large" {
			t.Errorf("%s = %d %v, want INVENTORY_NOT_USABLE with the reason index_too_large", name, status, answer)
		}
	}
}
