// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// The level read whole for a sort has the rows of its pages joined, whatever
// the size of either, with or without the split by class.
func TestSortableLevelIsItsPagesJoined(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	bucket, err := harness.Store.GetBucketByID(t.Context(), id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	handle, found, err := harness.Store.GetInventoryHandle(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("handle = %t, %v", found, err)
	}
	for _, scope := range []string{"", "marker/", "kept/", "e/", "p002/"} {
		for _, limit := range []int{3, 200} {
			request := explore.BucketChildrenRequest{ID: id, Scope: scope, Limit: limit, Handle: &handle, RawKeys: true, Classes: &explore.ClassSplit{SizeBounds: []int64{8}}}
			level, err := harness.Source.ListSortableLevel(t.Context(), bucket, request)
			if err != nil {
				t.Fatalf("%q: %v", scope, err)
			}
			joined := []explore.BucketChild{}
			for {
				page, err := harness.Source.ListBucketChildren(t.Context(), bucket, request)
				if err != nil {
					t.Fatalf("%q: %v", scope, err)
				}
				joined = append(joined, page.Items...)
				if level.UnreadEntries != page.UnreadEntries || level.Incomplete != page.Incomplete || level.Source != page.Source || !level.ObservedAt.Equal(page.ObservedAt) {
					t.Fatalf("%q: level %+v differs from its page %+v", scope, level, page)
				}
				if request.Cursor = page.NextCursor; page.NextCursor == nil {
					break
				}
			}
			if !reflect.DeepEqual(level.Items, joined) {
				t.Errorf("%q by %d: level\n%+v\nwant its pages\n%+v", scope, limit, level.Items, joined)
			}
		}
	}
	if _, err := harness.Source.ListSortableLevel(t.Context(), bucket, explore.BucketChildrenRequest{ID: id, Scope: "none/", Limit: 3, Handle: &handle}); !errors.Is(err, explore.ErrNotInInventory) {
		t.Errorf("a level that is not there = %v, want ErrNotInInventory", err)
	}
}

// A walk of a level in another order reads its names once, sums each prefix
// once, and reads nothing for the pages after the first. The level's
// names take more than one page.
func TestSortedPagesReadTheLevelOnce(t *testing.T) {
	keys := map[string]int64{"file": 1}
	var prefixes []string
	for index := range 250 {
		prefix := fmt.Sprintf("p%03d/", index)
		prefixes = append(prefixes, prefix)
		keys[prefix+"o"] = int64(index)
	}
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, keys))
	pages, summed, reset := countReads(harness, nil)

	request := explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 5}
	first, err := harness.Inventories.ListEntries(t.Context(), id, "", request)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if got := slices.Sorted(slices.Values(*summed)); *pages != 2 || !slices.Equal(got, prefixes) {
		t.Fatalf("a level of 251 entries read in %d pages, having summed %q; want 2 pages and each prefix once", *pages, got)
	}
	reset()
	request.Cursor = first.NextCursor
	next, err := harness.Inventories.ListEntries(t.Context(), id, "", request)
	if err != nil || string(next.Items[0].Key) != "p244/" {
		t.Fatalf("next page = %+v, %v; want it from p244/", next, err)
	}
	if _, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortModified, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if *pages != 0 || len(*summed) != 0 {
		t.Errorf("the next page and another order read %d pages and summed %q, want none", *pages, *summed)
	}
}

// A level whose listing is gone after its names were read is refused by the
// sums' own check of it, with no part of its rows.
func TestSortableLevelChecksItsListingAgain(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	location := swathtest.KeyListing(t, map[string]int64{"a/x": 1, "b": 2})
	harness.ImportSwath(t, id, location)
	bucket, err := harness.Store.GetBucketByID(t.Context(), id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	handle, _, err := harness.Store.GetInventoryHandle(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	level, err := harness.Source.ListSortableLevel(t.Context(), bucket, explore.BucketChildrenRequest{ID: id, Limit: 10, Handle: &handle, Stored: func(context.Context, []string) (map[string]int64, error) {
		return nil, os.Remove(filepath.Join(location, seekparquet.ManifestName))
	}})
	if err == nil || len(level.Items) != 0 {
		t.Errorf("a level whose manifest is gone = %+v, %v, want an error", level, err)
	}
}

// A level in any order, joined over pages of two, is the same from the
// record's totals as from the inventory's sums.
func TestSortedPagesFromStoredTotalsAreThoseSummed(t *testing.T) {
	record, bucket := storedRecord(t)
	source := listingread.New(record.Store, listingread.Options{})
	t.Cleanup(func() { _ = source.Close() })
	service := teststorage.NewExplore(record.Store, explore.Readers{Buckets: source, Usages: source}, nil)
	_, summed, _ := countReads(browseHarness{Source: source}, nil)

	read := func(paths ...string) map[string][]explore.Entry {
		orders := map[string][]explore.Entry{}
		for _, path := range paths {
			for _, field := range []explore.EntrySort{explore.EntrySortSize, explore.EntrySortFileSize, explore.EntrySortModified, explore.EntrySortFiles, explore.EntrySortRegistered} {
				for _, descending := range []bool{false, true} {
					var entries []explore.Entry
					request := explore.EntriesRequest{Sort: field, Descending: descending, Limit: 2}
					for {
						page, err := service.ListEntries(t.Context(), bucket, path, request)
						if err != nil {
							t.Fatal(err)
						}
						entries = append(entries, page.Items...)
						if request.Cursor = page.NextCursor; page.NextCursor == nil {
							break
						}
					}
					orders[fmt.Sprintf("%q by %s, descending %t", path, field, descending)] = entries
				}
			}
		}
		return orders
	}
	stored := read("")
	// The lone marker m/ is no child folder of the root's totals.
	if !slices.Equal(*summed, []string{"m/"}) {
		t.Errorf("the root in every order summed %q, want m/ alone, once", *summed)
	}
	paths := []string{"a/", "a/b/", "n/"}
	maps.Copy(stored, read(paths...))
	swathtest.LeaveFiguresIncomplete(t, record.ListerRecord)
	for order, want := range read(append(paths, "")...) {
		if !reflect.DeepEqual(stored[order], want) {
			t.Errorf("%s: from stored totals\n%+v\nwant as summed\n%+v", order, stored[order], want)
		}
	}
}
