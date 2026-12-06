// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/storage"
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
// bound keep no count, and record no exact count.
func TestRecordsLeftOutCountsAPlaceInBothPiecesOnce(t *testing.T) {
	prepare := &rangePrepare{allowUnread: true}
	one := int64(1)
	read := storage.PathRead{Path: "top", UnregisteredTarget: true, Found: map[string]storage.ObservationRecord{"top": {UnreadEntriesOnly: &one}}}
	locked := reader.Unread{Key: []byte("top/locked/"), Reason: reader.UnreadPermissionDenied}
	if !prepare.recordsLeftOut(read, refresh.Result{Replaced: ownPieces([]reader.Unread{locked}, false, nil)}) {
		t.Fatal("recordsLeftOut refused a version that records the one place, in both pieces")
	}
	if prepare.recordsLeftOut(read, refresh.Result{Replaced: ownPieces(nil, true, nil)}) {
		t.Fatal("recordsLeftOut took pieces of a read past the bound, which keep no count")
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
