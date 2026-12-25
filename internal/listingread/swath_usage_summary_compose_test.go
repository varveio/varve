// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// countedSummaries counts the Summarize calls of an inventory.
type countedSummaries struct {
	swathsource.Inventory
	calls *int
}

func (inventory countedSummaries) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	*inventory.calls++
	return inventory.Inventory.Summarize(ctx, targets, options)
}

// A Bucket's usage report from its attached inventory counts its path
// with Summarize. The fixture holds fewer objects than SummaryTargetRows
// for each target, so its report is then scanned, its folder marker
// included; a panel's is scanned without a Summarize.
func TestBucketUsageSummarizesItsInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	calls := 0
	listingread.SetOpenInventoryForTest(harness.source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return countedSummaries{inventory, &calls}, err
	})

	summary, err := harness.inventories.Summarize(t.Context(), id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || summary.Subtree.Files != 1109 || summary.Subtree.SizeBytes != 606685 || summary.FolderMarkers != 1 {
		t.Fatalf("%d Summarize calls, subtree %+v, %d folder markers; want the root's alone, and the fixture's 1109 objects, 606685 bytes and one marker", calls, summary.Subtree, summary.FolderMarkers)
	}

	calls = 0
	if _, err := harness.inventories.Summarize(t.Context(), id, "", explore.UsageQuery{Depth: 1, Parts: usage.PartSizes}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("a report with a panel made %d Summarize calls, want a scan", calls)
	}
}
