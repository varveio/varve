// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// unreadInventory is pageInventory whose listing may lack entries: unread
// of them where it counts them, others where incomplete.
type unreadInventory struct {
	pageInventory
	unread     int64
	incomplete bool
}

func (p *unreadInventory) ListBucketChildren(ctx context.Context, bucket storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	result, err := p.pageInventory.ListBucketChildren(ctx, bucket, req)
	result.UnreadEntries, result.Incomplete = p.unread, p.incomplete
	return result, err
}

func (p *unreadInventory) ListSortableLevel(ctx context.Context, bucket storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	return p.ListBucketChildren(ctx, bucket, req)
}

// A page of a Bucket level from an inventory that may lack entries says
// so, in name order, which reads the page alone, and in any other order,
// which reads the level whole: with the count where the listing has one.
func TestBucketPagesOfAnIncompleteInventory(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	for _, inventory := range []*unreadInventory{{unread: 3}, {incomplete: true}} {
		inventory.manifest = "m"
		service := newTestService(inventory, Readers{Buckets: inventory}, nil)
		for _, sort := range []EntrySort{EntrySortName, EntrySortKind} {
			page, err := service.ListEntries(t.Context(), id, "", EntriesRequest{Sort: sort, Limit: 10})
			if err != nil || page.UnreadEntries != inventory.unread || page.ExcludedBelow != inventory.incomplete {
				t.Errorf("unread %d, incomplete %t, sort %s: page unread %d, excluded %t, %v", inventory.unread, inventory.incomplete, sort, page.UnreadEntries, page.ExcludedBelow, err)
			}
		}
	}
}
