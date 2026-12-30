// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/swathsource"
)

// TestBucketNamePageReportsACountingFailure sizes a page whose prefix has
// an object at its own key, and whose count of rows fails at once, long
// before the time to size ends: the page fails with the count's error,
// and is not answered with the prefix unsized as if its time had ended.
func TestBucketNamePageReportsACountingFailure(t *testing.T) {
	source := &listingSource{sizeRows: sizeRowLimit, sizeTime: time.Minute, sizeBatch: sizeBatchRows}
	failure := errors.New("the key pages of a part cannot be read")
	rows := func(context.Context, [][]byte) ([]int64, error) { return nil, failure }
	entries := []listing.Entry{{Key: []byte("s4/"), Kind: listing.KindPrefix}}
	objects := map[string]*listing.Entry{"s4/": {Key: []byte("s4/")}}

	_, _, unsized, err := source.boundedSummaries(t.Context(), t.Context(), nil, rows, explore.BucketChildrenRequest{BoundedSums: true}, entries, objects)
	if !errors.Is(err, failure) {
		t.Errorf("sizing = unsized %v, error %v, want the count's error", unsized, err)
	}
}

// namedLevel is an inventory whose one level has entries, paged by index.
type namedLevel struct {
	swathsource.Inventory
	entries []listing.Entry
}

func (level namedLevel) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	start, _ := strconv.Atoi(request.Token)
	end := min(start+request.Limit, len(level.entries))
	page := listing.Page{Entries: level.entries[start:end]}
	if end < len(level.entries) {
		page.Next = strconv.Itoa(end)
	}
	return page, nil
}

// A level is sortable at each limit and refused one past it. Rows the key
// index does not place leave the entries to bound it, and a count that
// fails for another reason fails the read.
func TestSortableNamesLimits(t *testing.T) {
	level := namedLevel{entries: []listing.Entry{{Key: []byte("a")}, {Key: []byte("b/"), Kind: listing.KindPrefix}, {Key: []byte("c")}}}
	failure := errors.New("the key pages of a part cannot be read")
	for name, test := range map[string]struct {
		rows          int64
		rowsErr       error
		files, sorted int64
		reason        string
		err           error
	}{
		"at both limits":       {rows: 9, files: 9, sorted: 3},
		"a file past":          {rows: 10, files: 9, sorted: 3, reason: sortLimitFiles},
		"an entry past":        {rows: 9, files: 9, sorted: 2, reason: sortLimitEntries},
		"not placed":           {rowsErr: errRowsNotPlaced, files: 1, sorted: 3},
		"not placed, one past": {rowsErr: errRowsNotPlaced, files: 1, sorted: 2, reason: sortLimitEntries},
		"a count that fails":   {rowsErr: failure, files: 9, sorted: 3, err: failure},
	} {
		source := &listingSource{sortEntries: test.sorted, usage: &explore.UsageLimits{Rows: test.files}}
		rows := func(context.Context, [][]byte) ([]int64, error) { return []int64{test.rows}, test.rowsErr }
		pages, err := source.sortableNames(t.Context(), level, rows, explore.BucketChildrenRequest{Limit: 2}, new(explore.BucketChildrenResult))
		var refusal *apierr.Error
		switch {
		case test.err != nil:
			if !errors.Is(err, test.err) {
				t.Errorf("%s: %v, want %v", name, err, test.err)
			}
		case test.reason != "":
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeSortReadLimit || refusal.Details()["reason"] != test.reason {
				t.Errorf("%s: %v, want SORT_READ_LIMIT of %s", name, err, test.reason)
			}
		case err != nil || !reflect.DeepEqual(slices.Concat(pages...), level.entries):
			t.Errorf("%s: %v, %v, want every entry", name, pages, err)
		}
	}
}
