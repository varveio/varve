// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestRemoteBucketImportSizesWaitForAnAnalysis imports a whole Bucket
// listing from an object store, which counts its objects without summing
// their lengths: its result's size_bytes and unsized_files are null, as
// neither is known yet, until an inventory analysis sums them.
func TestRemoteBucketImportSizesWaitForAnAnalysis(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", "")
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	expected := swathtest.LoadExpectation(t, swathtest.S3Objects)
	record := newWiredRecord(t)
	status, created := record.Call(t, http.MethodPost, "/api/v1/storage", `{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "fixture-bucket", "region": "us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	bucket := swathtest.At(created, "storage.id").(string)

	status, imported := record.Importing(t, bucket, map[string]any{"location": "s3://datasets/run/"})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	result := swathtest.At(imported, "inventory.result").(map[string]any)
	if unsized, ok := result["unsized_files"]; result["file_count"] != float64(expected.Rows) || result["size_bytes"] != nil || !ok || unsized != nil {
		t.Errorf("imported result = %v, want %d files, size_bytes and unsized_files null", result, expected.Rows)
	}

	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/analysis", ""); status != http.StatusOK {
		t.Fatalf("analyzeInventory = %d %v", status, answer)
	}
	status, shown := record.Call(t, http.MethodGet, "/api/v1/inventories/"+swathtest.At(imported, "inventory.id").(string), "")
	if status != http.StatusOK {
		t.Fatalf("getInventory = %d %v", status, shown)
	}
	if result := swathtest.At(shown, "result").(map[string]any); result["file_count"] != float64(expected.Rows) || result["size_bytes"] != float64(expected.Bytes) || result["unsized_files"] != float64(0) {
		t.Errorf("analyzed result = %v, want %d files of %d bytes, none unsized", result, expected.Rows, expected.Bytes)
	}
}
