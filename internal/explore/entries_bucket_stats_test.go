// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestBucketPrefixUnknownLengthKeepsCount lists a prefix whose two counted
// objects include one with no length: the entry keeps its file count with
// an unknown length, the page warns of it, and a sort by file count places
// it among the counted entries.
func TestBucketPrefixUnknownLengthKeepsCount(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	child := BucketChild{Path: "a/", Type: EntryKindPrefix, Navigable: true, ListingStats: &storage.ListingStats{Count: 2}}

	entry, err := bucketEntry(id, "", child)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Subtree == nil {
		t.Fatal("subtree = nil, want 2 files of unknown length")
	}
	if entry.Subtree.Files != 2 || entry.Subtree.SizeBytes != nil {
		t.Fatalf("subtree = %d files, size %v; want 2 files, size nil", entry.Subtree.Files, entry.Subtree.SizeBytes)
	}

	page := EntryPage{Items: []Entry{entry}}
	if got := page.UnknownLengths(); got != 1 {
		t.Fatalf("unknown lengths = %d, want 1", got)
	}

	uncounted := Entry{Name: []byte("0/"), Kind: EntryKindPrefix}
	entries := []Entry{uncounted, entry}
	ordered := sortEntries(entries, id, EntrySortFiles, false, nil)
	if got := string(ordered[0].entry.Name); got != "a/" {
		t.Fatalf("first by file count = %q, want %q", got, "a/")
	}
}
