// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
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
// once, and reads nothing for the pages after the first.
func TestSortedPagesReadTheLevelOnce(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	pages, summed, reset := countReads(harness, nil)

	request := explore.EntriesRequest{Sort: explore.EntrySortSize, Descending: true, Limit: 5}
	first, err := harness.Inventories.ListEntries(t.Context(), id, "", request)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	want := (int(*first.Total) + 199) / 200
	if *pages != want || len(*summed) < 120 || len(slices.Compact(slices.Sorted(slices.Values(*summed)))) != len(*summed) {
		t.Fatalf("a level of %d entries read in %d pages and %d sums of %q, want %d pages and each prefix once", *first.Total, *pages, len(*summed), *summed, want)
	}
	reset()
	request.Cursor = first.NextCursor
	if _, err := harness.Inventories.ListEntries(t.Context(), id, "", request); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortModified, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if *pages != 0 || len(*summed) != 0 {
		t.Errorf("the next page and another order read %d pages and summed %q, want none", *pages, *summed)
	}
}

// A level too large to sort is refused before any prefix is summed.
func TestSortRefusalSumsNothing(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.KeyListing(t, swathtest.WideLevel()))
	listingread.SetSortEntriesForTest(harness.Source, 3)
	_, summed, _ := countReads(harness, nil)
	_, err := harness.Inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortSize, Limit: 5})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeSortReadLimit || len(*summed) != 0 {
		t.Errorf("sort = %v having summed %q, want SORT_READ_LIMIT and no sum", err, *summed)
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

// Every order of a level, joined over pages of two, is the order of the
// level's entries by name sorted here, with the record's totals and, once
// they are not complete, with the inventory's sums.
func TestSortedPagesOrderTheLevel(t *testing.T) {
	record, bucket := storedRecord(t)
	source := listingread.New(record.Store, listingread.Options{})
	t.Cleanup(func() { _ = source.Close() })
	service := teststorage.NewExplore(record.Store, explore.Readers{Buckets: source, Usages: source}, nil)
	_, summed, reset := countReads(browseHarness{Source: source}, nil)

	size := func(entry explore.Entry) (int64, bool) {
		value := entry.Exact
		if entry.Kind != explore.EntryKindObject {
			return *entry.Subtree.SizeBytes, true
		}
		return *value.SizeBytes, true
	}
	modified := func(entry explore.Entry) (int64, bool) {
		at := (*time.Time)(nil)
		if entry.Kind == explore.EntryKindObject {
			at = entry.Exact.ModifiedAt
		} else {
			at = entry.Subtree.ModifiedAt
		}
		return at.UnixNano(), true
	}
	files := func(entry explore.Entry) (int64, bool) {
		if entry.Kind == explore.EntryKindObject {
			return 1, true
		}
		return entry.Subtree.Files, true
	}
	registered := func(entry explore.Entry) (int64, bool) {
		if entry.Registration == nil {
			return 0, false
		}
		return entry.Registration.RegisteredAt.UnixNano(), true
	}
	orders := map[explore.EntrySort]func(explore.Entry) (int64, bool){
		explore.EntrySortSize: size, explore.EntrySortFileSize: size, explore.EntrySortModified: modified,
		explore.EntrySortFiles: files, explore.EntrySortRegistered: registered,
	}

	for _, state := range []string{"stored totals", "sums"} {
		for _, path := range []string{"", "a/", "a/b/", "n/"} {
			byName, err := service.ListEntries(t.Context(), bucket, path, explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			reset()
			for field, value := range orders {
				for _, descending := range []bool{false, true} {
					want := slices.Clone(byName.Items)
					slices.SortFunc(want, func(left, right explore.Entry) int {
						leftValue, leftHas := value(left)
						rightValue, rightHas := value(right)
						order := cmp.Compare(leftValue, rightValue)
						if descending {
							order = -order
						}
						switch {
						case leftHas != rightHas && leftHas:
							order = -1
						case leftHas != rightHas:
							order = 1
						}
						return cmp.Or(order, bytes.Compare(left.Name, right.Name))
					})
					var got []explore.Entry
					request := explore.EntriesRequest{Sort: field, Descending: descending, Limit: 2}
					for {
						page, err := service.ListEntries(t.Context(), bucket, path, request)
						if err != nil {
							t.Fatal(err)
						}
						got = append(got, page.Items...)
						if request.Cursor = page.NextCursor; page.NextCursor == nil {
							break
						}
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("%q by %s (descending %t) from %s:\n got %+v\nwant %+v", path, field, descending, state, got, want)
					}
				}
			}
			// The lone marker m/ is no child folder of the root's totals.
			if path == "" && state == "stored totals" && !reflect.DeepEqual(*summed, []string{"m/"}) {
				t.Errorf("the root in every order summed %q, want m/ alone, once", *summed)
			}
		}
		swathtest.LeaveFiguresIncomplete(t, record.ListerRecord)
	}
}
