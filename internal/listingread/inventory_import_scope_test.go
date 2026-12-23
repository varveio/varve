// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

func TestReopenBucketPrefixChecksRecordedScope(t *testing.T) {
	dataset := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	ctx := t.Context()
	opened, err := openDataset(ctx, dataset, nil, nil, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	metadata := opened.dataset.Metadata()
	handle := storage.InventoryHandleRecord{
		Location: dataset, ScopePrefix: "lab/",
		PublishedAt: *metadata.PublishedAt, ManifestSHA256: ManifestSHA256(metadata),
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	source := bucketInventorySource(storage.BucketProviderGCS, "", "fixture-gcs")
	reopened, err := reopenSwathListing(ctx, handle, source, nil, DatasetReads{})
	if err != nil {
		t.Fatalf("reopen recorded prefix: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	handle.ScopePrefix = "other/"
	if reopened, err := reopenSwathListing(ctx, handle, source, nil, DatasetReads{}); err == nil {
		_ = reopened.Close()
		t.Fatal("reopened lab/ as other/")
	}
}
