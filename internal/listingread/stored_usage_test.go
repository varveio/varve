// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
)

// storedRecord is a record with the S3 Bucket priced of storedObjects,
// its paths registered, the listing in use, and its figures counted.
func storedRecord(t *testing.T) (*listerRecord, extid.StorageID) {
	t.Helper()
	var limits listingread.TestLimits
	record, bucket := swathtest.NewStoredRecord(t, openBackendWithLimits(&limits), listingread.CheckInventoryForTest)
	return &listerRecord{ListerRecord: record, limits: limits}, bucket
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
		if status, answer := record.Serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, ""); status != http.StatusOK || answer["estimate"] != nil {
			t.Errorf("path patterns of %q = %d %v, want the stored, counted patterns", path, status, answer)
		}
	}
	for path, files := range map[string]float64{"a/y/": 2} {
		status, answer := record.Serve("GET", "/api/v1/storage/priced/path-patterns?path="+path, "")
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusUnprocessableEntity || failure["code"] != "PATH_PATTERNS_READ_LIMIT" ||
			details["entries_read"] != float64(0) || details["file_count"] != files {
			t.Errorf("path patterns of %q = %d %v, want PATH_PATTERNS_READ_LIMIT before reading, with file_count %v", path, status, answer, files)
		}
	}
}
