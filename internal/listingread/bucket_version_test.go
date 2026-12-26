// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

type bucketRecord struct {
	swathtest.BucketRecord
	limits listingread.TestLimits
}

func newBucketRecord(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	var limits listingread.TestLimits
	return bucketRecord{
		BucketRecord: swathtest.NewBucketRecord(t, openBackendWithLimits(&limits), objects, registered...),
		limits:       limits,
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
		record.Store.Put("a/b/more", 53, "STANDARD")
		store := record.Lister.Store
		before := record.Handle(t)
		files := swathtest.FolderFiles(t, before.Location)

		binding, err := store.InventoryListingBinding(ctx, record.ID)
		if err != nil {
			t.Fatal(err)
		}
		resolver := listingread.NewTestRefreshResolver(t, store, listingread.TestLimits{}, nil, nil, nil)
		src, writer, observer, err := listingread.ResolveVersionObserverForTest(ctx, resolver, record.ID, binding)
		if err != nil {
			t.Fatal(err)
		}
		if closer, ok := src.(interface{ Close() error }); ok {
			t.Cleanup(func() { _ = closer.Close() })
		}
		observer.SetBucketWalkRefused()

		inUse, ok, err := store.InventoryInUse(ctx, record.ID)
		if err != nil || !ok {
			t.Fatalf("inventory in use = %v, %v", ok, err)
		}
		captured, err := writer.CaptureRange(ctx, record.ID, "a/b/", inUse, storage.CaptureWhole)
		if captured || err != nil || !listingread.IsWalkRefusedErr(observer.Declined()) || observer.HasBucketCapture() {
			t.Fatalf("CaptureRange = %v, %v (declined: %v, capture %v), want it declined for walk refused with nothing armed", captured, err, observer.Declined(), observer.HasBucketCapture())
		}

		results, err := src.ObserveMany(ctx, observation.Target{Path: "a/b/"}, []string{"a/b/"}, observation.Limits{})
		if err != nil || len(results) != 1 || results[0].Result.Stats == nil || results[0].Result.Stats.Count != 4 {
			t.Fatalf("the plain read of a/b/ = %+v, %v; want its 4 objects", results, err)
		}
		if prepared, err := writer.PrepareVersion(ctx, storage.PathRead{StorageID: record.ID, Path: "a/b/"}, nil); prepared != nil || err != nil {
			t.Fatalf("PrepareVersion = %+v, %v; want no version", prepared, err)
		}
		record.KeptAsItWas(t, before, files)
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
	record.Store.Put("a/b/more", 53, "STANDARD")
	before := record.Handle(t)
	files := swathtest.FolderFiles(t, before.Location)

	prepared, observer := driveVersion(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, "a/b/", nil, func(read *storage.PathRead) { read.LeftOut = true })
	if prepared != nil || !listingread.IsReadNotWholeErr(observer.Declined()) {
		t.Fatalf("drive = (%v, declined %v), want it declined for read not whole", prepared, observer.Declined())
	}
	if written, manifests := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); manifests != 1 {
		t.Fatalf("swath added %v, %d of them manifests, want the manifest of one version written and then declined", written, manifests)
	}
	if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
}
