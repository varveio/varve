// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testwalk

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/varveio/swath/reader/listing"
)

// TestListingLendsEveryEntryOnceOutOfOrder walks ten entries and a place:
// each comes once, in several batches, out of key order, and what a batch
// lent is overwritten once emit returns. An error ends the walk.
func TestListingLendsEveryEntryOnceOutOfOrder(t *testing.T) {
	var walk Listing
	for i := range 10 {
		walk.Entries = append(walk.Entries, listing.Entry{Key: fmt.Appendf(nil, "k%d", i), Kind: listing.KindObject, Size: new(int64(i))})
	}
	walk.Unread = []listing.Unread{{Key: []byte("locked/"), Reason: listing.ErrAuth}}

	var mu sync.Mutex
	var keys []string
	var kept [][]byte
	batches := 0
	summary, err := walk.Walk(t.Context(), Concurrent(listing.WalkRequest{}), func(batch listing.WalkBatch) error {
		mu.Lock()
		defer mu.Unlock()
		batches++
		for _, entry := range batch.Entries {
			keys = append(keys, string(entry.Key))
			kept = append(kept, entry.Key)
		}
		return nil
	})
	if err != nil || summary.Entries != 10 || summary.Unread != 1 || summary.Complete {
		t.Fatalf("summary %+v, err %v; want 10 entries, a place, incomplete", summary, err)
	}
	if batches < 4 || len(keys) != 10 || slices.IsSorted(keys) || len(slices.Compact(slices.Sorted(slices.Values(keys)))) != 10 {
		t.Fatalf("%d batches of keys %q; want each key once, out of order, in several", batches, keys)
	}
	for _, key := range kept {
		if len(bytes.Trim(key, "\xff")) != 0 {
			t.Fatalf("lent key %q not overwritten after emit returned", key)
		}
	}

	stop := errors.New("stop")
	walk.StopAfter, walk.Err = 2, stop
	calls := 0
	summary, err = walk.Walk(t.Context(), listing.WalkRequest{}, func(listing.WalkBatch) error { calls++; return nil })
	if err != stop || calls != 2 {
		t.Fatalf("stopped walk: %d calls, err %v; want 2 and %v", calls, err, stop)
	}
	walk.StopAfter = 0
	calls = 0
	if _, err := walk.Walk(t.Context(), listing.WalkRequest{}, func(listing.WalkBatch) error { calls++; return stop }); err != stop || calls != 1 {
		t.Fatalf("emit failing: %d calls, err %v; want 1 and %v", calls, err, stop)
	}
}
