// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// rawKeyLevel is an inventory whose root level is two objects, "notes.txt"
// and "\xff", a key that is not UTF-8; every other call is the dataset's.
type rawKeyLevel struct {
	swathsource.Inventory
}

func (inventory rawKeyLevel) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	if len(request.Prefix) != 0 {
		return inventory.Inventory.Page(ctx, request)
	}

	size := int64(3)
	return listing.Page{Entries: []listing.Entry{
		{Key: []byte("notes.txt"), Kind: listing.KindObject, Size: &size},
		{Key: []byte("\xff"), Kind: listing.KindObject, Size: &size},
	}}, nil
}

// TestEntriesFromAnInventoryKeepAKeyThatIsNotUTF8 lists the root of a
// Bucket through the production reader of its inventory, whose level holds
// "notes.txt" and "\xff". Both are listed, the second by its bytes alone,
// and the total counts both: a key the reader cannot give as a path is never
// left out of a level the listing reports whole.
func TestEntriesFromAnInventoryKeepAKeyThatIsNotUTF8(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.Bucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	listingread.SetOpenInventoryForTest(harness.Source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return rawKeyLevel{inventory}, err
	})

	page, err := harness.Inventories.ListEntries(context.Background(), id, "", explore.EntriesRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Source != storage.EntrySourceInventory || page.UnreadEntries != 0 || page.Total == nil || *page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("page = %+v, want both entries of the level", page)
	}
	keys := map[string]*string{}
	for _, item := range page.Items {
		keys[string(item.Key)] = item.Path
	}
	if path, ok := keys["notes.txt"]; !ok || path == nil || *path != "notes.txt" {
		t.Fatalf("entries = %+v, want notes.txt by its path", page.Items)
	}
	if path, ok := keys["\xff"]; !ok || path != nil {
		t.Fatalf("entries = %+v, want \\xff by its bytes alone", page.Items)
	}
}

func TestListEntriesInventoryBucketKeyLookup(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.OfflineBucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	for _, test := range swathtest.BucketKeyLookupCases {
		t.Run(test.Name, func(t *testing.T) {
			key := "missing-object"
			if test.Present {
				key = "deep/one/two/file.txt"
			}
			var keys []string
			listingread.SetOpenInventoryForTest(harness.Source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
				inventory, err := swathsource.OpenInventory(dataset)
				return bucketKeyInventory{Inventory: inventory, lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
					keys = append(keys, string(key))
					if test.Name == "present" || test.Name == "absent" {
						return inventory.Lookup(ctx, key)
					}
					return test.Lookup(ctx, key)
				}}, err
			})

			request := explore.EntriesRequest{Limit: 10, MaxDuration: test.Budget}
			_, err := harness.Inventories.ListEntries(t.Context(), id, key, request)
			swathtest.AssertBucketKeyRefusal(t, err, key, test.Present, test.Name == "absent")
			if !reflect.DeepEqual(keys, []string{key}) {
				t.Errorf("looked up %q, want one exact lookup of %q", keys, key)
			}
		})
	}
}

func TestListEntriesInventoryBucketMarker(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.OfflineBucket(t, "fixture-bucket")
	harness.ImportSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	listingread.SetOpenInventoryForTest(harness.Source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return bucketKeyInventory{Inventory: inventory, lookup: func(_ context.Context, key []byte) (listing.LookupResult, error) {
			t.Errorf("unexpected lookup of %q while listing a level", key)
			return listing.LookupResult{}, nil
		}}, err
	})

	page, err := harness.Inventories.ListEntries(t.Context(), id, "object/", explore.EntriesRequest{Limit: 10})
	if err != nil || page.Source != storage.EntrySourceInventory || page.Truncated || page.Total == nil || *page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("entries of object/ = %+v, %v, want a complete empty inventory level", page, err)
	}
}

type bucketKeyInventory struct {
	swathsource.Inventory
	lookup func(context.Context, []byte) (listing.LookupResult, error)
}

func (inventory bucketKeyInventory) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	return inventory.lookup(ctx, key)
}

func (inventory bucketKeyInventory) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	return listing.Page{Self: &listing.Entry{Key: request.Prefix, Kind: listing.KindObject}}, nil
}

// TestEntriesAndSummaryReadTheInventoryTheyName puts inventory A in use and
// lets the reader find B, as it would if B were put in use after the listing
// selected A. The listing and the summary each name A and give A's figures:
// both are read from the handle selected, never one the reader looks up.
func TestEntriesAndSummaryReadTheInventoryTheyName(t *testing.T) {
	ctx := context.Background()
	harness := newBrowseHarness(t)
	inventories := usageingService(t, harness)
	id := harness.Bucket(t, "fixture-bucket")

	// B holds the first part of A's rows alone, cut inside bulk/.
	smaller := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.KeepParts(t, smaller, 1)
	if _, err := listingread.AttachBucketHandleForTest(ctx, harness.Database, id, smaller); err != nil {
		t.Fatal(err)
	}
	b, _, err := listingread.GetBrowserHandleForTest(ctx, harness.Source, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listingread.AttachBucketHandleForTest(ctx, harness.Database, id, swathtest.Dataset(t, swathtest.S3Objects)); err != nil {
		t.Fatal(err)
	}
	listingread.SetBrowserStaticHandleForTest(harness.Source, b)
	expected := swathtest.LoadExpectation(t, swathtest.S3Objects)
	bulkFiles, _ := expected.PrefixTotals(t, "bulk/")

	page, err := inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var bulk *explore.Entry
	for index := range page.Items {
		if string(page.Items[index].Key) == "bulk/" {
			bulk = &page.Items[index]
		}
	}
	if bulk == nil || bulk.Subtree == nil || bulk.Subtree.Files != bulkFiles {
		t.Fatalf("bulk/ = %+v, want A's %d files", bulk, bulkFiles)
	}

	summary, err := inventories.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Subtree.Files != expected.Rows || summary.Subtree.SizeBytes != expected.Bytes {
		t.Fatalf("summary subtree = %+v, want A's %d files of %d bytes", summary.Subtree, expected.Rows, expected.Bytes)
	}
}

// usageingService is a service over the harness's record that reads,
// as the harness's does, live Buckets from its source, and also reads
// usages and summaries of attached inventories from it.
func usageingService(t *testing.T, harness browseHarness) *explore.Service {
	t.Helper()
	store, found, err := storesqlite.OpenRead(context.Background(), harness.Database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })

	readers := explore.Readers{Children: localfs.NewSource("1"), Buckets: harness.Source, Usages: harness.Source}

	return teststorage.NewExplore(store, readers, nil)
}
