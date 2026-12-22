// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// reversedInventory is a Filesystem listing in memory, entries in key
// order. As swath's view does, a Walk with one worker hands them over in
// key order, as a refresh reads them; any other hands them over one at a
// time from the largest key, an order a parallel walk may take.
type reversedInventory struct {
	swathsource.Inventory
	entries []listing.Entry
}

func (inventory reversedInventory) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	for step := range inventory.entries {
		index := len(inventory.entries) - 1 - step
		if request.Workers == 1 {
			index = step
		}
		entry := inventory.entries[index]
		if !bytes.HasPrefix(entry.Key, request.Prefix) {
			continue
		}
		if err := emit(listing.WalkBatch{Entries: []listing.Entry{entry}}); err != nil {
			return listing.WalkSummary{}, err
		}
	}
	return listing.WalkSummary{}, nil
}

func (inventory reversedInventory) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, entry := range inventory.entries {
		name, under := bytes.CutPrefix(entry.Key, request.Prefix)
		if under && len(name) > 0 && !bytes.Contains(bytes.TrimSuffix(name, []byte("/")), []byte("/")) && len(page.Entries) < request.Limit {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, nil
}

func (inventory reversedInventory) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	for _, entry := range inventory.entries {
		if string(entry.Key) == string(key) || string(entry.Key) == string(key)+"/" {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	return listing.LookupResult{}, nil
}

func (inventory reversedInventory) Close() error {
	return nil
}

// measuredEntry is a row of a listing kept to one filesystem: a directory
// when key ends in "/", else a file with links names, of inode, dated
// unless undated.
func measuredEntry(key string, allocated int64, device *uint64, links uint32, inode uint64, undated bool) listing.Entry {
	modified := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(len(key)) * time.Hour)
	entry := listing.Entry{Key: []byte(key), Kind: listing.KindFile, AllocatedBytes: &allocated, Device: device, Links: &links, Inode: &inode, LastModified: &modified}
	if undated {
		entry.LastModified = nil
	}
	if strings.HasSuffix(key, "/") {
		entry.Kind = listing.KindDir
		entry.LastModified = nil
	}
	return entry
}

// TestBrowseRowsAreARefreshsFigures sizes a page's folders from a listing
// whose directories take blocks and whose walk arrives out of key order:
// each row is what a refresh from that listing publishes for the folder.
// a holds a file's two names, listed with different space on disk, the
// larger undated; m has no device, as a damaged row may, and rows below
// it; e holds such a directory; u holds an entry of no kind, which makes
// its bytes unknown where a refresh truncates.
func TestBrowseRowsAreARefreshsFigures(t *testing.T) {
	ctx := context.Background()
	device := uint64(7)
	unresolved := measuredEntry("u/what", 0, &device, 1, 50, false)
	unresolved.Kind, unresolved.AllocatedBytes = listing.KindUnknown, nil
	entries := []listing.Entry{
		measuredEntry("a/", 512, &device, 1, 1, false),
		measuredEntry("a/b", 4096, &device, 2, 9, false),
		measuredEntry("a/z", 8192, &device, 2, 9, true),
		measuredEntry("e/", 512, &device, 1, 2, false),
		measuredEntry("e/m/", 512, nil, 1, 3, false),
		measuredEntry("e/m/f", 4096, &device, 1, 4, false),
		measuredEntry("e/x", 4096, &device, 1, 5, false),
		measuredEntry("m/", 512, nil, 1, 6, false),
		measuredEntry("m/y", 4096, &device, 1, 7, false),
		measuredEntry("u/", 512, &device, 1, 8, false),
		unresolved,
		measuredEntry("u/v", 4096, &device, 1, 10, false),
	}
	inventory := reversedInventory{entries: entries}
	folders := []string{"a", "e", "m", "u"}

	refreshed, err := localfs.ObserveInventory(ctx, localfs.Inventory{Lister: inventory}, observation.Target{}, append([]string{""}, folders...), "test")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]*observation.Stats{}
	for _, result := range refreshed {
		want[result.Path] = result.Result.Stats
	}

	root, err := localfs.InventoryRootDevice(ctx, inventory)
	if err != nil || root == nil || *root != device {
		t.Fatalf("root device = (%v, %v)", root, err)
	}
	page, _ := inventory.Page(ctx, listing.PageRequest{Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, usage.NewBounds(inventory, root), maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	for index, entry := range page.Entries {
		path := strings.TrimSuffix(string(entry.Key), "/")
		got, refresh := totals[index], want[path]
		if got == nil || refresh == nil || got.Count != refresh.Count || (got.ModifiedAt == nil) != (refresh.ModifiedAt == nil) || got.ModifiedAt != nil && !got.ModifiedAt.Equal(*refresh.ModifiedAt) {
			t.Errorf("%q row = %+v, refresh = %+v", path, got, refresh)
			continue
		}
		switch {
		case path == "u" && got.Bytes != nil:
			t.Errorf("u bytes = %d, want unknown for its entry of no kind", *got.Bytes)
		case path != "u" && (got.Bytes == nil || *got.Bytes != refresh.Bytes):
			t.Errorf("%q bytes = %v, refresh = %d", path, got.Bytes, refresh.Bytes)
		}
	}
	if a := want["a"]; a.Bytes != 512+4096 || a.ModifiedAt != nil {
		t.Fatalf("refresh of a = %+v, want the smaller name's 4096 bytes and no time", a)
	}
	if m := want["m"]; m.Count != 0 || m.Bytes != 0 {
		t.Fatalf("refresh of m = %+v, want zero entries and bytes for an unresolved directory", m)
	}
}

// TestBrowseRowsBelowAStoppingDirectoryAreUncounted lists a folder inside a
// directory without a device: a refresh does not reach its folders, so
// Browse counts none of them.
func TestBrowseRowsBelowAStoppingDirectoryAreUncounted(t *testing.T) {
	ctx := context.Background()
	device := uint64(7)
	inventory := reversedInventory{entries: []listing.Entry{
		measuredEntry("a/", 512, &device, 1, 1, false),
		measuredEntry("a/x", 4096, &device, 1, 2, false),
		measuredEntry("m/", 512, nil, 1, 3, false),
		measuredEntry("m/d/", 512, &device, 1, 4, false),
		measuredEntry("m/d/y", 4096, &device, 1, 5, false),
	}}

	refreshed, err := localfs.ObserveInventory(ctx, localfs.Inventory{Lister: inventory}, observation.Target{}, []string{"", "m/d"}, "test")
	if err != nil || refreshed[1].Meaningful {
		t.Fatalf("refresh of m/d = (%+v, %v), want it not reached", refreshed, err)
	}

	root, err := localfs.InventoryRootDevice(ctx, inventory)
	if err != nil {
		t.Fatal(err)
	}
	bounds := usage.NewBounds(inventory, root)
	if _, err := bounds.Enter(ctx, []byte("m/")); err != nil {
		t.Fatal(err)
	}
	page, _ := inventory.Page(ctx, listing.PageRequest{Prefix: []byte("m/"), Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, bounds, maxLinkedFiles)
	if err != nil || len(totals) != 1 || totals[0] != nil {
		t.Fatalf("rows in m = (%+v, %v), want m/d uncounted", totals, err)
	}
}

// TestBrowseKeepsTotalsWithinTheHardLinkLimit counts a folder whose
// hard-linked files are within the limit a refresh remembers, though their
// names are more: the limit is on files.
func TestBrowseKeepsTotalsWithinTheHardLinkLimit(t *testing.T) {
	ctx := context.Background()
	linkedFiles := 2

	device := uint64(7)
	entries := []listing.Entry{measuredEntry("h/", 512, &device, 1, 1, false)}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		inode := uint64(10)
		if name > "c" {
			inode = 11
		}
		entries = append(entries, measuredEntry("h/"+name, 4096, &device, 3, inode, false))
	}
	inventory := reversedInventory{entries: entries}

	page, _ := inventory.Page(ctx, listing.PageRequest{Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, nil, linkedFiles)
	if err != nil || totals[0] == nil || totals[0].Count != 2 || totals[0].Bytes == nil || *totals[0].Bytes != 512+2*4096 {
		t.Fatalf("h = (%+v, %v), want its two files of six names", totals, err)
	}
}

// TestBrowseSpendsNoHardLinkSlotOnAnUncountedName lists a folder with two
// hard-linked files the tally counts and a third name without its space on
// disk, which the tally leaves out by name: with the limit at two, the
// folder keeps its count, its bytes unknown, as a refresh truncates it.
func TestBrowseSpendsNoHardLinkSlotOnAnUncountedName(t *testing.T) {
	ctx := context.Background()
	linkedFiles := 2

	device := uint64(7)
	unsized := measuredEntry("h/c", 0, &device, 2, 12, false)
	unsized.AllocatedBytes = nil
	inventory := reversedInventory{entries: []listing.Entry{
		measuredEntry("h/", 512, &device, 1, 1, false),
		measuredEntry("h/a", 4096, &device, 2, 10, false),
		measuredEntry("h/b", 4096, &device, 2, 11, false),
		unsized,
	}}

	refreshed, err := localfs.ObserveInventory(ctx, localfs.Inventory{Lister: inventory}, observation.Target{}, []string{"", "h"}, "test")
	if err != nil || refreshed[1].Result.Stats == nil || refreshed[1].Result.Stats.Count != 2 {
		t.Fatalf("refresh of h = (%+v, %v), want its two files", refreshed, err)
	}
	page, _ := inventory.Page(ctx, listing.PageRequest{Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, nil, linkedFiles)
	if err != nil || totals[0] == nil || totals[0].Count != 2 || totals[0].Bytes != nil {
		t.Fatalf("h = (%+v, %v), want two files with unknown bytes", totals, err)
	}
}

// TestBrowseKeepsALengthBesideAnUnknownAllocation lists folders of a
// listing whose directories may lack their space on disk, as the format
// admits: d holds a file of 5 bytes, e nothing, and g a file without its
// space on disk, which the tally leaves out. A directory's missing
// allocation leaves it out of the folder's bytes, which sum the other
// entries', and keeps its length; a file left out makes both unknown.
func TestBrowseKeepsALengthBesideAnUnknownAllocation(t *testing.T) {
	ctx := context.Background()
	device := uint64(7)
	sized := func(entry listing.Entry, length int64) listing.Entry {
		entry.Size = &length
		return entry
	}
	unallocated := func(entry listing.Entry) listing.Entry {
		entry.AllocatedBytes = nil
		return entry
	}
	inventory := reversedInventory{entries: []listing.Entry{
		unallocated(measuredEntry("d/", 0, &device, 1, 1, false)),
		sized(measuredEntry("d/f", 4096, &device, 1, 2, false), 5),
		unallocated(measuredEntry("e/", 0, &device, 1, 3, false)),
		measuredEntry("g/", 512, &device, 1, 4, false),
		unallocated(sized(measuredEntry("g/f", 0, &device, 1, 5, false), 3)),
	}}

	page, _ := inventory.Page(ctx, listing.PageRequest{Limit: 50})
	totals, err := directoryMeasures(ctx, ctx, inventory, page.Entries, nil, maxLinkedFiles)
	if err != nil || len(totals) != 3 {
		t.Fatalf("totals = (%+v, %v)", totals, err)
	}
	for index, want := range []struct {
		count  int64
		bytes  *int64
		length *int64
	}{{1, new(int64(4096)), new(int64(5))}, {0, nil, new(int64(0))}, {0, nil, nil}} {
		got := totals[index]
		switch {
		case got == nil || got.Count != want.count || (got.Bytes == nil) != (want.bytes == nil) || got.Bytes != nil && *got.Bytes != *want.bytes:
			t.Errorf("%s = %+v, want %d files and %v bytes", page.Entries[index].Key, got, want.count, swathtest.Deref(want.bytes))
		case (got.length == nil) != (want.length == nil) || got.length != nil && *got.length != *want.length:
			t.Errorf("%s length = %v, want %v", page.Entries[index].Key, swathtest.Deref(got.length), swathtest.Deref(want.length))
		}
	}
}

func TestFolderPageReportsMultiNameLimitForReturnedRows(t *testing.T) {
	record, id, _, _ := multiNameLimitFixture(t)

	var cursor *string
	for _, name := range []string{"empty", "h", "note"} {
		page, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Limit: new(1), Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if page.Listing.Coverage != apiv1.CoverageFull || len(page.Items) != 1 || page.Items[0].DisplayName != name {
			t.Fatalf("page for %q = %+v", name, page)
		}
		if name == "empty" {
			if subtree := page.Items[0].Subtree; subtree == nil || subtree.FileCount != 0 || len(page.Warnings) != 0 {
				t.Fatalf("empty directory = %+v, want its zero count and no warning", page)
			}
		} else if name == "h" {
			if page.Items[0].Subtree != nil || len(page.Warnings) != 1 || string(page.Warnings[0].Code) != "multi_name_limit" || page.Warnings[0].Count != 1 {
				t.Fatalf("warnings for %q = %+v, want one omitted folder total", name, page.Warnings)
			}
		} else if page.Items[0].Subtree != nil || len(page.Warnings) != 0 || page.Items[0].Entry == nil || page.Items[0].Entry.SizeBytes == nil || *page.Items[0].Entry.SizeBytes != 1 {
			t.Fatalf("page for the file should keep its length without a warning: %+v", page)
		}
		cursor = page.NextCursor
	}
}
