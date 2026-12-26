// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// uncountedRecord is storedRecord with no inventory analysis, its inventory
// recorded as holding files files: an upgraded record whose Bucket the
// previous release read whole, which no count has given stored totals.
func uncountedRecord(t *testing.T, files int64) *listerRecord {
	t.Helper()
	return uncountedRecordWithLimits(t, files, ReadLimits{})
}

func uncountedRecordWithLimits(t *testing.T, files int64, limits ReadLimits) *listerRecord {
	t.Helper()
	record := newListerRecordWithLimits(t, limits)
	status, answer := record.serve("POST", "/api/v1/storage", `{"slug":"priced","uri": "s3://example-kept", "options": {"region":"us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	useStoredListing(t, record.store, extid.StorageID{ID: typed}, swathtest.StoredListing(t, swathtest.StoredObjects), 1, files)
	for _, body := range swathtest.StoredPaths {
		if status, answer := record.serve("POST", "/api/v1/storage/priced/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", body, status, answer)
		}
	}
	return record
}

// The usage reports of a Bucket whose inventory the record counts at more
// files than a request reads, and of which no inventory analysis stored
// totals, are read from the listing where the read of each path is
// small: the plain report, depth 0 as show's cost reads it, a deeper tree,
// a filter and the largest view, of the root and of a registered folder;
// and a path the listing does not have is no such path, not a large one.
func TestUsageOfAnUncountedLargeBucketReadsWhatEachPathHolds(t *testing.T) {
	record := uncountedRecord(t, 5_000_000)

	for _, path := range []string{"", "a/"} {
		for _, query := range []string{"", "depth=0", "depth=2", "query=" + url.QueryEscape("ext:json"), "view=largest&depth=0"} {
			status, answer := usageOf(t, record, path, query)
			if status != http.StatusOK {
				t.Errorf("usage of %q with %q = %d %v, want it read", path, query, status, answer)
			}
		}
	}
	if status, answer := usageOf(t, record, "nope/", "depth=1"); status != http.StatusOK || answer["kind"] != nil || answer["coverage"] != "full" {
		t.Errorf("usage of nope/ = %d %v, want no such path in a full listing", status, answer)
	}
	status, answer := usageOf(t, record, "a/", "depth=1")
	if subtree, _ := answer["subtree"].(map[string]any); status != http.StatusOK || subtree["file_count"] != float64(8) {
		t.Errorf("usage of a/ = %d %v, want its 8 objects", status, answer)
	}
}

// A counted Bucket whose root and registered folders hold more files than
// an inventory analysis registers folders by (storage.ScanFileLimit) has
// every request its stored totals cannot answer read from the listing,
// where that read is within explore.UsageReadLimit: a deeper tree, a
// filter, a tag, the largest view and an order the stored list of folders
// does not give.
func TestUsageTheStoredFiguresCannotAnswerIsRead(t *testing.T) {
	record, _ := storedRecordWithLimits(t, ReadLimits{ScanFileLimit: new(int64(2))})

	for _, path := range []string{"", "a/"} {
		for _, query := range []string{"depth=2", "query=" + url.QueryEscape("ext:json"), "query=" + url.QueryEscape(`tier:"cold"`), "view=largest&depth=0", "depth=1&sort=name"} {
			if status, answer := usageOf(t, record, path, query); status != http.StatusOK {
				t.Errorf("usage of %q with %q = %d %v, want it read", path, query, status, answer)
			}
		}
	}
	status, answer := usageOf(t, record, "a/", "depth=2")
	children, _ := answer["children"].([]any)
	if status != http.StatusOK || len(children) != 2 || len(children[1].(map[string]any)["children"].([]any)) != 1 {
		t.Errorf("a/ at depth 2 = %d %v, want y/ and b/, and c/ under b/", status, answer)
	}
}

// A read of more rows than explore.UsageReadLimit, as the inventory's key
// index counts them, is refused with that count, and with what answers
// it: an inventory analysis where no stored totals are counted, whatever
// the request; a smaller path of the same Bucket is read.
func TestUsageOfMoreThanAReadIsRefusedWithItsCount(t *testing.T) {
	record := uncountedRecordWithLimits(t, int64(len(swathtest.StoredObjects)), ReadLimits{
		Usage: &explore.UsageLimits{Rows: 5, Folders: explore.UsageFolderLimit},
	})

	for _, refused := range []struct {
		path, query, reason string
		files               float64
	}{
		{"", "depth=1", "not_analyzed", 13},
		{"a/", "depth=0", "not_analyzed", 8},
		{"a/", "query=" + url.QueryEscape("ext:json"), "not_analyzed", 8},
	} {
		status, answer := usageOf(t, record, refused.path, refused.query)
		details, _ := answer["error"].(map[string]any)["details"].(map[string]any)
		if status != http.StatusUnprocessableEntity || details["reason"] != refused.reason || details["file_count"] != refused.files ||
			details["file_count_exact"] != true || details["limit_files"] != float64(5) {
			t.Errorf("usage of %q with %q = %d %v, want USAGE_READ_LIMIT %s of %v files", refused.path, refused.query, status, answer, refused.reason, refused.files)
		}
	}
	for _, path := range []string{"a/y/", "a/b/", "q/"} {
		if status, answer := usageOf(t, record, path, "depth=2"); status != http.StatusOK {
			t.Errorf("usage of %q = %d %v, want it read", path, status, answer)
		}
	}
}

func TestOpenBackendWithLimitsRejectsNegativeScanLimit(t *testing.T) {
	home := Home(t.TempDir())
	negative := int64(-1)
	limits := ReadLimits{ScanFileLimit: &negative}

	if _, closeBackend, err := OpenBackendWithLimits(t.Context(), home, "test", limits); err == nil {
		_ = closeBackend()
		t.Fatal("OpenBackendWithLimits(-1) succeeded, want error")
	}
	if _, err := os.Stat(home.DatabasePath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("OpenBackendWithLimits(-1) created database: stat = %v", err)
	}
	if _, closeBackend, err := OpenReadBackendWithLimits(t.Context(), home, "test", limits); err == nil {
		_ = closeBackend()
		t.Fatal("OpenReadBackendWithLimits(-1) succeeded, want error")
	}
}
