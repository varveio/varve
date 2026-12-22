// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// childObjects walks one object in each of children folders, and below
// each, at a depth above 1, one in each of grandchildren folders, in key
// order, in batches of 1,000.
func childObjects(children, grandchildren int) Walker {
	return walkFunc(func(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
		class, size := new("STANDARD"), int64(1000)
		modified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		batch := make([]listing.Entry, 0, 1000)
		send := func(key []byte, last bool) error {
			batch = append(batch, listing.Entry{Key: key, Kind: listing.KindObject, Size: &size, LastModified: &modified, StorageClass: class})
			if len(batch) < cap(batch) && !last {
				return nil
			}
			err := emit(listing.WalkBatch{Entries: batch})
			batch = make([]listing.Entry, 0, 1000)
			return err
		}
		var entries int64
		for child := range children {
			for grandchild := range max(grandchildren, 1) {
				key := fmt.Appendf(nil, "c%08d/x.dat", child)
				if grandchildren > 0 {
					key = fmt.Appendf(nil, "c%08d/g%04d/x.dat", child, grandchild)
				}
				entries++
				if err := send(key, child == children-1 && grandchild == max(grandchildren, 1)-1); err != nil {
					return listing.WalkSummary{}, err
				}
			}
		}
		return listing.WalkSummary{Entries: entries}, nil
	})
}

// A read holds the figures of at most Request.FolderLimit folders: the
// child folders, and the folders under them that a deeper tree or the
// largest view keeps, but not those an inspection alone looks at, which
// it caps itself. Within the limit the answer is whole.
func TestComputeBoundsTheFoldersItHolds(t *testing.T) {
	for _, test := range []struct {
		name                 string
		children, grandchild int
		request              Request
		refused              bool
	}{
		{"children within", 300, 0, Request{ChildDepth: 1, TopChildren: math.MaxInt, FolderLimit: 400}, false},
		{"children past", 500, 0, Request{ChildDepth: 1, TopChildren: math.MaxInt, FolderLimit: 400}, true},
		{"the first ten of children past", 500, 0, Request{ChildDepth: 1, FolderLimit: 400}, true},
		{"a deeper tree past", 20, 30, Request{ChildDepth: 2, FolderLimit: 400}, true},
		{"the largest view past", 20, 30, Request{Largest: true, FolderLimit: 400}, true},
		{"an inspection of folders under the children", 20, 30, Request{ChildDepth: 1, Parts: PartInspection, FolderLimit: 400}, false},
		{"no limit", 500, 0, Request{ChildDepth: 1, TopChildren: math.MaxInt}, false},
		{"the totals alone of children past", 500, 0, Request{TotalsOnly: true, FolderLimit: 400}, false},
		{"the totals alone of a deeper tree past", 20, 30, Request{TotalsOnly: true, FolderLimit: 400}, false},
	} {
		result, err := Compute(t.Context(), Run{Objects: Walked(childObjects(test.children, test.grandchild)), ID: "run", PublishedAt: published}, test.request)
		switch {
		case test.refused && !errors.Is(err, ErrFolderLimit):
			t.Errorf("%s: %d children, %v; want ErrFolderLimit", test.name, len(result.Children), err)
		case !test.refused && err != nil:
			t.Errorf("%s: %v", test.name, err)
		case !test.refused && test.request.TopChildren == math.MaxInt && len(result.Children) != test.children:
			t.Errorf("%s: %d children, want %d", test.name, len(result.Children), test.children)
		}
	}
}

// keyedObjects walks one object at each of keys, of the size it names,
// in key order, in batches of size.
func keyedObjects(keys map[string]int64, size int) Walker {
	return walkFunc(func(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
		modified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var batch []listing.Entry
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			class := new("STANDARD")
			if strings.HasPrefix(key, "a") {
				class = new("GLACIER")
			}
			batch = append(batch, listing.Entry{Key: []byte(key), Kind: listing.KindObject, Size: new(keys[key]), LastModified: &modified, StorageClass: class})
			if len(batch) == size {
				if err := emit(listing.WalkBatch{Entries: batch}); err != nil {
					return listing.WalkSummary{}, err
				}
				batch = nil
			}
		}
		if len(batch) > 0 {
			if err := emit(listing.WalkBatch{Entries: batch}); err != nil {
				return listing.WalkSummary{}, err
			}
		}
		return listing.WalkSummary{Entries: int64(len(keys))}, nil
	})
}

// A read of a Bucket scope's totals alone holds no folder, and counts
// among its direct objects, as a read of its child folders does, each
// child folder that holds nothing but an object at its own key
// (Folder.SoleObject), wherever the batches of the walk divide its keys,
// with a filter as without.
func TestTheTotalsAloneCountFoldersOfTheirOwnKeyAsDirect(t *testing.T) {
	keys := map[string]int64{
		"a/": 0, "b/": 0, "b/x": 10, "c/": 3, "c/d/": 0, "d": 4, "e/f/": 0,
		"e0": 1, "g/": 0, "g/h/": 0, "g/h/i": 7, "k/": 20, "k/l": 30,
		"m/": 0, "m//": 0, "n/": 0, "n/o": 50, "n/p": 60, "z/": 9,
	}
	small := &Range[int64]{LT: new(int64(10))}
	for _, filter := range []Filter{{}, {FileSize: small}} {
		for size := 1; size <= 6; size++ {
			children, err := Compute(t.Context(), Run{Objects: Walked(keyedObjects(keys, size)), ID: "run", PublishedAt: published}, Request{ChildDepth: 1, TopChildren: math.MaxInt, Filter: filter, FolderLimit: 1})
			if !errors.Is(err, ErrFolderLimit) {
				t.Fatalf("children past a limit of 1: %v", err)
			}
			children, err = Compute(t.Context(), Run{Objects: Walked(keyedObjects(keys, size)), ID: "run", PublishedAt: published}, Request{ChildDepth: 1, TopChildren: math.MaxInt, Filter: filter})
			if err != nil {
				t.Fatal(err)
			}
			totals, err := Compute(t.Context(), Run{Objects: Walked(keyedObjects(keys, size)), ID: "run", PublishedAt: published}, Request{TotalsOnly: true, Filter: filter, FolderLimit: 1})
			if err != nil {
				t.Fatalf("filter %v, batches of %d: the totals alone past a limit of 1: %v", filter.FileSize != nil, size, err)
			}
			want, wantClasses := BucketDirect(children.Direct, children.Children), children.DirectClasses
			for _, folder := range children.Children {
				if folder.SoleObject() {
					wantClasses = append(wantClasses, folder.Classes...)
				}
			}
			if got := BucketDirect(totals.Direct, totals.Children); got != want || len(totals.Children) != 0 {
				t.Errorf("filter %v, batches of %d: direct %+v and %d children, want %+v and none", filter.FileSize != nil, size, got, len(totals.Children), want)
			}
			if got := classTotals(totals.DirectClasses); got != classTotals(wantClasses) {
				t.Errorf("filter %v, batches of %d: direct classes %v, want %v", filter.FileSize != nil, size, got, classTotals(wantClasses))
			}
		}
	}
}

// classTotals is groups added up by class.
func classTotals(groups []ClassGroup) string {
	totals := map[string]ClassGroup{}
	for _, group := range groups {
		total := totals[group.Label]
		total.Objects += group.Objects
		total.Bytes += group.Bytes
		total.Billable += group.Billable
		totals[group.Label] = total
	}
	return fmt.Sprint(totals)
}

// BenchmarkUsageChildren measures the memory a read of a level of child
// folders, one object in each, takes: the heap the process took, and what
// the answer keeps, by folder. Run each case in a process of its own
// (-bench 'UsageChildren/children=1000000/all=true' -benchtime 1x): the
// heap a process took does not shrink. The heap is a part of the memory
// of the process that Request.FolderLimit is chosen by
// (explore.UsageFolderLimit).
func BenchmarkUsageChildren(b *testing.B) {
	for _, children := range []int{100_000, 1_000_000} {
		for _, all := range []bool{false, true} {
			b.Run(fmt.Sprintf("children=%d/all=%t", children, all), func(b *testing.B) {
				top := 0
				if all {
					top = math.MaxInt
				}
				for range b.N {
					runtime.GC()
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					result, err := Compute(b.Context(), Run{Objects: Walked(childObjects(children, 0)), ID: "run", PublishedAt: published}, Request{ChildDepth: 1, TopChildren: top})
					if err != nil {
						b.Fatal(err)
					}
					runtime.ReadMemStats(&after)
					runtime.GC()
					var kept runtime.MemStats
					runtime.ReadMemStats(&kept)
					b.ReportMetric(float64(after.HeapSys)/float64(children), "heap-B/child")
					b.ReportMetric(float64(kept.HeapAlloc-before.HeapAlloc)/float64(children), "kept-B/child")
					runtime.KeepAlive(result)
				}
			})
		}
	}
}
