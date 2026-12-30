// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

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
	"github.com/varveio/varve/internal/swathtest"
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

// A Bucket's opened inventory gives its usage report the rows under a
// prefix and the sums of Summarize, over the same dataset: with no least
// rows for each target, the fixture's report comes from one Summarize and
// one more for its folder marker.
func TestUsageListingSummarizesItsDataset(t *testing.T) {
	handle := fixtureHandle(t, swathtest.Dataset(t, swathtest.S3Objects))
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })
	calls := 0
	source.openInventory = func(listing *swathListing) (swathsource.Inventory, error) {
		inventory, err := listing.inventory()
		return countedSummaries{inventory, &calls}, err
	}
	opened, err := source.openUsageListing(t.Context(), bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), testBucketStorageID(), handle, usage.Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.close()

	rows, err := opened.run.Summaries.Rows(t.Context(), nil)
	if err != nil || rows != 1109 || calls != 0 {
		t.Fatalf("%d rows after %d Summarize calls, %v; want the fixture's 1109 objects and none", rows, calls, err)
	}
	opened.run.SummaryTargetRows = 0
	got, err := usage.Compute(t.Context(), opened.run, usage.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || got.Total.Objects != 1109 || got.Total.Bytes != 606685 || got.TotalMarkers != 1 {
		t.Fatalf("%d Summarize calls, total %+v, %d folder markers; want 2, 1109 objects, 606685 bytes and one marker", calls, got.Total, got.TotalMarkers)
	}
}

// A listing of one prefix counts a report at or below it by key prefix, and
// scans for one above or beside it: field for field the same report, with
// registrations above, at, below and beside the scope, and one whose exact
// key is only a stem of it.
func TestPrefixListingSummaryMatchesItsScan(t *testing.T) {
	keys := map[string]int64{
		"lab/a/": 0, "lab/a/top": 3, "lab/a/x/": 0, "lab/a/x/1": 5, "lab/a/x/y/2": 7, "lab/a/x/y/3": 0,
		"lab/a/ab/4": 11, "lab/a/b": 13, "lab/a/b/5": 17, "lab/a/m/": 0,
	}
	for index := range summaryPage + 1 {
		keys[fmt.Sprintf("lab/a/wide/%04d/o", index)] = int64(index)
	}
	location := swathtest.PrefixListing(t, "lab/a/", keys)
	recorded, err := openDataset(t.Context(), location, nil, nil, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	metadata := recorded.dataset.Metadata()
	if err := recorded.Close(); err != nil {
		t.Fatal(err)
	}
	handle := storage.InventoryHandleRecord{Location: location, ScopePrefix: "lab/a/", PublishedAt: *metadata.PublishedAt, ManifestSHA256: ManifestSHA256(metadata)}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	var registrations []usage.Registration
	for _, path := range []string{"", "lab/", "lab", "lab/a", "lab/a/", "lab/ab/", "lab/a/b", "lab/a/b/", "lab/a/x/", "lab/a/x/y/", "lab/a/x/y/2", "lab/a/m/", "lab/a/none/"} {
		registrations = append(registrations, usage.Registration{Path: path, Description: "of " + path, Tags: map[string]string{"path": path}})
	}
	for scope, test := range map[string]struct {
		files  int64
		byName bool
	}{
		"":            {files: int64(len(keys))},
		"lab/":        {files: int64(len(keys))},
		"lab/a/":      {files: int64(len(keys)), byName: true},
		"lab/a/x/":    {files: 4, byName: true},
		"lab/a/ab/":   {files: 1, byName: true},
		"lab/a/m/":    {files: 1, byName: true},
		"lab/a/wide/": {files: summaryPage + 1, byName: true},
		"lab/a/none/": {byName: true},
		"lab/ab/":     {},
		"other/":      {},
	} {
		for name, request := range map[string]usage.Request{
			"the summary":  {TopChildren: math.MaxInt, ChildDepth: 1, ClassMinimums: map[string]int64{"STANDARD": 8}},
			"a sole child": {CollapseSingleChild: true, Parts: usage.PartTypes, ChildDepth: 1},
		} {
			request.Scope, request.Registrations = scope, registrations
			opened, err := source.openUsageListing(t.Context(), bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), testBucketStorageID(), handle, request)
			if err != nil {
				t.Fatal(err)
			}
			if byName := opened.run.Summaries != nil; byName != test.byName {
				t.Errorf("%q: counted by key prefix %t, want %t", scope, byName, test.byName)
			}
			opened.run.SummaryTargetRows = 0
			got, err := usage.Compute(t.Context(), opened.run, request)
			if err != nil {
				t.Fatalf("%q: %v", scope, err)
			}
			opened.run.Summaries = nil
			scanned, err := usage.Compute(t.Context(), opened.run, request)
			opened.close()
			if err != nil {
				t.Fatalf("%q: scan: %v", scope, err)
			}
			if got.Scoped.Objects != test.files || !reflect.DeepEqual(got, scanned) {
				t.Errorf("%s of %q: %d files, want %d\nsummary %+v\nscanned %+v", name, scope, got.Scoped.Objects, test.files, got, scanned)
			}
		}
	}
}

// summaryPage is how many entries of a level one page of a summary reads.
const summaryPage = 1024

// A Bucket inventory's summary from Summarize is its scan's, field for
// field, over the S3 and GCS fixtures: at the root and each folder of it,
// with registrations at, under, above and beside each, and class minimums.
// One Summarize counts the scope, its children and the registered paths
// below it. The fixtures' one object of 0 bytes, the folder marker "a/", is
// counted at the root by one more, which reads the keys of the child that
// holds it, and in "a/", where it is the scope's own object, from the first.
func TestInventorySummaryMatchesItsScan(t *testing.T) {
	for _, fixture := range []string{swathtest.S3Objects, swathtest.GCSObjects} {
		dataset, err := reader.OpenDir(t.Context(), swathtest.Dataset(t, fixture), seekparquet.OpenOptions{})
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
				run := usage.Run{Objects: usage.Walked(inventory), Summaries: inventorySummaries{countedSummaries{inventory, &calls}, datasetPrefixRows(dataset)}}
				got, err := usage.Compute(t.Context(), run, request)
				if err != nil {
					t.Fatalf("%s: summary: %v", name, err)
				}
				want := 1
				if scope == "" {
					want++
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
