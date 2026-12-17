// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"net/http"
	"testing"
)

// lowerRecordedIndexLimit lets a recorded dataset opened again keep one
// byte of key indexes, so that its first read past the manifest meets the
// index limit.
func lowerRecordedIndexLimit(t *testing.T) {
	t.Helper()
	saved := recordedLimits
	t.Cleanup(func() { recordedLimits = saved })
	recordedLimits.IndexMemory = 1
}

// TestImportWithUseMeetsTheIndexLimit imports a listing that putting in
// use cannot read within the index limit: the import stands, not in use,
// with the use_error index_limit, and the inventory is answered by
// getInventory and listInventories.
func TestImportWithUseMeetsTheIndexLimit(t *testing.T) {
	record := newWiredRecord(t)
	record.addGCSBucket(t, "fixture-gcs")
	lowerRecordedIndexLimit(t)

	status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": gcsListing(t)})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, answer)
	}
	inventory := answer["inventory"].(map[string]any)
	useError, _ := inventory["use_error"].(map[string]any)
	if inventory["in_use"] != false || useError == nil || useError["details"].(map[string]any)["reason"] != "index_limit" {
		t.Fatalf("imported inventory = %v, want it not in use with the use_error index_limit", inventory)
	}

	if status, got := record.call(t, http.MethodGet, "/api/v1/inventories/"+inventory["id"].(string), ""); status != http.StatusOK {
		t.Errorf("getInventory = %d %v", status, got)
	}
	if page := record.inventories(t, ""); page["total"] != float64(1) {
		t.Errorf("listInventories total = %v, want 1", page["total"])
	}
}

// TestReadsInUseMeetTheIndexLimit reads an inventory in use, kept in an
// object store, whose key indexes need more than a read keeps: reopened
// through its pins, it reads no part until a grouped query or the file
// patterns of the Bucket scan it, and each is refused with the reason
// index_limit.
func TestReadsInUseMeetTheIndexLimit(t *testing.T) {
	serveSwathFixture(t, gcsListing(t))
	record := newWiredRecord(t)
	bucket := record.addGCSBucket(t, "fixture-gcs")
	if status, answer := record.call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`); status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("registerPath = %d %v", status, answer)
	}
	status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": "s3://datasets/run/"})
	if status != http.StatusCreated || answer["inventory"].(map[string]any)["in_use"] != true {
		t.Fatalf("importInventory = %d %v, want it in use", status, answer)
	}

	// A backend opened afresh opens the inventory again, within the lower limit.
	lowerRecordedIndexLimit(t)
	backend, closeRecord, err := OpenBackend(t.Context(), record.home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	fresh := wiredRecord{handler: NewAPIHandler(backend), backend: backend, home: record.home}

	for name, call := range map[string]func() (int, map[string]any){
		"grouped query": func() (int, map[string]any) {
			return fresh.call(t, http.MethodPost, "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q]}}`, bucket))
		},
		"file patterns": func() (int, map[string]any) {
			return fresh.call(t, http.MethodGet, "/api/v1/storage/fixture-gcs/layouts?path=", "")
		},
	} {
		status, answer := call()
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" || details["reason"] != "index_limit" {
			t.Errorf("%s = %d %v, want INVENTORY_NOT_USABLE with the reason index_limit", name, status, answer)
		}
	}
}
