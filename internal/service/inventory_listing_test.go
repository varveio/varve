// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// browseHarness holds one database and its contents producer, which serves
// a Bucket from its attached inventory and otherwise lists it live.
type browseHarness struct {
	database    string
	record      *v1Record
	inventories *explore.Service
	source      listingread.Reads
	// live is how the source opens a Bucket live (setOpenLive); nil opens
	// it through swathsource.
	live *swathtest.OpenLive
}

// setOpenLive makes the harness's source open a Bucket live with open.
func (harness browseHarness) setOpenLive(open swathtest.OpenLive) {
	*harness.live = open
}

func newBrowseHarness(t *testing.T) browseHarness {
	t.Helper()
	ctx := context.Background()
	home := Home(t.TempDir())
	database := home.DatabasePath()
	record := openV1RecordAt(t, home)

	store, found, err := storesqlite.OpenRead(ctx, database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	live := new(swathtest.OpenLive)
	source := listingread.New(store, listingread.Options{OpenLive: func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
		if open := *live; open != nil {
			return open(ctx, bucket, anonymous)
		}
		return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
	}})
	t.Cleanup(func() { _ = source.Close() })
	readers := explore.Readers{
		Children: localfs.NewSource("1"),
		Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		Buckets:  source,
		Usages:   source,
	}
	return browseHarness{
		database:    database,
		record:      record,
		inventories: teststorage.NewExplore(store, readers, nil),
		source:      source,
		live:        live,
	}
}

// bucket adds the S3 Bucket name with live listing on (swathTestBucket).
func (harness browseHarness) bucket(t *testing.T, name string) extid.StorageID {
	t.Helper()
	return swathtest.StorageIDOf(t, harness.record.SwathTestBucket(t, name))
}

// setLiveListing turns a storage's live listing on or off.
func (harness browseHarness) setLiveListing(t *testing.T, id extid.StorageID, on bool) {
	t.Helper()
	if _, err := harness.record.UpdateStorage(context.Background(), id.String(), apiv1.StoragePatch{LiveListing: wire.Of(on)}); err != nil {
		t.Fatal(err)
	}
}

// importSwath attaches directory, a swath listing of the whole Bucket, as
// the Bucket's inventory in use.
func (harness browseHarness) importSwath(t *testing.T, id extid.StorageID, directory string) {
	t.Helper()
	if _, err := attachBucketHandle(context.Background(), harness.database, id, directory); err != nil {
		t.Fatal(err)
	}
}

// contentsPage is one page of the rows directly beneath scope, as the
// Bucket reader under listEntries serves it.
func contentsPage(harness browseHarness, id extid.StorageID, scope string, limit int, cursor *string) (explore.BucketChildrenResult, error) {
	return harness.listChildren(id, explore.BucketChildrenRequest{Scope: scope, Limit: limit, Cursor: cursor})
}

// listChildren asks the Bucket reader under listEntries for one page.
func (harness browseHarness) listChildren(id extid.StorageID, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	ctx := context.Background()
	bucket, err := harness.record.backend.Store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		return explore.BucketChildrenResult{}, err
	}
	request.ID = id
	return harness.source.ListBucketChildren(ctx, bucket, request)
}

func TestInventoryChildrenRefuseAChangedInventoryWithoutFallback(t *testing.T) {
	harness := newBrowseHarness(t)
	providerCalls := 0
	harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		providerCalls++
		return liveObjectLister(), nil
	})
	copied := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, copied)

	swathtest.ReencodeManifest(t, copied)
	_, err := contentsPage(harness, id, "", 10, nil)
	swathtest.AssertUnusableInventory(t, err)

	if err := os.Remove(filepath.Join(copied, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	_, err = contentsPage(harness, id, "", 10, nil)
	swathtest.AssertUnusableInventory(t, err)
	if providerCalls != 0 {
		t.Fatalf("a refused inventory fell back to the provider %d times", providerCalls)
	}
}

func TestInventoryChildrenCursorStaysWithItsProducer(t *testing.T) {
	harness := newBrowseHarness(t)
	var cursors []*string
	harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return swathtest.RecordingLister(&cursors), nil
	})
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	id := harness.bucket(t, "fixture-bucket")
	live, err := contentsPage(harness, id, "", 1, nil)
	if err != nil || live.NextCursor == nil {
		t.Fatalf("live page = (%+v, %v)", live, err)
	}

	harness.importSwath(t, id, directory)
	first, err := contentsPage(harness, id, "", 1, nil)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("inventory page = (%+v, %v)", first, err)
	}
	if _, err := contentsPage(harness, id, "", 1, first.NextCursor); err != nil {
		t.Fatalf("inventory cursor before re-import = %v", err)
	}
	if _, err := contentsPage(harness, id, "", 1, live.NextCursor); err != nil || len(cursors) != 2 || cursors[1] == nil {
		t.Fatalf("live cursor beside a handle = (%v, %#v)", err, cursors)
	}

	// Re-encoding the manifest keeps its content but changes its hash.
	reencoded := swathtest.Copy(t, directory)
	swathtest.ReencodeManifest(t, reencoded)
	harness.importSwath(t, id, reencoded)
	_, err = contentsPage(harness, id, "", 1, first.NextCursor)
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
}

func TestInventoryChildrenCarryPrefixTotalsOnlyFromTheInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))

	fromInventory, err := contentsPage(harness, id, "", 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	totals := map[string]*storage.ListingStats{}
	for _, item := range fromInventory.Items {
		totals[item.Path] = item.ListingStats
	}
	if totals["a"] != nil || totals["z"] != nil {
		t.Fatalf("plain object listing_stats = %+v, %+v", totals["a"], totals["z"])
	}
}

func TestInventoryChildrenSortedHoldTheSameRows(t *testing.T) {
	harness := newBrowseHarness(t)
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, directory)

	for _, scope := range []string{"", "a/"} {
		source := storage.EntrySourceInventory
		sorted, err := harness.inventories.ListEntries(context.Background(), id, scope, explore.EntriesRequest{Source: &source, Sort: explore.EntrySortModified, Descending: true, Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(sorted.Items))
		for index, item := range sorted.Items {
			got[index] = entryRow(item)
		}
		slices.Sort(got)
		want := swathtest.ExpectedChildren(t, directory, scope)
		slices.Sort(want)
		if len(got) == 0 || !slices.Equal(got, want) || !strings.Contains(strings.Join(got, "\n"), " object ") {
			t.Fatalf("sorted %q:\ninventory %q\nobjects   %q", scope, got, want)
		}
	}

	// The grouped prefix bulk/ sorts by its listed total, first, instead of
	// last as a row without a size.
	sized, err := harness.inventories.ListEntries(context.Background(), id, "", explore.EntriesRequest{Sort: explore.EntrySortFileSize, Descending: true, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(sized.Items) == 0 || string(sized.Items[0].Key) != "bulk/" || sized.Items[0].Subtree == nil || sized.Items[0].Subtree.SizeBytes == nil {
		t.Fatalf("size order of a summed prefix = %+v", sized.Items)
	}
}

// entryRow is childRow of a listEntries entry of a Bucket: an object, a
// prefix, or both, with the object's exact facts.
func entryRow(entry explore.Entry) string {
	child := explore.BucketChild{Path: string(entry.Key), Type: entry.Kind, Navigable: entry.Kind != explore.EntryKindObject}
	if entry.Kind == explore.EntryKindObjectAndPrefix {
		child.Type = explore.EntryKindObject
	}
	if entry.Exact != nil {
		child.ExactBytes = entry.Exact.SizeBytes
		child.ExactModifiedAt = entry.Exact.ModifiedAt
	}
	return swathtest.ChildRow(child)
}

// TestExplicitLiveContentsBesideAnInventory covers a listing asked for
// live from the Bucket reader: it reads the provider although an inventory
// is attached and the Bucket's live listing is off, stays with its
// producer page to page, and never continues an inventory's cursor.
func TestExplicitLiveContentsBesideAnInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	var cursors []*string
	harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return swathtest.RecordingLister(&cursors), nil
	})
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))

	attached, err := harness.listChildren(id, explore.BucketChildrenRequest{Limit: 1})
	if err != nil || attached.Source != storage.EntrySourceInventory || attached.NextCursor == nil {
		t.Fatalf("contents beside an inventory = (%+v, %v)", attached, err)
	}

	// The listing is asked for explicitly, so the setting does not stop it,
	// on the first page or on the next.
	harness.setLiveListing(t, id, false)
	live, err := harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1})
	if err != nil || live.Source != storage.EntrySourceLive || live.NextCursor == nil || len(cursors) != 1 {
		t.Fatalf("explicit live contents = (%+v, %v), provider reads %d", live, err, len(cursors))
	}
	if _, err := harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1, Cursor: live.NextCursor}); err != nil || len(cursors) != 2 {
		t.Fatalf("second live page = (%v), provider reads %d", err, len(cursors))
	}
	if cursors[1] == nil {
		t.Fatal("the second live page did not continue the provider's cursor")
	}

	// An inventory's cursor is not continued live.
	_, err = harness.listChildren(id, explore.BucketChildrenRequest{Live: true, Limit: 1, Cursor: attached.NextCursor})
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)

	// Without the explicit request, a Bucket whose live listing is off and
	// which has no inventory is still refused.
	bare := harness.bucket(t, "other-bucket")
	harness.setLiveListing(t, bare, false)
	_, err = harness.listChildren(bare, explore.BucketChildrenRequest{Limit: 10})
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInventoryRequired)
	if listed, err := harness.listChildren(bare, explore.BucketChildrenRequest{Live: true, Limit: 10}); err != nil || listed.Source != storage.EntrySourceLive {
		t.Fatalf("explicit live contents with live listing off = (%+v, %v)", listed, err)
	}
}

// TestAReadOfAnInventoryWhoseListingIsGoneIsRefused moves the listing of
// the inventory in use away from its recorded location: listing a level
// from it and the storage's usage report are refused with INVENTORY_NOT_USABLE,
// the reason unreadable and both IDs, as a refresh from it is, both by the
// server that read it before and holds it open and by one that opens the
// record afterwards and holds nothing of it open.
func TestAReadOfAnInventoryWhoseListingIsGoneIsRefused(t *testing.T) {
	ctx := t.Context()
	home := Home(t.TempDir())
	record := openV1RecordAt(t, home)
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"})})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	imported, err := record.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: location})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import = (%+v, %v), want an inventory in use", imported.Inventory, err)
	}
	if _, err := record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100}); err != nil {
		t.Fatalf("listEntries before the move = %v", err)
	}
	if err := os.Rename(location, location+".moved"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}

	want := map[string]any{"storage_id": id.String(), "inventory_id": string(imported.Inventory.ID), "reason": "unreadable"}
	assertListingGone(t, record, id, "warm", want)
	assertListingGone(t, openV1RecordAt(t, home), id, "reopened", want)
}

// assertListingGone checks that listing a level of id from its inventory in
// use and the storage's usage report are refused with INVENTORY_NOT_USABLE and
// details want.
func assertListingGone(t *testing.T, record *v1Record, id extid.StorageID, server string, want map[string]any) {
	t.Helper()

	ctx := t.Context()
	_, listed := record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	_, counted := record.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	for name, err := range map[string]error{"listEntries": listed, "usage": counted} {
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
			t.Errorf("%s server: %s = %v, want INVENTORY_NOT_USABLE with details %v", server, name, err, want)
		}
	}
}

// TestALoneSlashObjectIsAnObject reads a Bucket whose keys "a/" and "b/d/"
// have no key under them: each is an object, as a refresh of it says, in
// a contents page, in the usage report's children and direct, and in its
// largest view. "b/" has keys under it and stays object_and_prefix.
func TestALoneSlashObjectIsAnObject(t *testing.T) {
	client := pricedUsageClient(t, newListerRecord(t), []pricedUsageObject{
		{"a/", 5, "STANDARD"},
		{"b/", 7, "STANDARD"},
		{"b/c", 3, "STANDARD"},
		{"b/d/", 4, "STANDARD"},
		{"top", 2, "STANDARD"},
	})

	entries := func(level string) []string {
		t.Helper()
		response, err := client.ListEntriesWithResponse(t.Context(), "priced", &apiv1.ListEntriesParams{Path: &level})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("list %q: %v %s", level, err, response.Body)
		}
		var rows []string
		for _, item := range response.JSON200.Items {
			row := fmt.Sprintf("%s %s", *item.Path, item.Kind)
			if item.Subtree != nil {
				row += fmt.Sprintf(" subtree %d", item.Subtree.FileCount)
			}
			rows = append(rows, row)
		}
		return rows
	}
	if got, want := entries(""), []string{"a/ object", "b/ object_and_prefix subtree 3", "top object"}; !slices.Equal(got, want) {
		t.Fatalf("root entries = %q, want %q", got, want)
	}
	if got, want := entries("b/"), []string{"b/c object", "b/d/ object"}; !slices.Equal(got, want) {
		t.Fatalf("b/ entries = %q, want %q", got, want)
	}

	depth, view := 2, apiv1.UsageViewLargest
	body := fetchUsage(t, client, apiv1.GetUsageParams{Depth: &depth, View: &view})
	if body.Direct.FileCount == nil || *body.Direct.FileCount != 2 || body.Direct.SizeBytes == nil || *body.Direct.SizeBytes != 7 {
		t.Fatalf("direct = %+v, want a/ and top: 2 files, 7 bytes", body.Direct)
	}
	if len(body.Children) != 1 || body.Children[0].Path == nil || *body.Children[0].Path != "b/" || body.Children[0].Kind != apiv1.EntryKindObjectAndPrefix || body.Children[0].Subtree.FileCount == nil || *body.Children[0].Subtree.FileCount != 3 || len(body.Children[0].Children) != 0 {
		t.Fatalf("children = %+v, want b/ alone, object_and_prefix with 3 files and no children", body.Children)
	}
	if body.Largest == nil {
		t.Fatal("no largest view")
	}
	var largest []string
	for _, item := range *body.Largest {
		largest = append(largest, fmt.Sprintf("%s %s %d", item.Path, item.Kind, item.EntryCount))
	}
	want := []string{" prefix 3", "b/ object_and_prefix 2", "a/ object 0", "b/d/ object 0", "b/c object 0", "top object 0"}
	if !slices.Equal(largest, want) {
		t.Fatalf("largest = %q, want %q", largest, want)
	}
}
