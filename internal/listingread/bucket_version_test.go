// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// bucketRecord is a record with the S3 Bucket lake, read live at store,
// anonymously, with its registered paths and a managed inventory in use.
type bucketRecord struct {
	lister *listerRecord
	store  *testobjectstore.Store
	id     extid.StorageID
}

// newBucketRecord adds lake over a store holding objects, registers each
// of registered with the tag team=keep, and makes a managed inventory of
// lake, which completes in use.
func newBucketRecord(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	for _, key := range slices.Sorted(maps.Keys(objects)) {
		store.Put(key, objects[key].Size, objects[key].Class)
	}
	return newBucketRecordOn(t, store, registered...)
}

// newBucketRecordOn is newBucketRecord over a store that holds its
// objects already, which another record may read too.
func newBucketRecordOn(t *testing.T, store *testobjectstore.Store, registered ...string) bucketRecord {
	t.Helper()
	record := bucketRecord{lister: newListerRecord(t), store: store}
	body := `{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	status, added := record.lister.serve(http.MethodPost, "/api/v1/storage", body)
	if status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}
	record.id = id

	for _, path := range registered {
		record.register(t, path)
	}
	record.list(t)
	return record
}

func (record bucketRecord) register(t *testing.T, path string) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}, "refresh": false}`, path)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

// list makes a managed listing of the whole Bucket, which completes in
// use, and answers its ID.
func (record bucketRecord) list(t *testing.T) string {
	t.Helper()
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/inventories", "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := swathtest.At(answer, "inventory.id").(string)
	if ended := record.lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

func (record bucketRecord) handle(t *testing.T) storage.InventoryHandleRecord {
	t.Helper()
	handle, attached, err := record.lister.store.GetInventoryHandle(t.Context(), record.id)
	if err != nil || !attached {
		t.Fatalf("handle = %v, %v", attached, err)
	}
	return handle
}

// keptAsItWas fails unless the inventory in use is still at before's
// version and its folder holds files, no more.
func (record bucketRecord) keptAsItWas(t *testing.T, before storage.InventoryHandleRecord, files map[string]bool) {
	t.Helper()
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 || !after.PublishedAt.Equal(before.PublishedAt) {
		t.Errorf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if written, _ := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); len(written) != 0 {
		t.Errorf("written into the inventory's folder: %v", written)
	}
}

// TestBucketPrefixRefreshLeavesAStoreThatRefusesWalksAlone: a Bucket
// whose live walk swath refuses, a Cloudflare R2 bucket by its endpoint,
// takes no capture, though its inventory in use is managed: the read is
// the plain walk's to answer or refuse, as without an inventory, and
// nothing is written into the inventory's folder.
func TestBucketPrefixRefreshLeavesAStoreThatRefusesWalksAlone(t *testing.T) {
	t.Run("bound by its endpoint", func(t *testing.T) {
		resolver := listingread.NewUnboundBucketResolverForTest(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
			return &walkLister{}, nil
		})
		for endpoint, want := range map[string]bool{
			"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com": true,
			"https://s3.us-west-004.backblazeb2.com":                            false,
		} {
			configuration := storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: endpoint, Name: "example", Options: map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "true"}}
			walkRefused, err := listingread.BindBucketWalkRefusedForTest(t.Context(), resolver, extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, configuration)
			if err != nil || walkRefused != want {
				t.Errorf("%s: bound with walkRefused %v, %v; want %v", endpoint, walkRefused, err, want)
			}
		}
	})

	t.Run("takes no capture", func(t *testing.T) {
		ctx := t.Context()
		record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
		record.store.Put("a/b/more", 53, "STANDARD")
		store := record.lister.store
		before := record.handle(t)
		files := swathtest.FolderFiles(t, before.Location)

		binding, err := store.InventoryListingBinding(ctx, record.id)
		if err != nil {
			t.Fatal(err)
		}
		resolver := listingread.NewTestRefreshResolver(t, store, listingread.TestLimits{}, nil, nil, nil)
		src, writer, observer, err := listingread.ResolveVersionObserverForTest(ctx, resolver, record.id, binding)
		if err != nil {
			t.Fatal(err)
		}
		if closer, ok := src.(interface{ Close() error }); ok {
			t.Cleanup(func() { _ = closer.Close() })
		}
		observer.SetBucketWalkRefused()

		inUse, ok, err := store.InventoryInUse(ctx, record.id)
		if err != nil || !ok {
			t.Fatalf("inventory in use = %v, %v", ok, err)
		}
		captured, err := writer.CaptureRange(ctx, record.id, "a/b/", inUse, storage.CaptureWhole)
		if captured || err != nil || !listingread.IsWalkRefusedErr(observer.Declined()) || observer.HasBucketCapture() {
			t.Fatalf("CaptureRange = %v, %v (declined: %v, capture %v), want it declined for walk refused with nothing armed", captured, err, observer.Declined(), observer.HasBucketCapture())
		}

		results, err := src.ObserveMany(ctx, observation.Target{Path: "a/b/"}, []string{"a/b/"}, observation.Limits{})
		if err != nil || len(results) != 1 || results[0].Result.Stats == nil || results[0].Result.Stats.Count != 4 {
			t.Fatalf("the plain read of a/b/ = %+v, %v; want its 4 objects", results, err)
		}
		if prepared, err := writer.PrepareVersion(ctx, storage.PathRead{StorageID: record.id, Path: "a/b/"}, nil); prepared != nil || err != nil {
			t.Fatalf("PrepareVersion = %+v, %v; want no version", prepared, err)
		}
		record.keptAsItWas(t, before, files)
	})
}

// TestBucketPrefixRefreshDeclinesAReadThatLeftSomethingOut: a read of a
// prefix that says it left something out takes no version, though swath
// wrote one during its walk, and the observer says why (errReadNotWhole).
// No walk of a Bucket that swath writes in whole leaves anything out
// today, so the read says it here; a walk swath refused before it wrote
// anything is TestBucketPrefixRefreshFallsBackToFiguresAlone's.
func TestBucketPrefixRefreshDeclinesAReadThatLeftSomethingOut(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
	record.store.Put("a/b/more", 53, "STANDARD")
	before := record.handle(t)
	files := swathtest.FolderFiles(t, before.Location)

	prepared, observer := driveVersion(t, record.lister, record.id, "a/b/", nil, func(read *storage.PathRead) { read.LeftOut = true })
	if prepared != nil || !listingread.IsReadNotWholeErr(observer.Declined()) {
		t.Fatalf("drive = (%v, declined %v), want it declined for read not whole", prepared, observer.Declined())
	}
	if written, manifests := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); manifests != 1 {
		t.Fatalf("swath added %v, %d of them manifests, want the manifest of one version written and then declined", written, manifests)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
}
