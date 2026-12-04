// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// An empty file of a Filesystem listing records 0 bytes on disk, a
// measured zero. Beside an entry with none, as the root's own in a listing
// of the whole storage, the space on disk is 0 with that entry left out,
// in the receipt, the group partition, an entry page and a settled figure.
func TestAMeasuredZeroIsKnown(t *testing.T) {
	ctx := t.Context()
	device := uint64(7)
	empty := measuredEntry("a", 0, &device, 1, 1, false)

	figures, err := tallyListing(ctx, wholeWalk{reversedInventory{entries: []listing.Entry{empty}}}, true, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := knownAllocation(figures, figures.leftOut.UnmeasuredEntries+1); got == nil || *got != 0 {
		t.Errorf("receipt space on disk = %v, want 0", deref(got))
	}

	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{""}, Matches: []string{""}}
	own, err := groupListing(ctx, id, selection, reversedInventory{entries: []listing.Entry{empty}}, nil, "", nil, 0, false, false)
	if root := own[""]; err != nil || root.AllocatedBytes == nil || *root.AllocatedBytes != 0 || root.UnmeasuredEntries != 1 {
		t.Errorf("group root = (%+v, %v), want 0 bytes and 1 unmeasured entry", root, err)
	}

	folder := measuredEntry("h/", 0, &device, 1, 2, false)
	folder.AllocatedBytes = nil
	inventory := reversedInventory{entries: []listing.Entry{folder, measuredEntry("h/a", 0, &device, 1, 3, false)}}
	page, _ := inventory.Page(ctx, listing.PageRequest{Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, nil)
	if err != nil || totals[0] == nil || totals[0].Bytes == nil || *totals[0].Bytes != 0 || totals[0].UnmeasuredEntries != 1 {
		t.Errorf("entry page h = (%+v, %v), want 0 bytes and 1 unmeasured entry", totals, err)
	}

	zero := func(row listing.Entry) listing.Entry {
		row.AllocatedBytes = new(int64)
		return row
	}
	hidden := tallied(t, listedRows{zero(fileRow("p/f/a", 0, settleOld))}, false)
	root := savedDirectory(1, 0, 0, settleOld)
	root.Stats.UnmeasuredEntries = 1
	settled, err := settleSaved(root, settleVersion, unreadGaps{}, hidden, tallied(t, listedRows{zero(fileRow("p/f/b", 0, settleOld))}, false), "")
	if err != nil || settled.Stats.AllocatedBytes == nil || *settled.Stats.AllocatedBytes != 0 {
		t.Errorf("settled root = (%+v, %v), want 0 bytes on disk", settled.Stats, err)
	}
	// Without a file, whether a directory's own zero remains is not in
	// the rows' sums: the root is measured again.
	folders := tallied(t, listedRows{zero(dirRow("p/f/"))}, false)
	bare := savedDirectory(0, 0, 0, settleOld)
	bare.Stats.UnmeasuredEntries = 1
	if settled, err := settleSaved(bare, settleVersion, unreadGaps{}, folders, folders, ""); !errors.Is(err, errNothingMeasured) {
		t.Errorf("settled root without a file = (%+v, %v), want it measured again", settled.Stats, err)
	}
}

// A folder with no row of its own, as the folder of a listing of its own
// rows presented as a child of its parent, has its own blocks left out
// once; a folder the listing has a row for does not.
func TestEntryPageCountsAFolderWithoutItsRow(t *testing.T) {
	ctx := t.Context()
	device := uint64(7)
	inventory := reversedInventory{entries: []listing.Entry{
		measuredEntry("a", 4096, &device, 1, 1, false),
		measuredEntry("h/", 512, &device, 1, 2, false),
	}}
	for _, test := range []struct {
		key        string
		bytes      int64
		unmeasured int64
	}{
		{"", 4096 + 512, 1},
		{"h/", 512, 0},
	} {
		page := []listing.Entry{{Key: []byte(test.key), Kind: listing.KindDir}}
		totals, err := directoryMeasures(ctx, ctx, inventory, page, nil)
		if err != nil || totals[0] == nil {
			t.Fatalf("%q = (%+v, %v)", test.key, totals, err)
		}
		if got := totals[0]; got.Bytes == nil || *got.Bytes != test.bytes || got.UnmeasuredEntries != test.unmeasured {
			t.Errorf("%q = %+v (bytes %v), want %d bytes and %d unmeasured entries", test.key, got, deref(got.Bytes), test.bytes, test.unmeasured)
		}
	}
}

// A listing of one folder's own rows has no row for the folder, which is
// one unmeasured entry of its nearest registered owner, the root's own
// entry none: the root is not in the listing's scope.
func TestGroupChargesAFolderListingsMissingRowOnce(t *testing.T) {
	device := uint64(7)
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	entries := []listing.Entry{measuredEntry("a", 4096, &device, 1, 1, false)}
	for _, test := range []struct {
		name    string
		matches []string
		want    map[string]int64
	}{
		{"root owns the folder", []string{""}, map[string]int64{"": 1}},
		{"folder registered", []string{"", "lab"}, map[string]int64{"": 0, "lab": 1}},
	} {
		selection := storage.GroupInventory{Paths: test.matches, Matches: test.matches, Handle: storage.InventoryHandleRecord{ScopePrefix: "lab"}}
		own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries}, nil, "", nil, 0, false, false)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range test.want {
			if got := own[path]; got == nil || got.UnmeasuredEntries != want {
				t.Errorf("%s: %q = %+v, want %d unmeasured entries", test.name, path, got, want)
			}
		}
	}
}

// summarized is an inventory whose Summarize answers with summaries.
type summarized struct {
	swathsource.Inventory
	summaries []listing.TargetSummary
}

func (inventory summarized) Summarize(context.Context, []listing.Target, listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	return inventory.summaries, listing.Evidence{}, nil
}

// Sizes whose sum overflows refuse a Bucket's entry page, as they refuse
// a refresh, rather than show the prefix with no size and nothing left out.
func TestBucketEntryPageRefusesAnOverflowingPrefix(t *testing.T) {
	entries := []listing.Entry{{Key: []byte("p/"), Kind: listing.KindPrefix}}
	overflow := []*listing.TargetSummary{{Entries: 2, BytesOverflow: true, Complete: true}}
	items, err := bucketInventoryChildren(t.Context(), summarized{summaries: make([]listing.TargetSummary, 1)}, storage.BucketChildrenRequest{}, entries, overflow)
	if !errors.Is(err, errRefusedInventory) {
		t.Fatalf("page = (%+v, %v), want the inventory refused", items, err)
	}
}
