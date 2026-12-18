// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// A page of a Bucket level in name order gives a registered child folder
// its estimated cost, as a sum of it does: the totals its registration was
// measured with split nothing by storage class, so it is summed, which is
// cheap here, for the estimate, beside those totals.
func TestARegisteredFolderOnAPageHasItsCost(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.offlineBucket(t, "fixture-bucket")
	sizes := map[string]int64{"a/1": 1, "a/2": 2, "b": 3}
	if err := harness.record.importInUse(t.Context(), id.String(), keyListing(t, sizes)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.record.register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	registered, err := harness.record.path(t.Context(), id.String(), "a/")
	if err != nil || registered.Observation == nil || registered.Observation.InventoryID == nil {
		t.Fatalf("registered a/ = %+v, %v, want an observation from the inventory", registered, err)
	}

	page, err := harness.inventories.ListEntries(t.Context(), id, "", storage.EntriesRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Items {
		if string(entry.Key) != "a/" {
			continue
		}
		if entry.Registration == nil || entry.Subtree == nil || entry.Subtree.Files != 2 || entry.Cost == nil {
			t.Errorf("a/ = %+v, want its 2 files and their estimated cost", entry)
		}
		return
	}
	t.Fatalf("no a/ on %+v", page.Items)
}
