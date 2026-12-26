// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// namePages lists path from the inventory in name order, limit entries a
// page, following each page's cursor to the end.
func namePages(t *testing.T, service *explore.Service, id extid.StorageID, path string, limit int) []explore.EntryPage {
	t.Helper()
	var pages []explore.EntryPage
	request := explore.EntriesRequest{Sort: explore.EntrySortName, Limit: limit}
	for {
		page, err := service.ListEntries(t.Context(), id, path, request)
		if err != nil {
			t.Fatalf("page %d of %q = %v", len(pages), path, err)
		}
		pages = append(pages, page)
		if page.NextCursor == nil {
			return pages
		}
		if len(pages) > 1000 {
			t.Fatal("the pages do not end")
		}
		request.Cursor = page.NextCursor
	}
}

// TestBucketNamePagesAreTheLevelInOrder pages through a wide level in name
// order, a few entries at a time, and through each of its prefixes: the
// pages together are the level as one read of it all ordered by name
// gives it, each entry once, with the same kinds and figures, every
// prefix summed. Only the first page has a total, the level's, which it
// counts past itself for a level of a few entries.
func TestBucketNamePagesAreTheLevelInOrder(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))

	for _, path := range []string{"", "p007/", "kept/", "x/", "a/", "e/"} {
		whole, err := harness.Inventories.ListEntries(t.Context(), id, path, explore.EntriesRequest{Sort: explore.EntrySortName, Descending: true, Limit: 1000})
		if err != nil || whole.NextCursor != nil || whole.Total == nil {
			t.Fatalf("whole level %q = %+v, %v", path, whole, err)
		}
		want := slices.Clone(whole.Items)
		slices.Reverse(want)

		for _, limit := range []int{1, 7, 1000} {
			var got []explore.Entry
			pages := namePages(t, harness.Inventories, id, path, limit)
			for index, page := range pages {
				got = append(got, page.Items...)
				if (page.Total != nil) != (index == 0) || index == 0 && *page.Total != *whole.Total {
					t.Errorf("page %d of %d of %q by %d has total %v, want the level's %d on the first page alone", index, len(pages), path, limit, page.Total, *whole.Total)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("pages of %q by %d differ from the whole level:\n got %s\nwant %s", path, limit, entryNames(got), entryNames(want))
			}
		}
	}

	kinds := map[string]explore.EntryKind{}
	for _, entry := range namePages(t, harness.Inventories, id, "", 1000)[0].Items {
		kinds[string(entry.Key)] = entry.Kind
		if (entry.Kind == explore.EntryKindPrefix || entry.Kind == explore.EntryKindObjectAndPrefix) && (entry.Subtree == nil || entry.NotSized) {
			t.Errorf("small prefix %q is not sized", entry.Key)
		}
	}
	for key, kind := range map[string]explore.EntryKind{"marker/": explore.EntryKindObject, "kept/": explore.EntryKindObjectAndPrefix, "p000/": explore.EntryKindPrefix, "o000": explore.EntryKindObject, "x?y": explore.EntryKindObject, "a b/": explore.EntryKindPrefix, "ü/": explore.EntryKindPrefix, "a": explore.EntryKindObject, "a/": explore.EntryKindPrefix, "a-1": explore.EntryKindObject, "a0": explore.EntryKindObject} {
		if kinds[key] != kind {
			t.Errorf("%q is a %q, want %q", key, kinds[key], kind)
		}
	}
}

func entryNames(entries []explore.Entry) string {
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = string(entry.Name)
	}
	return strings.Join(names, " ")
}

// A first page in name order gives the level's total where the level has
// at most 10,000 entries, counting the names past the page, and none for
// a larger level, whose names it does not read on.
func TestBucketNamePageTotalOfALevelOfAFewEntries(t *testing.T) {
	for _, entries := range []int{10_000, 10_001} {
		sizes := make(map[string]int64, entries)
		for index := range entries {
			sizes[fmt.Sprintf("k%05d", index)] = 1
		}
		harness := newBrowseHarness(t)
		id := harness.Bucket(t, "fixture-bucket")
		harness.ImportSwath(t, id, swathtest.KeyListing(t, sizes))

		page, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 100})
		if err != nil || len(page.Items) != 100 || page.NextCursor == nil {
			t.Fatalf("%d entries: first page = %d items, %v", entries, len(page.Items), err)
		}
		if known := entries <= 10_000; (page.Total != nil) != known || known && *page.Total != int64(entries) {
			t.Errorf("%d entries: total %v, want the level's where it has at most 10,000", entries, page.Total)
		}
	}
}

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
