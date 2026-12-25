// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"net/http"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// fixtureGCSIndexBytes is the smallest measured allowance that admits gcsListing.
const fixtureGCSIndexBytes = 183

// remoteGCSIndexBytes is that allowance for the listing in an object store,
// whose parts are read by their pages.
const remoteGCSIndexBytes = 11_712

func TestImportLimits(t *testing.T) {
	want := seekparquet.Limits{IndexMemory: 256 << 20, ManifestBytes: 16_777_216, Parts: 100_000}
	if limits := importOptions(seekparquet.Limits{}).Limits; limits != want {
		t.Errorf("import limits = %+v, want %+v", limits, want)
	}
}

func TestImportIndexBoundary(t *testing.T) {
	location := swathtest.GCSListing(t)
	swathtest.ServeS3(t, location)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture-gcs"})
	if err != nil {
		t.Fatal(err)
	}

	reader := importListings{limits: &settings{importIndex: remoteGCSIndexBytes}}
	read, err := reader.ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest)
	if err != nil || read.FileCount != 1109 {
		t.Errorf("at the allowance: files = %d, error = %v, want 1109 files", read.FileCount, err)
	}
	reader.limits.importIndex--
	if _, err := reader.ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("one byte below: error = %v, want ErrIndexLimit", err)
	}
}

func TestImportIndexRefusalRecordsNothing(t *testing.T) {
	record := newWiredRecord(t)
	id := record.AddGCSBucket(t, "fixture-gcs")
	location := swathtest.GCSListing(t)
	record.limits.datasets.IndexMemory = fixtureGCSIndexBytes - 1

	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
	if page := record.Inventories(t, ""); page["total"] != float64(0) {
		t.Errorf("listInventories total = %v, want 0", page["total"])
	}
	swathtest.WantError(t, "commitInventory", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "index_too_large", "storage_id": id, "location": nil})
}

func TestImportIndexAllowanceIsPrivate(t *testing.T) {
	ctx := t.Context()
	location := swathtest.GCSListing(t)
	swathtest.ServeS3(t, location)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture-gcs"})
	if err != nil {
		t.Fatal(err)
	}
	reader := importListings{limits: &settings{importIndex: 1}}
	if _, err := reader.ReadListing(ctx, "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("one-byte import: error = %v, want ErrIndexLimit", err)
	}

	folder, err := OpenImportFolder(ctx, location)
	if err != nil {
		t.Fatal(err)
	}
	rooted, release, err := openFolderListingWith(ctx, folder, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := rooted.dataset.CheckSchema(ctx); err != nil {
		t.Errorf("openFolderListing schema: %v", err)
	}

	opened, err := openDataset(ctx, location, nil, nil, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	if err := opened.dataset.CheckSchema(ctx); err != nil {
		t.Errorf("openDataset schema: %v", err)
	}
}
