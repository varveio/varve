// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	openapi "github.com/oapi-codegen/runtime/types"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

// memoryInventory is a Bucket's inventory listing held in memory, its keys
// and sizes, which the usage report engine itself counts.
type memoryInventory struct {
	objects     map[string]int64
	classes     map[string]string
	modified    map[string]time.Time
	publishedAt time.Time
}

func (inventory memoryInventory) BucketUsage(ctx context.Context, _ storage.BucketRecord, request storage.StorageUsageRequest) (usage.Result, usage.Run, error) {
	run := usage.Run{Objects: inventory, ID: "manifest", PublishedAt: inventory.publishedAt}
	result, err := usage.Compute(ctx, run, request.Usage)
	return result, run, err
}

func (inventory memoryInventory) InventoryBucketObject(_ context.Context, _ extid.StorageID, _ storage.BucketRecord, key string, _ storage.InventoryHandleRecord) (storage.InventoryObject, error) {
	size, ok := inventory.objects[key]
	if !ok {
		return storage.InventoryObject{}, nil
	}

	return storage.InventoryObject{Exact: &storage.EntryExact{SizeBytes: &size}}, nil
}

func (memoryInventory) FilesystemUsage(context.Context, storage.FilesystemRecord, storage.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("no Filesystem inventory")
}

func (inventory memoryInventory) ScanBatches(_ context.Context, prefix []byte, _ int, fn func(usage.Batch) error) error {
	batch := memoryBatch{}
	for key := range inventory.objects {
		if bytes.HasPrefix([]byte(key), prefix) {
			batch.keys = append(batch.keys, key)
		}
	}
	slices.Sort(batch.keys)
	for _, key := range batch.keys {
		batch.sizes = append(batch.sizes, inventory.objects[key])
		batch.classes = append(batch.classes, inventory.classes[key])
		batch.modified = append(batch.modified, inventory.modified[key])
	}

	return fn(batch)
}

type memoryBatch struct {
	keys     []string
	sizes    []int64
	classes  []string
	modified []time.Time
}

func (batch memoryBatch) Len() int         { return len(batch.keys) }
func (batch memoryBatch) Key(i int) []byte { return []byte(batch.keys[i]) }
func (batch memoryBatch) Size(i int) int64 { return batch.sizes[i] }

// LastModified is the object's time, none when it has the zero time.
func (batch memoryBatch) LastModified(i int) (int64, bool) {
	at := batch.modified[i]
	return at.UnixMicro(), !at.IsZero()
}
func (batch memoryBatch) StorageClass(i int) ([]byte, bool) {
	class := batch.classes[i]
	return []byte(class), class != ""
}
func (memoryBatch) Kind(int) ([]byte, bool)     { return nil, false }
func (memoryBatch) Identity(int) usage.Identity { return usage.Identity{} }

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
		StorageID:   bucket.String(),
		Path:        "atlas/",
		Kind:        &prefix,
		InventoryID: new(extid.NewInventoryID(inventory).String()),
		ObservedAt:  wire.Time{Time: finished},
		Subtree:     measure(5, 9124),
		Coverage:    apiv1.CoverageFull,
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

// memoryBucketClient serves the S3 Bucket archive, in us-east-1, whose
// inventory in use, of a complete listing, holds objects.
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
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	inventory := extid.Payload{1, 2, 3}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	manifest := strings.Repeat("a", 64)
	_, _, err := record.backend.Store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: published,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: finished, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.backend.Store, id: bucket, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ManifestSHA256: manifest, ListingFinishedAt: &finished}}
	objects.publishedAt = published
	service := storage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: objects}, nil, nil)

	return Backend{Service: service, Store: record.backend.Store}, bucket, inventory, finished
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
		Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region,
	})
	inventory, listedAt, manifest := extid.Payload{1, 2, 3}, time.Now().UTC(), strings.Repeat("a", 64)
	_, _, err := record.backend.Store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: listedAt,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: listedAt, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.backend.Store, id: bucket, handle: storage.InventoryHandleRecord{
		InventoryID: &inventory, PublishedAt: listedAt, ManifestSHA256: manifest, ListingFinishedAt: &listedAt,
	}}
	source := objectWithoutLengthInventory{}
	service := storage.New(repository, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)
	client := localClient(t, Backend{Service: service, Store: record.backend.Store})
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
	storage.StorageUsageSource
}

func (objectWithoutLengthInventory) InventoryBucketObject(_ context.Context, _ extid.StorageID, _ storage.BucketRecord, key string, _ storage.InventoryHandleRecord) (storage.InventoryObject, error) {
	if key != "no-length" {
		return storage.InventoryObject{}, nil
	}
	return storage.InventoryObject{Exact: &storage.EntryExact{}, Class: "STANDARD"}, nil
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
// shows them: by space on disk in a Filesystem and by length in a Bucket.
func TestUsageSizeOrdersByTheShownFigure(t *testing.T) {
	children := func() []apiv1.UsageChild {
		return []apiv1.UsageChild{
			{Path: new("long/"), Subtree: apiv1.Measure{SizeBytes: new(int64(1000)), AllocatedBytes: new(int64(4096))}},
			{Path: new("dense/"), Subtree: apiv1.Measure{SizeBytes: new(int64(10)), AllocatedBytes: new(int64(8192))}},
		}
	}
	for filesystem, want := range map[bool]string{true: "dense/", false: "long/"} {
		body := apiv1.PathUsage{Children: children()}
		sortUsage(&body, apiv1.UsageSortSize, filesystem)
		if got := *body.Children[0].Path; got != want {
			t.Errorf("filesystem %t: first row %s, want %s", filesystem, got, want)
		}
	}
}
