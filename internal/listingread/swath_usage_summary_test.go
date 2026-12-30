// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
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

// openPrefixUsage opens a listing of prefix that holds keys for a usage
// report, as an attached inventory.
func openPrefixUsage(t *testing.T, prefix string, keys map[string]int64, undated ...string) usageListing {
	t.Helper()
	location := swathtest.PrefixListing(t, prefix, keys, undated...)
	listed, err := openDataset(t.Context(), location, nil, nil, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	metadata := listed.Metadata()
	_ = listed.Close()
	handle := storage.InventoryHandleRecord{Location: location, ScopePrefix: prefix, PublishedAt: *metadata.PublishedAt, ManifestSHA256: ManifestSHA256(metadata)}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })
	opened, err := source.openUsageListing(t.Context(), bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), testBucketStorageID(), handle, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.close)
	return opened
}

// A listing of one prefix finds the sole child a report looks from by its
// names at or below that prefix: field for field the scan's report, there
// and for a scope above or beside it.
func TestPrefixListingCollapseMatchesItsScan(t *testing.T) {
	opened := openPrefixUsage(t, "lab/a/", map[string]int64{
		"lab/a/x/y/": 0, "lab/a/x/y/1": 5, "lab/a/x/y/z/2": 7, "lab/a/x/y/w/3": 0,
	})
	for scope, want := range map[string]string{
		"": "lab/a/x/y/", "lab/": "lab/a/x/y/", "lab/a/": "lab/a/x/y/", "lab/a/x/y/z/": "lab/a/x/y/z/", "lab/ab/": "lab/ab/",
	} {
		request := usage.Request{
			Scope: scope, CollapseSingleChild: true, Parts: usage.PartTypes, ChildDepth: 1,
			Registrations: []usage.Registration{{Path: "lab/"}, {Path: "lab/a/x/y/z/", Description: "deep"}},
		}
		got, err := usage.Compute(t.Context(), opened.run, request)
		if err != nil {
			t.Fatalf("%q: %v", scope, err)
		}
		scan := opened.run
		scan.Levels = nil
		scanned, err := usage.Compute(t.Context(), scan, request)
		if err != nil {
			t.Fatalf("%q: scan: %v", scope, err)
		}
		if got.Scope != want || !reflect.DeepEqual(got, scanned) {
			t.Errorf("%q: got %+v\nwant scope %q and %+v", scope, got, want, scanned)
		}
	}
}

// A report of a listing of one prefix reads each object, however many it
// holds: a key with a NUL below a child refuses it, and an object whose
// time no report can carry leaves its child undated.
func TestPrefixListingReportReadsEachObject(t *testing.T) {
	keys := map[string]int64{}
	for index := range 4 * usage.SummaryTargetRows {
		keys[fmt.Sprintf("p/a/b/%05d", index)] = 1
	}
	undated := "p/a/b/00007"
	result, err := usage.Compute(t.Context(), openPrefixUsage(t, "p/", keys, undated).run, usage.Request{Scope: "p/", ChildDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Children) != 1 || result.Children[0].Newest != nil {
		t.Errorf("children %+v, want one of an unknown newest time", result.Children)
	}

	keys["p/a/b/c\x00d"] = 1
	if _, err := usage.Compute(t.Context(), openPrefixUsage(t, "p/", keys).run, usage.Request{Scope: "p/", ChildDepth: 1}); !refusedUsage(err) {
		t.Errorf("a key with a NUL = %v, want a refusal", err)
	}
}

// A Bucket inventory's summary from Summarize is its scan's, field for
// field, over the S3 and GCS fixtures: at the root and each folder of it,
// with registrations at, under, above and beside each, and class minimums.
// The scope is summarized alone, then its children and the registered
// paths below it, if any. The fixtures' one object of 0 bytes, the folder
// marker "a/", is counted at the root by a last Summarize, which reads the
// keys of the child that holds it, and in "a/", where it is the scope's
// own object, from the first.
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
				run := usage.Run{Objects: usage.Walked(inventory), Summaries: countedSummaries{inventory, &calls}}
				got, err := usage.Compute(t.Context(), run, request)
				if err != nil {
					t.Fatalf("%s: summary: %v", name, err)
				}
				want := 1
				if below(t, inventory, scope, request.Registrations) {
					want++
				}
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

// below reports whether a summary of scope has targets besides the
// scope's own: a child, or a registered path below it that a key can name.
func below(t *testing.T, inventory swathsource.Inventory, scope string, registrations []usage.Registration) bool {
	t.Helper()
	for _, registration := range registrations {
		if registration.Path != scope && strings.HasPrefix(registration.Path, scope) && !strings.Contains(registration.Path, "\x00") {
			return true
		}
	}
	page, err := inventory.Page(t.Context(), listing.PageRequest{Prefix: []byte(scope), Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(page.Entries, func(entry listing.Entry) bool { return entry.Kind == listing.KindPrefix })
}
