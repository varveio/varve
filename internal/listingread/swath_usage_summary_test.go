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

// walkedPrefixes keeps the prefix of each walk of an inventory.
type walkedPrefixes struct {
	swathsource.Inventory
	prefixes *[]string
}

func (inventory walkedPrefixes) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	*inventory.prefixes = append(*inventory.prefixes, string(request.Prefix))
	return inventory.Inventory.Walk(ctx, request, emit)
}

// A report that looks from three folders below the one asked walks the
// inventory twice, also where a listing of one prefix begins below or at
// the folder asked.
func TestCollapsedUsageWalksItsInventoryTwice(t *testing.T) {
	for name, test := range map[string]struct {
		listed, scope string
		want          []string
	}{
		"a whole Bucket":         {want: []string{"", "lab/a/b/c/"}},
		"above a prefix listing": {listed: "lab/a/", want: []string{"lab/a/", "lab/a/b/c/"}},
		"at a prefix listing":    {listed: "lab/a/", scope: "lab/a/", want: []string{"lab/a/", "lab/a/b/c/"}},
	} {
		location := swathtest.KeyListing(t, map[string]int64{"lab/a/b/c/x": 1, "lab/a/b/c/y/z": 2})
		if test.listed != "" {
			swathtest.EditManifest(t, location, func(manifest map[string]any) {
				extension := swathtest.Extension(manifest)
				extension["scope"] = map[string]any{"kind": "prefix", "prefix": test.listed}
				extension["source"].(map[string]any)["uri"] = "s3://fixture-bucket/" + test.listed
			})
		}
		listed, err := openDataset(t.Context(), location, nil, nil, DatasetReads{})
		if err != nil {
			t.Fatal(err)
		}
		metadata := listed.Metadata()
		_ = listed.Close()
		handle := storage.InventoryHandleRecord{Location: location, ScopePrefix: test.listed, PublishedAt: *metadata.PublishedAt, ManifestSHA256: ManifestSHA256(metadata)}
		source := newListingSource(staticHandleReader{handle: handle})
		t.Cleanup(func() { _ = source.Close() })
		var prefixes []string
		source.openInventory = openedPerRead(func(dataset *reader.Dataset) (swathsource.Inventory, error) {
			inventory, err := swathsource.OpenInventory(dataset)
			return walkedPrefixes{inventory, &prefixes}, err
		})
		opened, err := source.openUsageListing(t.Context(), bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), testBucketStorageID(), handle, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(opened.close)

		result, err := usage.Compute(t.Context(), opened.run, usage.Request{Scope: test.scope, CollapseSingleChild: true, ChildDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		if result.Scope != "lab/a/b/c/" || result.Scoped.Bytes != 3 || !slices.Equal(prefixes, test.want) {
			t.Errorf("%s: %d bytes from %q after walks of %q, want 3 from lab/a/b/c/ after %q", name, result.Scoped.Bytes, result.Scope, prefixes, test.want)
		}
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
