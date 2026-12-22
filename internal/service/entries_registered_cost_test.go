// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// A page of a Bucket level in name order gives a registered child folder
// its estimated cost, as a sum of it does: from the profile of a counted
// level, which names it, and otherwise from a sum of it, which is cheap
// here, beside the totals its registration was measured with.
func TestARegisteredFolderOnAPageHasItsCost(t *testing.T) {
	counted, _ := storedRecord(t)
	for name, record := range map[string]*listerRecord{"counted": counted, "uncounted": uncountedRecord(t, int64(len(swathtest.StoredObjects)))} {
		status, page := record.serve("GET", "/api/v1/storage/priced/entries?path=", "")
		if status != http.StatusOK {
			t.Fatalf("%s: listEntries = %d %v", name, status, page)
		}
		found := false
		for _, item := range page["items"].([]any) {
			entry := item.(map[string]any)
			if entry["path"] != "a/" {
				continue
			}
			found = true
			cost, _ := entry["estimated_storage_cost"].(map[string]any)
			subtree, _ := entry["subtree"].(map[string]any)
			if cost == nil || cost["monthly_usd"] == nil || subtree["file_count"] != float64(8) {
				t.Errorf("%s: a/ = %v, want its 8 files and their estimated cost", name, entry)
			}
		}
		if !found {
			t.Fatalf("%s: no a/ on %v", name, page)
		}
	}
}
