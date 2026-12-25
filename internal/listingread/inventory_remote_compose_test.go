// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
)

// TestWarmRemoteInventoryRefusesAReplacedPart replaces a part under an open
// remote inventory: the next page that reads it from storage is refused with
// the recovery, as a refresh is, and the inventory is evicted.
func TestWarmRemoteInventoryRefusesAReplacedPart(t *testing.T) {
	ctx := context.Background()
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	if _, err := listingread.AttachBucketHandleForTest(ctx, harness.database, id, "s3://datasets/run/"); err != nil {
		t.Fatal(err)
	}
	if _, err := contentsPage(harness, id, "a/c/", 10, nil); err != nil {
		t.Fatal(err)
	}
	if listingread.BrowserOpenCountForTest(harness.source) != 1 {
		t.Fatal("the first page left no open inventory")
	}

	remote.Replace("data/part-00001.parquet", nil, `"replacement"`)
	_, err := contentsPage(harness, id, "deep/", 10, nil)
	swathtest.AssertUnusableInventory(t, err)
	if count := listingread.BrowserOpenCountForTest(harness.source); count != 0 {
		t.Fatalf("open inventories after a refused read = %d, want the inventory evicted", count)
	}
}
