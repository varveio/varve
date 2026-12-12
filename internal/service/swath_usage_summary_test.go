// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// countedSummaries counts the Summarize calls of an inventory.
type countedSummaries struct {
	swathsource.Inventory
	calls *int
}

func (inventory countedSummaries) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	*inventory.calls++
	return inventory.Inventory.Summarize(ctx, targets, options)
}

// A Bucket inventory's summary from Summarize is its scan's, field for
// field, over the S3 and GCS fixtures: at the root and each folder of it,
// with registrations at, under, above and beside each, and class minimums.
// The fixtures' one object of 0 bytes, the folder marker "a/", is counted
// at the root by a second Summarize, which reads the keys of the child
// that holds it, and in "a/", where it is the scope's own object, from
// the first.
func TestInventorySummaryMatchesItsScan(t *testing.T) {
	for _, fixture := range []string{s3Fixture, gcsFixture} {
		dataset, err := reader.OpenDir(t.Context(), swathFixture(t, fixture), seekparquet.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = dataset.Close() })
		inventory, err := swathsource.OpenInventory(dataset)
		if err != nil {
			t.Fatal(err)
		}
		root, err := inventory.Page(t.Context(), listing.PageRequest{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		scopes := []string{""}
		var registrations []usage.Registration
		for _, entry := range root.Entries {
			if entry.Kind == listing.KindPrefix {
				scopes = append(scopes, string(entry.Key))
			}
			registrations = append(registrations, usage.Registration{Path: string(entry.Key), Description: "top"})
		}
		registrations = append(registrations, usage.Registration{Path: ""}, usage.Registration{Path: "deep/one/"}, usage.Registration{Path: "deep/one/two/file.txt"},
			usage.Registration{Path: "bad\x00key"}, usage.Registration{Path: "deep/\x00/"})
		minimums := map[string]int64{"STANDARD_IA": 128 << 10, "GLACIER": 40 << 10, "STANDARD": 0, "": 7}
		for _, scope := range scopes {
			for _, request := range []usage.Request{
				{Scope: scope, TopChildren: math.MaxInt, ChildDepth: 1, ClassMinimums: minimums, Registrations: registrations},
				{Scope: scope, Ranking: usage.RankByObjects},
			} {
				name := fmt.Sprintf("%s %q", fixture, scope)
				scanned, err := usage.Compute(t.Context(), usage.Run{Objects: usage.Walked(inventory)}, request)
				if err != nil {
					t.Fatalf("%s: scan: %v", name, err)
				}
				calls := 0
				run := usage.Run{Objects: usage.Walked(inventory), Summaries: countedSummaries{inventory, &calls}}
				got, err := usage.Compute(t.Context(), run, request)
				if err != nil {
					t.Fatalf("%s: summary: %v", name, err)
				}
				want := 1
				if scope == "" {
					want = 2
				}
				if calls != want {
					t.Fatalf("%s: %d Summarize calls, want %d", name, calls, want)
				}
				if !reflect.DeepEqual(got, scanned) {
					t.Fatalf("%s:\nsummary %+v\nscanned %+v", name, got, scanned)
				}
				markers := int64(0)
				if scope == "" || scope == "a/" {
					markers = 1
				}
				if got.TotalMarkers != markers {
					t.Fatalf("%s: %d folder markers, want %d", name, got.TotalMarkers, markers)
				}
			}
		}
	}
}

// A Bucket's usage report from its attached inventory is counted by
// Summarize, its folder marker included, and a panel's is scanned.
func TestBucketUsageSummarizesItsInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	calls := 0
	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return countedSummaries{inventory, &calls}, err
	}

	summary, err := harness.inventories.Summarize(t.Context(), id, "", storage.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || summary.Subtree.Files != 1109 || summary.Subtree.SizeBytes != 606685 || summary.FolderMarkers != 1 {
		t.Fatalf("%d Summarize calls, subtree %+v, %d folder markers; want 2, the second for the marker a/, and the fixture's 1109 objects, 606685 bytes and one marker", calls, summary.Subtree, summary.FolderMarkers)
	}

	calls = 0
	if _, err := harness.inventories.Summarize(t.Context(), id, "", storage.UsageQuery{Depth: 1, Parts: usage.PartSizes}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("a report with a panel made %d Summarize calls, want a scan", calls)
	}
}
