// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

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
