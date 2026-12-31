// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// fixtureGCSIndexBytes is the smallest measured allowance that admits gcsListing.
const fixtureGCSIndexBytes = 183

func TestImportIndexRefusalCompletesNothing(t *testing.T) {
	record := newWiredRecord(t)
	id := record.AddGCSBucket(t, "fixture-gcs")
	location := swathtest.GCSListing(t)
	record.limits.SetDatasetIndexMemory(fixtureGCSIndexBytes - 1)

	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
	if page := record.Inventories(t, "status=completed"); page["total"] != float64(0) {
		t.Errorf("listInventories total = %v, want 0", page["total"])
	}
	swathtest.WantImportFailed(t, "commitInventory", status, answer, map[string]any{"reason": "index_too_large", "storage_id": id, "location": nil})
}
