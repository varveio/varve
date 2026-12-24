// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"net/http"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// fixtureGCSIndexBytes is the smallest measured allowance that admits gcsListing.
const fixtureGCSIndexBytes = 183

func TestImportIndexCeilingLocal(t *testing.T) {
	var allowance int64
	openFolder := func(_ context.Context, folder *ImportFolder, options seekparquet.OpenOptions) (*swathListing, func(), error) {
		allowance = options.Limits.IndexMemory
		return nil, func() { _ = folder.Close() }, nil
	}

	_, release, err := openImportListingWith(t.Context(), t.TempDir(), seekparquet.Limits{}, openFolder, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if allowance != 256<<20 {
		t.Errorf("local opener index allowance = %d bytes, want 256 MiB", allowance)
	}
}

func TestImportIndexCeilingRemote(t *testing.T) {
	var allowance int64
	openRemote := func(_ context.Context, _ string, _ []byte, _ *objfile.ByteCache, options seekparquet.OpenOptions) (*swathListing, error) {
		allowance = options.Limits.IndexMemory
		return nil, nil
	}

	_, release, err := openImportListingWith(t.Context(), "gs://fixture-gcs/listing", seekparquet.Limits{}, nil, openRemote)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if allowance != 256<<20 {
		t.Errorf("remote opener index allowance = %d bytes, want 256 MiB", allowance)
	}
}

func TestImportIndexBoundary(t *testing.T) {
	location := swathtest.GCSListing(t)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Name: "fixture-gcs"})
	if err != nil {
		t.Fatal(err)
	}

	reader := importListings{limits: &settings{importIndex: fixtureGCSIndexBytes}}
	read, err := reader.ReadListing(t.Context(), location, binding)
	if err != nil || read.FileCount != 1109 {
		t.Errorf("at the allowance: files = %d, error = %v, want 1109 files", read.FileCount, err)
	}
	reader.limits.importIndex--
	if _, err := reader.ReadListing(t.Context(), location, binding); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("one byte below: error = %v, want ErrIndexLimit", err)
	}
}

func TestImportIndexRefusalRecordsNothing(t *testing.T) {
	record := newWiredRecord(t)
	id := record.AddGCSBucket(t, "fixture-gcs")
	location := swathtest.GCSListing(t)
	record.limits.importIndex = fixtureGCSIndexBytes - 1

	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
	if page := record.Inventories(t, ""); page["total"] != float64(0) {
		t.Errorf("listInventories total = %v, want 0", page["total"])
	}
	swathtest.WantError(t, "importInventory", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "index_too_large", "storage_id": id, "location": location})
}

func TestImportIndexAllowanceIsPrivate(t *testing.T) {
	ctx := t.Context()
	location := swathtest.GCSListing(t)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Name: "fixture-gcs"})
	if err != nil {
		t.Fatal(err)
	}
	reader := importListings{limits: &settings{importIndex: 1}}
	if _, err := reader.ReadListing(ctx, location, binding); !errors.Is(err, storage.ErrIndexLimit) {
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
