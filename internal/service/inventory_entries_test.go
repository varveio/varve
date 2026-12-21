// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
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
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return rawKeyLevel{inventory}, err
	}

	page, err := harness.inventories.ListEntries(context.Background(), id, "", storage.EntriesRequest{Limit: 10})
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
	id := harness.offlineBucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	for _, test := range bucketKeyLookupCases {
		t.Run(test.name, func(t *testing.T) {
			key := "missing-object"
			if test.present {
				key = "deep/one/two/file.txt"
			}
			var keys []string
			harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
				inventory, err := swathsource.OpenInventory(dataset)
				return bucketKeyInventory{Inventory: inventory, lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
					keys = append(keys, string(key))
					if test.name == "present" || test.name == "absent" {
						return inventory.Lookup(ctx, key)
					}
					return test.lookup(ctx, key)
				}}, err
			}

			request := storage.EntriesRequest{Limit: 10, MaxDuration: test.budget}
			_, err := harness.inventories.ListEntries(t.Context(), id, key, request)
			assertBucketKeyRefusal(t, err, key, test.present, test.name == "absent")
			if !reflect.DeepEqual(keys, []string{key}) {
				t.Errorf("looked up %q, want one exact lookup of %q", keys, key)
			}
		})
	}
}

func TestListEntriesInventoryBucketMarker(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, s3Fixture))
	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return bucketKeyInventory{Inventory: inventory, lookup: func(_ context.Context, key []byte) (listing.LookupResult, error) {
			t.Errorf("unexpected lookup of %q while listing a level", key)
			return listing.LookupResult{}, nil
		}}, err
	}

	page, err := harness.inventories.ListEntries(t.Context(), id, "object/", storage.EntriesRequest{Limit: 10})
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
	id := harness.bucket(t, "fixture-bucket")

	// B holds the first part of A's rows alone, cut inside bulk/.
	smaller := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	keepSwathParts(t, smaller, 1)
	if _, err := attachBucketHandle(ctx, harness.database, id, smaller); err != nil {
		t.Fatal(err)
	}
	b, _, err := harness.source.inventories.handles.GetInventoryHandle(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := attachBucketHandle(ctx, harness.database, id, swathFixture(t, s3Fixture)); err != nil {
		t.Fatal(err)
	}
	harness.source.inventories.handles = staticHandleReader{handle: b}
	expected := loadFixtureExpectation(t, s3Fixture)
	bulkFiles, _ := expected.prefixTotals(t, "bulk/")

	page, err := inventories.ListEntries(ctx, id, "", storage.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var bulk *storage.Entry
	for index := range page.Items {
		if string(page.Items[index].Key) == "bulk/" {
			bulk = &page.Items[index]
		}
	}
	if bulk == nil || bulk.Subtree == nil || bulk.Subtree.Files != bulkFiles {
		t.Fatalf("bulk/ = %+v, want A's %d files", bulk, bulkFiles)
	}

	summary, err := inventories.Summarize(ctx, id, "", storage.UsageQuery{Depth: 1})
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
func usageingService(t *testing.T, harness browseHarness) *storage.Service {
	t.Helper()
	store, found, err := storesqlite.OpenRead(context.Background(), harness.database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })

	machine := storage.Machine{Files: localfs.Inspector{}, Children: localfs.NewSource("1")}
	readers := storage.Readers{Buckets: harness.source, Usages: harness.source}

	return teststorage.New(store, machine, readers, nil, nil)
}
