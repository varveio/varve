// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestGroupOmitsFilesWithoutLinkIdentity(t *testing.T) {
	device := uint64(7)
	first := measuredEntry("d/a", 4096, &device, 2, 9, false)
	second := measuredEntry("d/z", 4096, &device, 2, 9, false)
	first.Size, second.Size = new(int64(4)), new(int64(4))
	first.Inode, second.Inode = nil, nil

	got := groupLinkFigure(t, first, second)
	if got.Files != 0 || got.SizeBytes != 0 || got.AllocatedBytes == nil || *got.AllocatedBytes != 0 || !got.Truncated || !got.Listed {
		t.Fatalf("group: files %d, bytes %d, blocks %v, truncated %t, listed %t; want an empty, truncated figure",
			got.Files, got.SizeBytes, got.AllocatedBytes, got.Truncated, got.Listed)
	}
}

func TestGroupKeepsMissingFactsFromAnotherName(t *testing.T) {
	device := uint64(7)
	first := measuredEntry("d/a", 4096, &device, 2, 9, false)
	first.Size = new(int64(4))
	second := measuredEntry("d/z", 4096, &device, 2, 9, true)

	got := groupLinkFigure(t, first, second)
	if got.Files != 1 || got.UnsizedFiles != 1 || got.Modified != nil || got.Truncated {
		t.Fatalf("group: files %d, unknown lengths %d, newest %v, truncated %t; want one file with unknown length and newest time",
			got.Files, got.UnsizedFiles, got.Modified, got.Truncated)
	}
}

// A file with several names and no space on disk recorded for one of
// them counts as one unmeasured entry: a link of a file whose names have
// no space on disk, under the registered path that owns it alone, and a
// regular file whose other name has its space on disk.
func TestGroupCountsAnUnmeasuredLinkOnce(t *testing.T) {
	device := uint64(7)
	link := func(key string) listing.Entry {
		entry := measuredEntry(key, 0, &device, 2, 9, false)
		entry.Kind, entry.AllocatedBytes = listing.KindSymlink, nil
		return entry
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{"a", "b"}, Matches: []string{"a", "b"}}
	own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: []listing.Entry{link("a/link1"), link("b/link2")}}, nil, "", nil, 0, false, false, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if own["a"].UnmeasuredEntries != 1 || own["b"].UnmeasuredEntries != 0 {
		t.Errorf("unmeasured entries: a %d, b %d; want the link once, under a", own["a"].UnmeasuredEntries, own["b"].UnmeasuredEntries)
	}

	first := measuredEntry("d/a", 4096, &device, 2, 9, false)
	second := measuredEntry("d/z", 4096, &device, 2, 9, false)
	first.Size, second.Size = new(int64(4)), new(int64(4))
	second.AllocatedBytes = nil
	got := groupLinkFigure(t, first, second)
	if got.Files != 1 || got.UnmeasuredEntries != 1 || got.KnownAllocatedBytes != 0 {
		t.Errorf("group: files %d, unmeasured %d, known space on disk %d; want one file whose space on disk is not known",
			got.Files, got.UnmeasuredEntries, got.KnownAllocatedBytes)
	}
}

func groupLinkFigure(t *testing.T, entries ...listing.Entry) *storage.GroupOwn {
	t.Helper()
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{"d"}, Matches: []string{"d"}}
	own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries}, nil, "", nil, 0, false, false, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	return own["d"]
}

// TestGroupRanksByKnownSpaceOnDisk ranks an inventory-backed Filesystem
// path with 8 KiB of known space on disk and one file whose space is
// unknown by those 8 KiB, above a Bucket path of 4 KiB, while its
// allocated_bytes stays null.
func TestGroupRanksByKnownSpaceOnDisk(t *testing.T) {
	device := uint64(7)
	known := measuredEntry("d/known", 8<<10, &device, 1, 1, false)
	unknown := measuredEntry("d/unknown", 0, &device, 1, 2, false)
	unknown.AllocatedBytes = nil
	own := groupLinkFigure(t, known, unknown)
	own.Listed = true

	size := int64(4 << 10)
	members := []storage.GroupMember{
		{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, Path: "d", Own: own, Values: []*string{new("disk")}},
		{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, Path: "logs", Observation: &storage.ObservationRecord{
			Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{SizeBytes: &size},
		}, Values: []*string{new("bucket")}},
	}
	group, err := explore.GroupPaths(members, explore.GroupPrices{}, 0, explore.GroupSortAllocatedBytes, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The value's space on disk is the known part, and the entry without
	// one is counted as left out ("A sum of what is known" in
	// api/v1/spec/api/schemas/Measure.md).
	if first := group.Values[0]; *first.Value != "disk" || first.AllocatedBytes == nil || *first.AllocatedBytes != 8<<10 || first.UnmeasuredEntries != 1 {
		t.Fatalf("first value %s with allocated_bytes %v and %d unmeasured, want disk with 8 KiB known and 1 unmeasured", *first.Value, first.AllocatedBytes, first.UnmeasuredEntries)
	}
}
