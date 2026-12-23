// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// ownPieces are the ranges swath records for one read of top/ split
// around the listing's own output folder, top/home/inv/, each with what
// is given.
func ownPieces(unread []reader.Unread, truncated bool, count *int64) []reader.RefreshedRange {
	read := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	return []reader.RefreshedRange{
		{StartKey: []byte("top/"), EndKey: []byte("top/home/inv"), ListingStartedAt: read, ListingFinishedAt: read, Unread: unread, UnreadTruncated: truncated, Unreadable: count},
		{StartKey: []byte("top/home/inv\x00"), EndKey: []byte("top/home/inv/"), ListingStartedAt: read, ListingFinishedAt: read, Unread: unread, UnreadTruncated: truncated, Unreadable: count},
		{StartKey: []byte("top/home/inv0"), EndKey: []byte("top0"), ListingStartedAt: read, ListingFinishedAt: read, Unread: unread, UnreadTruncated: truncated, Unreadable: count},
	}
}

// ownOutputListing is a located listing that left out its own output
// folder, top/home/inv/, with places.
func ownOutputListing(places ...reader.Unread) *reader.Coverage {
	count, complete, stop := int64(len(places)), len(places) == 0, "end_of_scope"
	return &reader.Coverage{Unreadable: &count, Complete: &complete, StopReason: &stop, UnreadRecorded: true, Filters: []reader.Filter{},
		Exclusions: []string{"top/home/inv/"}, OwnOutputExclusions: []string{"top/home/inv/"}, Unread: places}
}

// TestReplacedInTakesPiecesAroundTheOwnFolder: the pieces of one read
// split around the listing's own output folder are that folder's range;
// split around any other gap, they are no folder's.
func TestReplacedInTakesPiecesAroundTheOwnFolder(t *testing.T) {
	pieces := ownPieces(nil, false, nil)
	if keys, err := replacedIn(pieces, []string{"top/home/inv/"}); err != nil || keys.scope != "top/" {
		t.Fatalf("replacedIn = %+v, %v, want the walked folder top/", keys, err)
	}
	if _, err := replacedIn(pieces, nil); err == nil {
		t.Fatal("replacedIn took pieces split around a folder that is not the listing's own")
	}
	if _, err := replacedIn(pieces, []string{"top/home/"}); err == nil {
		t.Fatal("replacedIn took pieces split around a gap that is not the own folder")
	}
}

// TestVersionUnreadCountsAReadSplitAroundTheOwnFolderOnce: a read's
// places, given to each piece, are counted once; a read past swath's
// bound, whose pieces keep no count, counts as one entry at least, not
// exactly; and a listing place the read read whole, but for the own
// folder, is read again.
func TestVersionUnreadCountsAReadSplitAroundTheOwnFolderOnce(t *testing.T) {
	locked := reader.Unread{Key: []byte("top/locked/"), Reason: reader.UnreadPermissionDenied}
	if got := versionUnread(reader.Metadata{Coverage: ownOutputListing(), RefreshedRanges: ownPieces([]reader.Unread{locked}, false, nil)}); got.count != 1 || !got.counted {
		t.Fatalf("versionUnread of a place in both pieces = %+v, want it once, exactly", got)
	}
	if got := versionUnread(reader.Metadata{Coverage: ownOutputListing(), RefreshedRanges: ownPieces(nil, true, nil)}); got.count != 1 || got.counted {
		t.Fatalf("versionUnread of a read past the bound in pieces = %+v, want one entry at least, not exactly", got)
	}
	listed := reader.Unread{Key: []byte("top/"), Reason: reader.UnreadPermissionDenied}
	if got := versionUnread(reader.Metadata{Coverage: ownOutputListing(listed), RefreshedRanges: ownPieces(nil, false, nil)}); got.count != 0 || len(got.places) != 0 {
		t.Fatalf("versionUnread of a listing place read again around the own folder = %+v, want none", got)
	}
}

// TestRecordsLeftOutCountsAPlaceInBothPiecesOnce: a version split around
// the own folder records the read's one place in each piece, and records
// exactly the one entry the read left out. Pieces of a read past swath's
// bound each record an unknown count, which records what the read left
// out; one range with no count does not.
func TestRecordsLeftOutCountsAPlaceInBothPiecesOnce(t *testing.T) {
	prepare := &rangePrepare{allowUnread: true}
	one := int64(1)
	read := storage.PathRead{Path: "top", UnregisteredTarget: true, Found: map[string]storage.ObservationRecord{"top": {UnreadEntriesOnly: &one}}}
	locked := reader.Unread{Key: []byte("top/locked/"), Reason: reader.UnreadPermissionDenied}
	if !prepare.recordsLeftOut(read, refresh.Result{Replaced: ownPieces([]reader.Unread{locked}, false, nil)}) {
		t.Fatal("recordsLeftOut refused a version that records the one place, in both pieces")
	}
	if !prepare.recordsLeftOut(read, refresh.Result{Replaced: ownPieces(nil, true, nil)}) {
		t.Fatal("recordsLeftOut refused pieces of a read past the bound, each with an unknown count")
	}
	if prepare.recordsLeftOut(read, refresh.Result{Replaced: ownPieces(nil, true, nil)[:1]}) {
		t.Fatal("recordsLeftOut took a read that is not split, with no count")
	}
}

// TestCapturedOwnOutputIsTheInventorysFolderNow: a refresh walks around
// the listing's own output folder only while it is the inventory's folder
// under the storage's root; once Varve's home moved, whatever lies at the
// recorded key now is read, and the capture is declined.
func TestCapturedOwnOutputIsTheInventorysFolderNow(t *testing.T) {
	metadata := reader.Metadata{Coverage: ownOutputListing()}
	root := t.TempDir()
	here := filepath.Join(root, "top", "home", "inv")
	if held, err := capturedOwnOutput(metadata, root, here, "top"); err != nil || !slices.Equal(held, []string{"top/home/inv/"}) {
		t.Fatalf("capturedOwnOutput = %v, %v, want the inventory's folder", held, err)
	}
	if _, err := capturedOwnOutput(metadata, root, filepath.Join(root, "moved", "inv"), "top"); !errors.Is(err, errOwnOutputMoved) {
		t.Fatalf("capturedOwnOutput of a moved home = %v, want errOwnOutputMoved", err)
	}
	if held, err := capturedOwnOutput(metadata, root, filepath.Join(root, "moved", "inv"), "other"); err != nil || held != nil {
		t.Fatalf("capturedOwnOutput of a folder beside it = %v, %v, want nothing", held, err)
	}
}

// TestVersionUnreadOfARepairedAncestorAfterCoverageDropsTheOwnFolder: a
// listing place above the own folder, read again around it, is gone even
// once a reader dropped the verified own folder from the exclusions it
// judges coverage by (managedRunCoverage).
func TestVersionUnreadOfARepairedAncestorAfterCoverageDropsTheOwnFolder(t *testing.T) {
	coverage := ownOutputListing(reader.Unread{Key: []byte("top/"), Reason: reader.UnreadPermissionDenied})
	coverage.Exclusions = []string{}
	if got := versionUnread(reader.Metadata{Coverage: coverage, RefreshedRanges: ownPieces(nil, false, nil)}); got.count != 0 {
		t.Fatalf("versionUnread = %+v, want the repaired place gone", got)
	}
}

// excludingInventory is an inventory whose listing left out "top/home/inv/"
// by design and could not read "other/": its Gaps reports the exclusion
// for every key at, under or above that folder, as swath's does.
type excludingInventory struct {
	swathsource.Lister
}

func (excludingInventory) Gaps(key []byte, subtree bool) (view.Gaps, error) {
	var gaps view.Gaps
	if own := []byte("top/home/inv/"); bytes.HasPrefix(key, own) || subtree && bytes.HasPrefix(own, key) {
		gaps.Excluded = [][]byte{own}
	}
	if other := []byte("other/"); bytes.HasPrefix(key, other) || subtree && bytes.HasPrefix(other, key) {
		gaps.Unread = []listing.Unread{{Key: other, Reason: listing.ErrAuth}}
	}
	return gaps, nil
}

// TestFolderUnreadAtOrInTheOwnFolderIsUnknown: a folder at or inside the
// folder the listing left out by design has no count, so it is never
// full; a folder that holds it, or one beside it, has its count.
func TestFolderUnreadAtOrInTheOwnFolderIsUnknown(t *testing.T) {
	metadata := reader.Metadata{Coverage: ownOutputListing(reader.Unread{Key: []byte("other/"), Reason: reader.UnreadPermissionDenied})}
	for _, test := range []struct {
		key  string
		want int64
	}{
		{key: "top/home/inv/", want: -1},
		{key: "top/home/inv/parts/", want: -1},
		{key: "top/home/", want: 0},
		{key: "top/", want: 0},
		{key: "", want: 1},
		{key: "other/", want: 1},
	} {
		got := folderUnread(excludingInventory{}, metadata, []byte(test.key))
		switch {
		case test.want < 0 && got != nil:
			t.Errorf("folderUnread(%q) = %d, want no count", test.key, *got)
		case test.want >= 0 && (got == nil || *got != test.want):
			t.Errorf("folderUnread(%q) = %v, want %d", test.key, got, test.want)
		}
	}
}
