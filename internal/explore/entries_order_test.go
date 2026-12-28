// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestEntriesOrderWholeTimes orders files by modification time at their
// whole value, a fraction of a second and a year past 2262 included, an
// entry with no time last, and walks them one a page through the cursor,
// which carries each time whole.
func TestEntriesOrderWholeTimes(t *testing.T) {
	at := func(year int, nanosecond int) *time.Time {
		value := time.Date(year, 11, 20, 9, 12, 44, nanosecond, time.UTC)
		return &value
	}
	file := func(name string, modified *time.Time) Entry {
		return Entry{Name: []byte(name), Kind: EntryKindFile, Exact: &EntryExact{ModifiedAt: modified}}
	}
	entries := []Entry{
		file("undated", nil),
		file("later", at(2300, 0)),
		file("second", at(2026, 200)),
		file("first", at(2026, 100)),
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	request := EntriesRequest{Sort: EntrySortModified, Limit: 1}

	ordered := sortEntries(entries, id, request.Sort, request.Descending, nil)
	names := []string{}
	for range len(entries) + 1 {
		position, source, err := entryPosition(id, "dated", request, nil)
		if err != nil {
			t.Fatal(err)
		}
		items, next, err := cutPage(ordered, position, request, id, "dated", source, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			names = append(names, string(item.Name))
		}
		if next == nil {
			break
		}
		request.Cursor = next
	}

	if want := []string{"first", "second", "later", "undated"}; !slices.Equal(names, want) {
		t.Fatalf("order = %v, want %v", names, want)
	}
}

func TestEntrySortUsesIssueOrderAndAllocatedSpace(t *testing.T) {
	entries := []Entry{
		{Name: []byte("a"), Kind: EntryKindFile, Exact: &EntryExact{SizeBytes: new(int64(100)), AllocatedBytes: new(int64(8))}, Issue: new(storage.EntryIssueError)},
		{Name: []byte("b"), Kind: EntryKindDirectory, Subtree: &EntrySubtree{SizeBytes: new(int64(1)), AllocatedBytes: new(int64(32))}, Issue: new(storage.EntryIssueNestedMount)},
		{Name: []byte("c"), Kind: EntryKindDirectory},
	}
	for _, tc := range []struct {
		field      EntrySort
		descending bool
		want       string
	}{
		{EntrySortIssue, false, "bac"},
		{EntrySortIssue, true, "abc"},
		{EntrySortOnDisk, false, "abc"},
		{EntrySortOnDisk, true, "bac"},
	} {
		ordered := sortEntries(entries, extid.StorageID{}, tc.field, tc.descending, nil)
		var got string
		for _, item := range ordered {
			got += string(item.entry.Name)
		}
		if got != tc.want {
			t.Errorf("%s descending=%v: order = %q, want %q", tc.field, tc.descending, got, tc.want)
		}
	}
}

// TestEntrySortShownUsesABucketsLength orders a Bucket's entries, which
// take no space on disk, by their length under size, the figure they are
// shown by; under on_disk none has a value, and they stay in name order.
func TestEntrySortShownUsesABucketsLength(t *testing.T) {
	entries := []Entry{
		{Name: []byte("a"), Kind: EntryKindObject, Exact: &EntryExact{SizeBytes: new(int64(5))}},
		{Name: []byte("b"), Kind: EntryKindPrefix, Subtree: &EntrySubtree{SizeBytes: new(int64(50))}},
		{Name: []byte("c"), Kind: EntryKindObjectAndPrefix, Subtree: &EntrySubtree{SizeBytes: new(int64(1))}},
	}
	for field, want := range map[EntrySort]string{EntrySortSize: "bac", EntrySortOnDisk: "abc"} {
		ordered := sortEntries(entries, extid.StorageID{}, field, true, nil)
		var got string
		for _, item := range ordered {
			got += string(item.entry.Name)
		}
		if got != want {
			t.Errorf("%s: order = %q, want %q", field, got, want)
		}
	}
}

// TestFilesystemEntryHandlesHardlink verifies that a listed hardlink maps to
// a visible EntryKindOther with no regular-file exact bytes and preserves its
// link target.
func TestFilesystemEntryHandlesHardlink(t *testing.T) {
	id, err := extid.ParseStorageID("fs_ck000000041061050o3g")
	if err != nil {
		t.Fatal(err)
	}
	target := []byte("a/original")
	zero := int64(0)
	entry, err := filesystemEntry(id, "a", storage.FilesystemEntry{
		Key:        []byte("a/alias"),
		Kind:       "hardlink",
		Length:     &zero,
		LinkTarget: &target,
	})
	if err != nil {
		t.Fatalf("filesystemEntry(hardlink) = %v", err)
	}
	if entry.Kind != EntryKindOther || entry.Exact != nil || string(entry.LinkTarget) != "a/original" {
		t.Errorf("entry = %+v, want Kind=other, Exact=nil, LinkTarget=a/original", entry)
	}
}
