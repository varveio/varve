// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/swathtest"
)

// TestReceivedListingIsCountedWithItsWorkers counts a listing of two row
// groups or more: a received one, opened as recorded with its walks
// bounded to receivedWalkWorkers, is read in at most that many ranges at
// once, however many a count asks for (here bounded to one, which the
// listing's row groups would exceed); a managed one in as many as asked,
// up to its row groups.
func TestReceivedListingIsCountedWithItsWorkers(t *testing.T) {
	handle := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	for _, received := range []bool{false, true} {
		handle.Managed, handle.Received = !received, received
		opened, err := openRecordedDataset(t.Context(), handle, nil, DatasetReads{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = opened.Close() })
		want := 2
		if received {
			if opened.walkWorkers != receivedWalkWorkers {
				t.Fatalf("a received listing opens with %d walk workers, want %d", opened.walkWorkers, receivedWalkWorkers)
			}
			opened.walkWorkers, want = 1, 1
		}

		listing, err := newOrderedListing(opened.dataset, opened.walkWorkers)
		if err != nil {
			t.Fatal(err)
		}
		ranges, err := listing.Ranges(t.Context(), 64)
		if err != nil {
			t.Fatal(err)
		}
		if len(ranges) < 1 || received && len(ranges) != want || !received && len(ranges) < want {
			t.Errorf("received %v: the listing is read in %d ranges, want %d", received, len(ranges), want)
		}
	}
}

// TestOrderedListingIsOfCurrentObjects takes every schema swath registers and
// counts only those whose rows are a Bucket's current objects. It calls
// newOrderedListing itself: the exported readers count Buckets alone, and
// refuse a listing of another schema before this check.
func TestOrderedListingIsOfCurrentObjects(t *testing.T) {
	want := map[reader.SchemaID]bool{
		reader.S3ObjectsV1:      true,
		reader.GCSObjectsV1:     true,
		reader.AzureObjectsV1:   true,
		reader.VercelObjectsV1:  true,
		reader.S3VersionsV1:     false,
		reader.GCSGenerationsV1: false,
		reader.AzureVersionsV1:  false,
		reader.LocalV1:          false,
		reader.HDFSEntriesV1:    false,
		reader.ExternalV1:       false,
	}
	for _, schema := range reader.SchemaIDs() {
		counted, known := want[schema]
		if !known {
			t.Errorf("%s: no expected answer", schema)
			continue
		}
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		swathtest.EditManifest(t, directory, func(manifest map[string]any) { manifest["schema_id"] = string(schema) })

		if _, err := newOrderedListing(swathtest.OpenSnapshot(t, directory, ""), 0); (err == nil) != counted {
			t.Errorf("%s: %v, want it counted %t", schema, err, counted)
		}
	}
}
