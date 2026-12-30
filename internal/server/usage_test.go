// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	openapi "github.com/oapi-codegen/runtime/types"
	"github.com/varveio/pathshape"
	swathlisting "github.com/varveio/swath/reader/listing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testwalk"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

// memoryInventory is a Bucket's inventory listing held in memory, its keys
// and sizes, which the usage report engine itself counts. unread counts the
// entries its listing could not read, the only shortfall of its coverage.
type memoryInventory struct {
	explore.StorageUsageSource
	objects     map[string]int64
	classes     map[string]string
	modified    map[string]time.Time
	publishedAt time.Time
	unread      int64
}

func (inventory memoryInventory) BucketUsage(ctx context.Context, _ storage.BucketRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	run := usage.Run{Objects: inventory, ID: "manifest", PublishedAt: inventory.publishedAt, UnreadEntries: inventory.unread}
	result, err := usage.Compute(ctx, run, request.Usage)
	return result, run, err
}

func (inventory memoryInventory) InventoryBucketObject(_ context.Context, _ extid.StorageID, _ storage.BucketRecord, key string, _ storage.InventoryHandleRecord) (explore.InventoryObject, error) {
	size, ok := inventory.objects[key]
	if !ok {
		return explore.InventoryObject{}, nil
	}

	return explore.InventoryObject{Exact: &explore.EntryExact{SizeBytes: &size}}, nil
}

// UsageLimits are the defaults of a server's own machine.
func (memoryInventory) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (memoryInventory) FilesystemUsage(context.Context, storage.FilesystemRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("no Filesystem inventory")
}

// BucketFiles counts the objects at or under path, as a listing's key
// index does.
func (inventory memoryInventory) BucketFiles(_ context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, path string) (*int64, error) {
	var files int64
	for key := range inventory.objects {
		if strings.HasPrefix(key, path) {
			files++
		}
	}
	return &files, nil
}

// ScanBatches scans the objects under prefix as a walk of them that
// testwalk.Listing hands over.
func (inventory memoryInventory) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(usage.Batch) error) error {
	var walk testwalk.Listing
	for key, size := range inventory.objects {
		object := swathlisting.Entry{Key: []byte(key), Kind: swathlisting.KindObject, Size: &size}
		if class := inventory.classes[key]; class != "" {
			object.StorageClass = &class
		}
		if at := inventory.modified[key]; !at.IsZero() {
			object.LastModified = &at
		}
		walk.Entries = append(walk.Entries, object)
	}
	return usage.Walked(walk).ScanBatches(ctx, prefix, workers, fn)
}

// TestGetUsageOfABucket summarizes a key prefix of a Bucket from its
// inventory in use: every file at or under it, the files directly in it,
// every child prefix largest first, and the registered paths at or under
// it by what they own. The root's files count as unregistered: it is above
// the prefix, not at or under it. The usage report is observed when the
// inventory's listing ended, not when it was published. At the root, a
// child that is also an object ("other/" beside "other/x") is
// object_and_prefix, the object counted once in its subtree.
func TestGetUsageOfABucket(t *testing.T) {
	client, bucket, inventory, finished := memoryBucketClient(t, map[string]int64{
		"atlas/a.txt":     400,
		"atlas/b.txt":     624,
		"atlas/2026/r1":   5000,
		"atlas/2026/r2":   3000,
		"atlas/drafts/d1": 100,
		"other/":          3,
		"other/x":         7,
	})
	region := "us-east-1"
	description := "Atlas results kept for the 2026 paper"
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: "atlas/2026/", Description: wire.Of(description), Refresh: &off}); err != nil {
		t.Fatal(err)
	}

	path := "atlas/"
	response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &path})
	if err != nil {
		t.Fatal(err)
	}
	got := response.JSON200
	measure := func(files, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(files), SizeBytes: new(size)}
	}
	unpriced := func(files, size int64) *apiv1.EstimatedStorageCost {
		return &apiv1.EstimatedStorageCost{UnpricedObjects: files, UnpricedBytes: new(size), ObjectsAtMinimum: new(int64(0))}
	}
	child := func(path string, kind apiv1.EntryKind, files, size int64) apiv1.UsageChild {
		return apiv1.UsageChild{
			Path: &path, DisplayName: path[strings.LastIndexByte(strings.TrimSuffix(path, "/"), '/')+1:],
			Kind: kind, Subtree: measure(files, size),
			EstimatedStorageCost: unpriced(files, size), Children: []apiv1.UsageChild{},
		}
	}
	prefix := apiv1.EntryKindPrefix
	want := apiv1.PathUsage{
		StorageID:      bucket.String(),
		Path:           "atlas/",
		Kind:           &prefix,
		InventoryID:    new(extid.NewInventoryID(inventory).String()),
		ObservedAt:     wire.Time{Time: finished},
		CurrentThrough: wire.Time{Time: finished},
		Subtree:        measure(5, 9124),
		Coverage:       apiv1.CoverageFull,
		Pricing: &apiv1.StoragePricing{
			Service: "aws-s3", Region: region, Dimensions: map[string]string{},
			Currency:   apiv1.StoragePricingCurrencyUSD,
			RatesAsOf:  openapi.Date{Time: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)},
			PriceBasis: apiv1.PriceBasisProvider,
		},
		EstimatedStorageCost: unpriced(5, 9124),
		Classes:              []apiv1.UsageClass{{Subtree: measure(5, 9124), EstimatedStorageCost: *unpriced(5, 9124)}},
		Children: []apiv1.UsageChild{
			child("atlas/2026/", apiv1.EntryKindPrefix, 2, 8000),
			child("atlas/drafts/", apiv1.EntryKindPrefix, 1, 100),
		},
		Registered: []apiv1.UsageRegisteredPath{
			{Path: "atlas/2026/", Description: &description, Own: measure(2, 8000), Subtree: measure(2, 8000)},
		},
		Unregistered: measure(3, 1124),
	}
	want.Direct.FileCount = new(int64(2))
	want.Direct.SizeBytes = new(int64(1024))
	want.Direct.EstimatedStorageCost = unpriced(2, 1024)
	if got == nil || !sameJSON(t, got, want) {
		t.Fatalf("usage report = %s", response.Body)
	}

	root, err := client.GetUsageWithResponse(t.Context(), "archive", nil)
	if err != nil || root.JSON200 == nil {
		t.Fatalf("root = %v", err)
	}
	children := []apiv1.UsageChild{
		child("atlas/", apiv1.EntryKindPrefix, 5, 9124),
		child("other/", apiv1.EntryKindObjectAndPrefix, 2, 10),
	}
	if !sameJSON(t, root.JSON200.Children, children) ||
		!sameJSON(t, root.JSON200.Subtree, measure(7, 9134)) || !sameJSON(t, root.JSON200.Direct, map[string]any{
		"file_count": 0, "size_bytes": 0, "allocated_bytes": nil, "unsized_files": 0, "unmeasured_entries": 0,
		"estimated_storage_cost": map[string]any{
			"monthly_usd": "0.000000", "billable_bytes": 0, "unpriced_objects": 0, "unpriced_bytes": 0,
			"price_basis": "provider", "objects_at_minimum": 0,
		},
	}) {
		t.Fatalf("root = %s", root.Body)
	}

	// A path without a final slash names one object: atlas/a.txt is one,
	// and atlas, which keys only begin with, is none.
	objectPath := "atlas/a.txt"
	object, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &objectPath})
	if err != nil {
		t.Fatal(err)
	}
	if got := object.JSON200; got == nil || got.Kind == nil || *got.Kind != apiv1.EntryKindObject || got.Entry == nil ||
		got.Entry.SizeBytes == nil || *got.Entry.SizeBytes != 400 || got.Entry.AllocatedBytes != nil ||
		got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 || got.Coverage != apiv1.CoverageFull {
		t.Fatalf("atlas/a.txt = %s", object.Body)
	}

	key := "atlas"
	absent, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &key})
	if err != nil {
		t.Fatal(err)
	}
	if got := absent.JSON200; got == nil || got.Kind != nil || got.Entry != nil || got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 || got.Coverage != apiv1.CoverageFull {
		t.Fatalf("atlas = %s", absent.Body)
	}
}

// TestGetUsageOfAListingWithUnreadEntries answers the usage of a Bucket
// whose inventory could not read 3 entries, which alone truncated it: the
// report is truncated, and says that those entries are the only reason.
func TestGetUsageOfAListingWithUnreadEntries(t *testing.T) {
	backend, _, _, _ := memoryBucketBackend(t, memoryInventory{objects: map[string]int64{"atlas/a.txt": 400}, unread: 3})
	response, err := localClient(t, backend).GetUsageWithResponse(t.Context(), "archive", nil)
	if err != nil || response.JSON200 == nil {
		t.Fatalf("usage = %v, %v", response, err)
	}
	if !sameJSON(t, map[string]any{
		"coverage":            response.JSON200.Coverage,
		"unread_entries":      response.JSON200.UnreadEntries,
		"unread_entries_only": response.JSON200.UnreadEntriesOnly,
	}, map[string]any{"coverage": "truncated", "unread_entries": 3, "unread_entries_only": 3}) {
		t.Fatalf("usage = %s, want truncated by 3 unread entries alone", response.Body)
	}
}

// TestGetUsageCountsFolderMarkers says how many of the objects the subtree
// counts are folder markers, keys of 0 bytes ending in "/", with a key
// under them or none; an object of bytes so named and an empty file are
// none, and so is one outside the path. Under a query it counts the
// markers the query keeps.
func TestGetUsageCountsFolderMarkers(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{
		"runs/":         0,
		"runs/a/":       0,
		"runs/a/part-0": 10,
		"runs/b/":       2,
		"runs/_SUCCESS": 0,
		"other/":        0,
	})

	path := "runs/"
	for _, test := range []struct {
		query          string
		files, markers int64
	}{
		{"", 5, 2},
		{"file_size:>0", 2, 0},
	} {
		params := &apiv1.GetUsageParams{Path: &path}
		if test.query != "" {
			params.Query = &test.query
		}
		response, err := client.GetUsageWithResponse(t.Context(), "archive", params)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("usage = %v, %s", err, response.Body)
		}
		if got := response.JSON200; *got.Subtree.FileCount != test.files || got.FolderMarkers != test.markers {
			t.Errorf("query %q: %d files, %d folder markers; want %d, %d", test.query, *got.Subtree.FileCount, got.FolderMarkers, test.files, test.markers)
		}
	}
}

// memoryBucketClient serves the S3 Bucket archive, in us-east-1, whose
// inventory in use, of a complete listing, holds objects.
func memoryBucketClient(t *testing.T, objects map[string]int64) (*apiv1.ClientWithResponses, extid.StorageID, extid.Payload, time.Time) {
	t.Helper()
	return memoryBucketClientWithClasses(t, objects, nil)
}

func memoryBucketClientWithClasses(t *testing.T, objects map[string]int64, classes map[string]string) (*apiv1.ClientWithResponses, extid.StorageID, extid.Payload, time.Time) {
	t.Helper()
	backend, bucket, inventory, finished := memoryBucketBackend(t, memoryInventory{objects: objects, classes: classes})
	return localClient(t, backend), bucket, inventory, finished
}

// memoryBucketBackend serves the Bucket "archive", whose inventory in use
// holds the objects of inventory, published as the listing of
// 2026-11-24T03:10:00Z, which finished at the time it returns.
func memoryBucketBackend(t *testing.T, objects memoryInventory) (Backend, extid.StorageID, extid.Payload, time.Time) {
	t.Helper()
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	inventory := extid.Payload{1, 2, 3}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	manifest := strings.Repeat("a", 64)
	_, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: published,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(finished), ListingFinishedAt: finished, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.store, id: bucket, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ManifestSHA256: manifest, ListingFinishedAt: &finished}}
	if objects.unread > 0 {
		repository.handle.UnreadEntriesOnly = &objects.unread
	}
	objects.publishedAt = published
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Usages: objects}, nil)

	return Backend{Service: service, Explore: explorer, Store: record.backend.Store}, bucket, inventory, finished
}

// TestGetUsageLargest answers view=largest with the list largest: the
// path, then what holds 0.5 % of its 2000 bytes or more, largest first and
// then by path. other/ is one item, object_and_prefix, and its object no
// second one; atlas/drafts/, of 9 bytes, is under the floor of 10, and
// atlas/2026/r3, of exactly 10, is an item. The answer without view has no
// largest, and is the one with it but for largest. A view the operation
// does not list is INVALID_REQUEST, its field view.
func TestGetUsageLargest(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{
		"atlas/a.txt":     1500,
		"atlas/2026/r1":   400,
		"atlas/2026/r2":   61,
		"atlas/2026/r3":   10,
		"atlas/drafts/d1": 9,
		"other/":          5,
		"other/x":         15,
	})
	view := apiv1.UsageViewLargest
	response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{View: &view})
	if err != nil {
		t.Fatal(err)
	}
	if response.JSON200 == nil || response.JSON200.Largest == nil {
		t.Fatalf("usage report has no largest: %s", response.Body)
	}
	type item struct {
		path    string
		kind    apiv1.EntryKind
		size    int64
		entries int64
	}
	var got []item
	for _, entry := range *response.JSON200.Largest {
		if entry.EstimatedStorageCost == nil || entry.LastModifiedAt != nil {
			t.Fatalf("item %s has no cost or has a time: %s", entry.Path, response.Body)
		}
		got = append(got, item{entry.Path, entry.Kind, *entry.Subtree.SizeBytes, entry.EntryCount})
	}
	prefix, object := apiv1.EntryKindPrefix, apiv1.EntryKindObject
	want := []item{
		{"", prefix, 2000, 2},
		{"atlas/", prefix, 1980, 3},
		{"atlas/a.txt", object, 1500, 0},
		{"atlas/2026/", prefix, 471, 3},
		{"atlas/2026/r1", object, 400, 0},
		{"atlas/2026/r2", object, 61, 0},
		{"other/", apiv1.EntryKindObjectAndPrefix, 20, 1},
		{"other/x", object, 15, 0},
		{"atlas/2026/r3", object, 10, 0},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("largest = %+v\nwant %+v", got, want)
	}

	plain, err := client.GetUsageWithResponse(t.Context(), "archive", nil)
	if err != nil {
		t.Fatal(err)
	}
	withList := *response.JSON200
	withList.Largest = nil
	if bytes.Contains(plain.Body, []byte(`"largest"`)) || !sameJSON(t, withList, *plain.JSON200) {
		t.Fatalf("without view: %s\nwith view: %s", plain.Body, response.Body)
	}

	bad := apiv1.UsageView("smallest")
	_, err = client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{View: &bad})
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if failure.Details()["field"] != "view" {
		t.Fatalf("details = %v", failure.Details())
	}
}

// TestGetUsageNeedsAnInventory refuses the usage report of a storage with no
// inventory in use, and never reads the storage instead.
func TestGetUsageNeedsAnInventory(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)

	_, err := client.GetUsageWithResponse(t.Context(), "work", nil)
	failure := wantFailure(t, err, apierr.CodeInventoryRequired, http.StatusConflict)
	if failure.Details()["storage_id"] != record.id.String() {
		t.Fatalf("details = %v", failure.Details())
	}
}

// TestGetUsageObjectWithoutLength exercises the exact lookup and its JSON
// response when the inventory knows the object's class but has no length.
func TestGetUsageObjectWithoutLength(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{
		Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region},
	})
	inventory, listedAt, manifest := extid.Payload{1, 2, 3}, time.Now().UTC(), strings.Repeat("a", 64)
	_, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: listedAt,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(listedAt), ListingFinishedAt: listedAt, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.store, id: bucket, handle: storage.InventoryHandleRecord{
		InventoryID: &inventory, PublishedAt: listedAt, ManifestSHA256: manifest, ListingFinishedAt: &listedAt,
	}}
	source := objectWithoutLengthInventory{}
	service := teststorage.New(repository, storage.Machine{}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Usages: source}, nil)
	client := localClient(t, Backend{Service: service, Explore: explorer, Store: record.backend.Store})
	response, err := client.GetUsageWithResponse(t.Context(), slug, &apiv1.GetUsageParams{Path: new("no-length"), Depth: new(0)})
	if err != nil {
		t.Fatal(err)
	}

	got := response.JSON200
	if got == nil || got.Kind == nil || *got.Kind != apiv1.EntryKindObject || got.Entry == nil || got.Entry.SizeBytes != nil ||
		got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 || got.Subtree.SizeBytes == nil || *got.Subtree.SizeBytes != 0 ||
		len(got.Classes) != 1 || got.EstimatedStorageCost == nil {
		t.Fatalf("want an exact object without a length, with an empty subtree and one class: %s", response.Body)
	}
	class := got.Classes[0]
	if class.StorageClass == nil || *class.StorageClass != "STANDARD" || class.Subtree.FileCount == nil || *class.Subtree.FileCount != 1 || class.Subtree.SizeBytes != nil {
		t.Errorf("want one STANDARD object with null class size: %s", response.Body)
	}
	for _, cost := range []apiv1.EstimatedStorageCost{*got.EstimatedStorageCost, class.EstimatedStorageCost} {
		if cost.UnpricedObjects != 1 || cost.UnpricedBytes != nil || cost.MonthlyUsd != nil || cost.BillableBytes != 0 {
			t.Fatalf("want one unpriced object with null unpriced bytes and monthly USD: %s", response.Body)
		}
	}
}

type objectWithoutLengthInventory struct {
	explore.StorageUsageSource
}

func (objectWithoutLengthInventory) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (objectWithoutLengthInventory) InventoryBucketObject(_ context.Context, _ extid.StorageID, _ storage.BucketRecord, key string, _ storage.InventoryHandleRecord) (explore.InventoryObject, error) {
	if key != "no-length" {
		return explore.InventoryObject{}, nil
	}
	return explore.InventoryObject{Exact: &explore.EntryExact{}, Class: "STANDARD"}, nil
}

func TestUsageFileCountSortPlacesUnknownAfterZero(t *testing.T) {
	known := apiv1.Measure{FileCount: new(int64(0))}
	unknown := apiv1.Measure{}
	if got := compareUsageMeasures(apiv1.UsageSortFiles, known, unknown, nil, nil); got >= 0 {
		t.Fatalf("comparing measured zero with unknown = %d, want measured zero first", got)
	}
}

func TestUsageAllocationSortPlacesZeroBeforeUnknown(t *testing.T) {
	zero := apiv1.Measure{AllocatedBytes: new(int64(0)), SizeBytes: new(int64(1000))}
	positive := apiv1.Measure{AllocatedBytes: new(int64(4096)), SizeBytes: new(int64(1))}
	unknown := apiv1.Measure{}
	for _, pair := range [][2]apiv1.Measure{{positive, zero}, {zero, unknown}} {
		if got := compareUsageMeasures(apiv1.UsageSortOnDisk, pair[0], pair[1], nil, nil); got >= 0 {
			t.Errorf("allocated_bytes comparison = %d, want the left row first", got)
		}
	}
}

// TestUsageSizeOrdersByTheShownFigure orders rows by size as each storage
// shows them, when sort=size is asked and when no sort is named: by space
// on disk where the summary says it is shown by that, and by length elsewhere.
func TestUsageSizeOrdersByTheShownFigure(t *testing.T) {
	size := apiv1.UsageSortSize
	for _, test := range []struct {
		name       string
		sort       *apiv1.UsageSort
		filesystem bool
		want       []string
	}{
		{"FilesystemWithoutSort", nil, true, []string{"dense/", "long/"}},
		{"FilesystemBySize", &size, true, []string{"dense/", "long/"}},
		{"BucketWithoutSort", nil, false, []string{"long/", "dense/"}},
		{"BucketBySize", &size, false, []string{"long/", "dense/"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			asked, err := usageAskedOf(apiv1.GetUsageParams{Sort: test.sort})
			if err != nil {
				t.Fatal(err)
			}
			body := apiv1.PathUsage{Children: []apiv1.UsageChild{
				{Path: new("long/"), Subtree: apiv1.Measure{SizeBytes: new(int64(1000)), AllocatedBytes: new(int64(4096))}},
				{Path: new("dense/"), Subtree: apiv1.Measure{SizeBytes: new(int64(10)), AllocatedBytes: new(int64(8192))}},
			}}
			sortUsage(&body, asked.sort, test.filesystem)
			var got []string
			for _, child := range body.Children {
				got = append(got, *child.Path)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("rows %q, want %q", got, test.want)
			}
		})
	}
}

// TestMeasuresAddWhatIsKnown publishes each size as the sum of the values
// the listing records, with the counts of what it leaves out beside it, and
// a null size only where something was counted and none of it is known:
// in a usage report, a usage report's analysis and a path summary.
func TestMeasuresAddWhatIsKnown(t *testing.T) {
	type wire = map[string]any
	partial := wire{"file_count": 3, "size_bytes": 5, "allocated_bytes": 4096, "unsized_files": 1, "unmeasured_entries": 2}
	none := wire{"file_count": 1, "size_bytes": nil, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 1}
	lengths := wire{"file_count": 3, "size_bytes": 5, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 0}

	known := usage.Measure{Objects: 3, Bytes: 5, Unsized: 1, Allocation: usage.Allocation{Bytes: 4096, Known: 2, Missing: 2}}
	unknown := usage.Measure{Objects: 1, Unsized: 1, Allocation: usage.Allocation{Missing: 1}}
	analysis := usageAnalysisMeasures{filesystem: true}
	bucket := usageAnalysisMeasures{}
	for _, test := range []struct {
		name string
		got  any
		want wire
	}{
		{"usage", measureFromDomain(storage.SummaryMeasure{Files: 3, SizeBytes: 5, AllocatedBytes: new(int64(4096)), UnsizedFiles: 1, UnmeasuredEntries: 2}), partial},
		{"usage report of nothing known", measureFromDomain(storage.SummaryMeasure{Files: 1, UnsizedFiles: 1, UnmeasuredEntries: 1}), none},
		{"analysis", analysis.analysisMeasure(known), partial},
		{"analysis of nothing known", analysis.analysisMeasure(unknown), none},
		{"analysis of lengths alone", bucket.analysisMeasure(known), lengths},
		{"summary", patternMeasure(pathshape.Measure{Count: 3, Size: 5, Unsized: 1}), lengths},
		{"summary of nothing known", patternMeasure(pathshape.Measure{Count: 1, Unsized: 1}),
			wire{"file_count": 1, "size_bytes": nil, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 0}},
	} {
		if !sameJSON(t, test.got, test.want) {
			t.Errorf("%s = %+v, want %v", test.name, test.got, test.want)
		}
	}
}

// TestUnpricedBytesAddWhatIsKnown publishes the known lengths of the
// unpriced objects, and null only where none of them has a known length.
func TestUnpricedBytesAddWhatIsKnown(t *testing.T) {
	some := objprice.Unpriced(1, 5).Plus(objprice.Unsized(1))
	if cost := usageCost(&some, 0); cost.UnpricedObjects != 2 || cost.UnpricedBytes == nil || *cost.UnpricedBytes != 5 {
		t.Errorf("one sized and one unsized object unpriced = %+v, want 2 objects and 5 bytes", cost)
	}
	none := objprice.Unsized(1)
	if cost := usageCost(&none, 0); cost.UnpricedObjects != 1 || cost.UnpricedBytes != nil {
		t.Errorf("one unsized object unpriced = %+v, want 1 object and null bytes", cost)
	}
}

// TestLargestFilesAbsentWhereNoLengthIsRecorded leaves the largest files
// out of an analysis of a listing that records no file's length, and gives
// an empty list where lengths are recorded and the filter keeps no file.
func TestLargestFilesAbsentWhereNoLengthIsRecorded(t *testing.T) {
	for _, test := range []struct {
		name   string
		result usage.Result
		want   bool
	}{
		{"no length recorded", usage.Result{Scoped: usage.Measure{Objects: 2, Unsized: 2}, Total: usage.Measure{Objects: 2, Unsized: 2}}, false},
		{"no file kept", usage.Result{Scoped: usage.Measure{Objects: 2, Bytes: 7, Unsized: 1}}, true},
		{"no file", usage.Result{}, true},
	} {
		asked := usageParts{apiv1.UsagePartLargestFiles: true}
		parts, _ := asked.fromDomain(explore.Summary{Panels: explore.UsagePanels{Result: test.result}}, false, nil)
		got := parts.LargestFiles
		if (got != nil) != test.want || got != nil && len(*got) != 0 {
			t.Errorf("%s: largest files = %v, want present %t and empty", test.name, got, test.want)
		}
	}
}

// TestUsageQueryReadsAnInstant reads a usage report's query that holds
// RFC 3339 instants, which the server reads as a request's timestamp:
// with an offset, with nine fractional digits, none rounded, and a date
// for its whole day in UTC.
// The query is the one parameter that filters by time: a parameter by
// another name is unknown.
func TestUsageQueryReadsAnInstant(t *testing.T) {
	backend, _, _, _ := memoryBucketBackend(t, memoryInventory{
		objects: map[string]int64{"a": 1, "b": 1, "c": 1},
		modified: map[string]time.Time{
			"a": time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC),
			"b": time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			"c": time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC),
		},
	})
	client := localClient(t, backend)
	read := func(raw string) (int64, error) {
		t.Helper()
		response, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
			request.URL.RawQuery = raw
			return nil
		})
		if err != nil {
			return 0, err
		}
		if response.JSON200 == nil || response.JSON200.Subtree.FileCount == nil {
			t.Fatalf("%s: %s", raw, response.Body)
		}
		return *response.JSON200.Subtree.FileCount, nil
	}

	for query, want := range map[string]int64{
		"modified:>=2026-03-01T00:00:00Z":                                2, // b, c
		"modified:>=2026-03-01T02:00:00+02:00":                           2, // the same instant, with an offset
		"modified:>=2026-03-01T00:00:00Z modified:<2026-03-02T00:00:00Z": 1, // b
		"modified:<2026-03-01T00:00:00.000000001Z":                       2, // a, b: nine digits, none rounded
		"modified:2026-03-01":                                            1, // b: the day
	} {
		if got, err := read("query=" + url.QueryEscape(query)); err != nil || got != want {
			t.Errorf("%s: %d files, %v; want %d", query, got, err, want)
		}
	}

	// A raw "+" is a space: refused at the term, never read as another
	// instant.
	_, err := read("query=modified:>=2026-03-01T02:00:00+02:00")
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	wantFailureDetails(t, failure, map[string]any{"field": "query", "start": 11, "end": 30})

	_, err = read("modified_at_gte=2026-03-01T00:00:00Z")
	failure = wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if failure.Message() != "unknown query parameter" {
		t.Errorf("modified_at_gte: %q, want unknown query parameter", failure.Message())
	}
}

// TestUsageQueryIsRefusedAsFilterQueryIs refuses a usage report's query
// that cannot be read as the paths query's filter.query is refused, with
// the field query and the position of the fault in characters, and one
// given empty or twice.
func TestUsageQueryIsRefusedAsFilterQueryIs(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, nil)
	for raw, details := range map[string]map[string]any{
		"query=" + url.QueryEscape("ext:bam registered:>now-7d"): {"field": "query", "start": 8, "end": 19},
		"query=" + url.QueryEscape("a:😀 path:x"):                 {"field": "query", "start": 4, "end": 9},
		"query=sigma":           {"field": "query", "start": 0, "end": 5},
		"query=":                {"field": "query"},
		"query=%FF":             {"field": "query"},
		"query=a:b&query=c:d":   {"field": "query"},
		"query=a:b&tag=owner=x": {"field": "tag"},
	} {
		_, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
			request.URL.RawQuery = raw
			return nil
		})
		failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
		wantFailureDetails(t, failure, details)
		if raw == "query=ext%3Abam+registered%3A%3Enow-7d" {
			if want := "query: registered: is of a registered path, not of a file; it is read in a paths query (at character 9)"; failure.Message() != want {
				t.Errorf("message %q, want %q", failure.Message(), want)
			}
		}
	}
}

// newUsageQueryBackend serves a Bucket whose objects fall in every size
// band, one of unknown length; with extensions in either case, behind a
// compression suffix and none; modified on each side of a bound, with
// none and after the listing's end; under paths tagged at two depths, one
// overriding the other, and under none.
func newUsageQueryBackend(t *testing.T) Backend {
	t.Helper()
	day := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	objects := map[string]int64{
		"atlas/empty.txt":       0,
		"atlas/r1.bam":          100,
		"atlas/r2.BAM":          20000,
		"atlas/old/r3.fastq.gz": 2 << 20,
		"atlas/old/notes":       5,
		"orion/big.cram":        100 << 20,
		"orion/future.bam":      300,
		"orion/sub/y.tsv.zst":   1 << 20,
		"loose/x.txt":           16 << 10,
		"loose/unknown.bam":     -1,
	}
	modified := map[string]time.Time{
		"atlas/empty.txt":       day(2026, 3, 1),
		"atlas/r1.bam":          day(2026, 3, 1).Add(-time.Second),
		"atlas/r2.BAM":          day(2026, 3, 2).Add(12 * time.Hour),
		"atlas/old/r3.fastq.gz": day(2025, 6, 1),
		"orion/big.cram":        day(2026, 11, 20),
		"orion/future.bam":      day(2027, 1, 1),
		"orion/sub/y.tsv.zst":   day(2026, 5, 1),
		"loose/x.txt":           day(2026, 3, 1).Add(time.Microsecond),
		"loose/unknown.bam":     day(2026, 4, 1),
	}
	backend, _, _, _ := memoryBucketBackend(t, memoryInventory{objects: objects, modified: modified})

	client := localClient(t, backend)
	off := false
	for path, tags := range map[string]map[string]*string{
		"atlas/":     {"project": new("atlas"), "owner": new("ana")},
		"atlas/old/": {"owner": new("bo")},
		"orion/":     {"project": new("orion")},
	} {
		response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: path, Refresh: &off, Tags: wire.Of(tags)})
		if err != nil || response.StatusCode() >= 300 {
			t.Fatalf("register %s = %v, %v", path, response, err)
		}
	}

	return backend
}
