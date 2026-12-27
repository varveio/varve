// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// listedRows is a listing held in memory, in key order, read as a
// Filesystem inventory is: a lookup of a path finds its file's row or its
// directory's, and a walk hands on a directory's row and every row under
// it.
type listedRows []listing.Entry

func (rows listedRows) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	for _, entry := range rows {
		if bytes.Equal(entry.Key, key) || string(entry.Key) == string(key)+"/" {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	return listing.LookupResult{State: listing.LookupUnknown}, nil
}

func (rows listedRows) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	var under []listing.Entry
	for _, entry := range rows {
		if bytes.HasPrefix(entry.Key, request.Prefix) {
			under = append(under, entry)
		}
	}
	if len(under) == 0 {
		return listing.WalkSummary{}, listing.ErrNotFound
	}
	return listing.WalkSummary{Entries: int64(len(under)), Complete: true}, emit(listing.WalkBatch{Entries: under})
}

func (rows listedRows) Page(context.Context, listing.PageRequest) (listing.Page, error) {
	return listing.Page{}, errors.New("not paged")
}

func (rows listedRows) Close() error { return nil }

// listedDevice is the device of every row a test puts on the listing
// root's device.
const listedDevice = uint64(7)

var (
	settleOld = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	settleMid = settleOld.Add(time.Hour)
	settleNew = settleOld.Add(2 * time.Hour)
)

// row is a row of kind at key with size bytes, 4096 on disk, modified at
// modified, with one link, on the root's device.
func row(key string, kind listing.Kind, size int64, modified time.Time) listing.Entry {
	allocated, device, inode, links := int64(4096), listedDevice, uint64(len(key)), uint32(1)
	return listing.Entry{Key: []byte(key), Kind: kind, Size: &size, AllocatedBytes: &allocated, LastModified: &modified, Device: &device, Inode: &inode, Links: &links}
}

func fileRow(key string, size int64, modified time.Time) listing.Entry {
	return row(key, listing.KindFile, size, modified)
}

func dirRow(key string) listing.Entry {
	return row(key, listing.KindDir, 4096, settleOld)
}

// settleVersion is the version every settled figure in these tests is of.
var settleVersion = storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: strings.Repeat("a", 64)}

// savedDirectory is a directory's full figure read from settleVersion.
func savedDirectory(files, size, allocated int64, newest time.Time) *storage.ObservationRecord {
	inventory := settleVersion.InventoryID
	return &storage.ObservationRecord{
		Kind:        observation.KindDirectory,
		Coverage:    observation.CoverageFull,
		Stats:       &storage.StatsRecord{Count: files, Bytes: allocated, SizeBytes: &size, AllocatedBytes: &allocated, ModifiedAt: &newest},
		Source:      storage.ObservationSourceInventory,
		Run:         settleVersion.ManifestSHA256,
		InventoryID: &inventory,
	}
}

// replacedFolder are the keys a refresh of p/f/ replaces, read from the
// ranges swath names for it, with the keys of p stated again when
// restated.
func replacedFolder(t *testing.T, restated bool) replacedKeys {
	t.Helper()
	exact := func(key string) reader.RefreshedRange {
		return reader.RefreshedRange{StartKey: []byte(key), EndKey: []byte(key + "\x00")}
	}
	var ranges []reader.RefreshedRange
	if restated {
		ranges = append(ranges, exact("p"), exact("p/"))
	}
	ranges = append(ranges, exact("p/f"), reader.RefreshedRange{StartKey: []byte("p/f/"), EndKey: []byte("p/f0")})

	keys, err := replacedIn(ranges, nil)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// tallied sums rows at the keys a refresh of p/f/ replaces, with p/ stated
// again when restated, for p/ and the root.
func tallied(t *testing.T, rows listedRows, restated bool) replacedRows {
	t.Helper()
	slices.SortFunc(rows, func(left, right listing.Entry) int { return bytes.Compare(left.Key, right.Key) })
	keys := replacedFolder(t, restated)
	device := listedDevice
	replaced, err := tallyReplaced(t.Context(), rows, keys, []string{"", "p/"}, &device, 0)
	if err != nil {
		t.Fatal(err)
	}
	return replaced
}

// TestSettleSavedReplacesTheFolderContribution: with every guard holding,
// the parent's figure is its saved one less the hidden rows plus the
// patch's, each field on its own, and rows outside the replaced keys do not
// count.
func TestSettleSavedReplacesTheFolderContribution(t *testing.T) {
	hidden := tallied(t, listedRows{dirRow("p/"), dirRow("p/f/"), fileRow("p/f/a", 10, settleOld), fileRow("p/f/b", 20, settleOld), fileRow("p/f.txt", 99, settleNew)}, false)
	patch := tallied(t, listedRows{dirRow("p/"), dirRow("p/f/"), fileRow("p/f/a", 10, settleOld), fileRow("p/f/c", 5, settleMid), fileRow("p/f/d", 7, settleMid)}, false)

	// p held f's two files and three others: 5 files of 130 bytes, six
	// entries' blocks more than f's three.
	saved := savedDirectory(5, 130, 9*4096, settleOld)
	saved.SymlinkCount = 2
	settled, err := settleSaved(saved, settleVersion, unreadGaps{}, hidden, patch, "p/")
	if err != nil {
		t.Fatalf("settleSaved = %v, want the saved figure settled", err)
	}

	stats := settled.Stats
	if stats.Count != 6 || *stats.SizeBytes != 122 || *stats.AllocatedBytes != 10*4096 || stats.Bytes != 10*4096 || settled.SymlinkCount != 2 {
		t.Errorf("settled = %d files, %d bytes, %d on disk, %d links; want 6, 122, %d, 2", stats.Count, *stats.SizeBytes, *stats.AllocatedBytes, settled.SymlinkCount, 10*4096)
	}
	if !stats.ModifiedAt.Equal(settleMid) {
		t.Errorf("newest = %v, want the patch's %v", stats.ModifiedAt, settleMid)
	}
	if settled.Coverage != observation.CoverageFull || settled.Kind != observation.KindDirectory {
		t.Errorf("settled = %s %s, want a full directory", settled.Coverage, settled.Kind)
	}
}

// TestSettleSavedKeepsAnUnknownFieldUnknown: the root of a whole listing
// has no space on disk of its own, and a figure may lack its files'
// length. Neither stops the other fields from being settled.
func TestSettleSavedKeepsAnUnknownFieldUnknown(t *testing.T) {
	hidden := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld)}, false)
	patch := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld), fileRow("p/f/b", 5, settleMid)}, false)

	root := savedDirectory(3, 50, 0, settleOld)
	root.Stats.AllocatedBytes = nil
	settled, err := settleSaved(root, settleVersion, unreadGaps{}, hidden, patch, "")
	if err != nil {
		t.Fatalf("a root with no space on disk: %v, want it settled", err)
	}
	if settled.Stats.AllocatedBytes != nil || settled.Stats.Count != 4 || *settled.Stats.SizeBytes != 55 {
		t.Errorf("root = %+v, want 4 files of 55 bytes and no space on disk", settled.Stats)
	}

	unsized := savedDirectory(3, 0, 5*4096, settleOld)
	unsized.Stats.SizeBytes = nil
	settled, err = settleSaved(unsized, settleVersion, unreadGaps{}, hidden, patch, "p/")
	if err != nil {
		t.Fatalf("a figure with no length: %v, want it settled", err)
	}
	if settled.Stats.SizeBytes != nil || settled.Stats.Count != 4 || *settled.Stats.AllocatedBytes != 6*4096 {
		t.Errorf("unsized = %+v, want 4 files, no length, %d on disk", settled.Stats, 6*4096)
	}
}

// TestSettleSavedGuards: each guard that fails sends the figure to be
// measured again, by its own error.
func TestSettleSavedGuards(t *testing.T) {
	plain := listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld)}
	with := func(change func(*listing.Entry)) listedRows {
		changed := fileRow("p/f/x", 3, settleOld)
		change(&changed)
		return append(slices.Clone(plain), changed)
	}
	two, other := uint32(2), listedDevice+1

	elsewhere := func(change func(*storage.ObservationRecord)) *storage.ObservationRecord {
		saved := savedDirectory(5, 100, 9*4096, settleNew)
		change(saved)
		return saved
	}

	for _, test := range []struct {
		name   string
		saved  *storage.ObservationRecord
		hidden listedRows
		patch  listedRows
		device *uint64
		want   error
	}{
		{name: "never observed", saved: nil, want: errSavedElsewhere},
		{name: "measured from another version", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.Run = strings.Repeat("b", 64) }), want: errSavedElsewhere},
		{name: "measured from another inventory", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.InventoryID = &extid.Payload{2} }), want: errSavedElsewhere},
		{name: "measured live", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.Source = storage.ObservationSourceLive }), want: errSavedElsewhere},
		{name: "truncated coverage", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.Coverage = observation.CoverageTruncated }), want: errSavedElsewhere},
		{name: "a file, not a directory", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.Kind = observation.KindFile }), want: errSavedElsewhere},
		{name: "no time on the parent", saved: elsewhere(func(saved *storage.ObservationRecord) { saved.Stats.ModifiedAt = nil }), want: errNewestRemoved},
		{name: "a patch row without a size", patch: with(func(entry *listing.Entry) { entry.Size = nil }), want: errRowsIncomplete},
		{name: "a patch row without a time", patch: with(func(entry *listing.Entry) { entry.LastModified = nil }), want: errRowsIncomplete},
		{name: "a patch row without space on disk", patch: with(func(entry *listing.Entry) { entry.AllocatedBytes = nil }), want: errRowsIncomplete},
		{name: "a hidden row without a time", hidden: with(func(entry *listing.Entry) { entry.LastModified = nil }), want: errRowsIncomplete},
		{name: "a row of unread kind", patch: with(func(entry *listing.Entry) { entry.Kind = listing.KindUnknown }), want: errRowsIncomplete},
		{name: "a row with no link count", patch: with(func(entry *listing.Entry) { entry.Links = nil }), want: errRowsIncomplete},
		{name: "a hard-linked file in the patch", patch: with(func(entry *listing.Entry) { entry.Links = &two }), want: errRowsLinked},
		{name: "a hard-linked file among the hidden rows", hidden: with(func(entry *listing.Entry) { entry.Links = &two }), want: errRowsLinked},
		{name: "a hard-linked symbolic link", patch: with(func(entry *listing.Entry) { entry.Kind, entry.Links = listing.KindSymlink, &two }), want: errRowsLinked},
		{name: "a new nested mount", patch: with(func(entry *listing.Entry) {
			entry.Key, entry.Kind, entry.Device = []byte("p/f/x/"), listing.KindDir, &other
		}), want: errRowsOffDevice},
		{name: "a changed device", patch: with(func(entry *listing.Entry) { entry.Device = &other }), want: errRowsOffDevice},
		{name: "an unknown root device", device: new(uint64), want: errRowsOffDevice},
		{name: "a figure smaller than the hidden rows", saved: savedDirectory(0, 0, 0, settleNew), want: errFigureInconsistent},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved, hidden, patch := test.saved, test.hidden, test.patch
			if saved == nil && test.name != "never observed" {
				saved = savedDirectory(5, 100, 9*4096, settleNew)
			}
			if hidden == nil {
				hidden = slices.Clone(plain)
			}
			if patch == nil {
				patch = slices.Clone(plain)
			}
			device := listedDevice
			if test.device != nil {
				device = *test.device
			}

			keys := replacedFolder(t, false)
			was, err := tallyReplaced(t.Context(), hidden, keys, []string{"", "p/"}, &device, 0)
			if err != nil {
				t.Fatal(err)
			}
			becomes, err := tallyReplaced(t.Context(), patch, keys, []string{"", "p/"}, &device, 0)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := settleSaved(saved, settleVersion, unreadGaps{}, was, becomes, "p/"); !errors.Is(err, test.want) {
				t.Fatalf("settleSaved = %v, want %v", err, test.want)
			}
			if _, err := settleSaved(savedDirectory(5, 100, 9*4096, settleNew), settleVersion, unreadGaps{}, tallied(t, slices.Clone(plain), false), tallied(t, slices.Clone(plain), false), "p/"); err != nil {
				t.Fatalf("with no guard failing, settleSaved = %v", err)
			}
		})
	}
}

// TestCountsEveryRow: in a listing that places every unread entry a full
// figure counts every row; in one with unplaced unread entries, only a
// figure read from the inventory and truncated by exactly those entries
// does, while no measure can have stopped at the limit on hard-linked
// files, and it settles with its coverage and unread counts kept.
func TestCountsEveryRow(t *testing.T) {
	read := func(change func(*storage.ObservationRecord)) *storage.ObservationRecord {
		saved := savedDirectory(5, 100, 9*4096, settleNew)
		saved.Coverage, saved.IOErrorCount = observation.CoverageTruncated, 2
		saved.UnreadEntriesOnly = new(int64(2))
		change(saved)
		return saved
	}
	unchanged := func(*storage.ObservationRecord) {}
	two := unreadGaps{entries: 2, unreadOnly: true}

	for _, test := range []struct {
		name  string
		saved *storage.ObservationRecord
		gaps  unreadGaps
		want  bool
	}{
		{name: "full, nothing unplaced", saved: savedDirectory(5, 100, 9*4096, settleNew), want: true},
		{name: "truncated, nothing unplaced", saved: read(unchanged)},
		{name: "read from the inventory, truncated by the unplaced entries", saved: read(unchanged), gaps: two, want: true},
		{name: "inventory tally stopped", saved: read(unchanged), gaps: unreadGaps{entries: 2}},
		{name: "saved measure stopped", saved: read(func(saved *storage.ObservationRecord) {
			saved.UnreadEntriesOnly = nil
		}), gaps: two},
		{name: "another unread-only count", saved: read(func(saved *storage.ObservationRecord) {
			saved.UnreadEntriesOnly = new(int64(1))
		}), gaps: two},
		{name: "full among unplaced entries", saved: savedDirectory(5, 100, 9*4096, settleNew), gaps: two},
		{name: "another count of I/O errors", saved: read(func(saved *storage.ObservationRecord) {
			saved.IOErrorCount = 3
		}), gaps: two},
		{name: "a live figure", saved: read(func(saved *storage.ObservationRecord) {
			saved.Source, saved.InventoryID, saved.Run, saved.WrittenInto = storage.ObservationSourceLive, nil, "", &settleVersion
		}), gaps: two},
		{name: "stopped with folders left", saved: read(func(saved *storage.ObservationRecord) { saved.BudgetCount = 1 }), gaps: two},
		{name: "holding a mount", saved: read(func(saved *storage.ObservationRecord) { saved.NestedMountCount = 1 }), gaps: two},
		{name: "refused an entry", saved: read(func(saved *storage.ObservationRecord) { saved.PermissionDeniedCount = 1 }), gaps: two},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := countsEveryRow(test.saved, test.gaps, false); got != test.want {
				t.Fatalf("countsEveryRow = %v, want %v", got, test.want)
			}

			plain := listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld)}
			added := append(slices.Clone(plain), fileRow("p/f/b", 7, settleOld))
			settled, err := settleSaved(test.saved, settleVersion, test.gaps, tallied(t, plain, false), tallied(t, added, false), "p/")
			if !test.want {
				if !errors.Is(err, errSavedElsewhere) {
					t.Fatalf("settleSaved = %v, want %v", err, errSavedElsewhere)
				}
				return
			}
			if err != nil || settled.Stats.Count != 6 || settled.Coverage != test.saved.Coverage || settled.IOErrorCount != test.saved.IOErrorCount {
				t.Fatalf("settled = %+v (%+v), %v; want 6 files with the saved coverage and unread counts", settled, settled.Stats, err)
			}
		})
	}
}

func TestUnreadGaps(t *testing.T) {
	metadata := func(unread int64) reader.Metadata {
		return reader.Metadata{Coverage: &reader.Coverage{Unreadable: &unread}}
	}
	for _, test := range []struct {
		before, after int64
		saved         *int64
		want          unreadGaps
		carries       bool
	}{
		{carries: true},
		{before: 1, after: 1, saved: new(int64(1)), want: unreadGaps{entries: 1, unreadOnly: true}, carries: true},
		{before: 1, after: 1, want: unreadGaps{entries: 1}},
		{before: 2, after: 1, saved: new(int64(1)), want: unreadGaps{entries: 1, changed: true}},
		{before: 1, after: 1, saved: new(int64(2)), want: unreadGaps{entries: 1}},
	} {
		got := gapsOf(metadata(test.before), metadata(test.after), test.saved)
		if got != test.want || got.carriesFigures() != test.carries {
			t.Errorf("gapsOf with %d previous and %d new unread entries = %+v, carries %v, want %+v, carries %v", test.before, test.after, got, got.carriesFigures(), test.want, test.carries)
		}
	}
}

// TestUnreadGapsOfPartialRanges compares versions whose refreshed ranges
// record places they could not read: a version that records one where the
// one replaced recorded none, or records the same count otherwise located,
// changed its unread entries, and no figure is carried across; one that
// records the same places carries a figure that counts them.
func TestUnreadGapsOfPartialRanges(t *testing.T) {
	zero := int64(0)
	listing := reader.Coverage{Unreadable: &zero}
	located := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0"), Unread: []reader.Unread{{Key: []byte("a/locked/"), Reason: reader.UnreadPermissionDenied}}}
	counted := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0"), UnreadTruncated: true, Unreadable: new(int64(1))}
	version := func(ranges ...reader.RefreshedRange) reader.Metadata {
		return reader.Metadata{Coverage: &listing, RefreshedRanges: ranges}
	}

	for _, test := range []struct {
		name          string
		before, after reader.Metadata
		saved         *int64
		want          unreadGaps
	}{
		{name: "a place recorded", before: version(), after: version(located), want: unreadGaps{entries: 1, changed: true}},
		{name: "the place read again", before: version(located), after: version(), saved: new(int64(1)), want: unreadGaps{changed: true}},
		{name: "the same place", before: version(located), after: version(located), saved: new(int64(1)), want: unreadGaps{entries: 1, unreadOnly: true}},
		{name: "as many places, no longer located", before: version(located), after: version(counted), saved: new(int64(1)), want: unreadGaps{entries: 1, changed: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := gapsOf(test.before, test.after, test.saved); got != test.want {
				t.Fatalf("gapsOf = %+v, want %+v", got, test.want)
			}
		})
	}
}

// TestVersionUnread counts what a version records of the entries it could
// not read: the listing's count, each recorded place once though a later
// refresh split its range, and a range of places too many to record by
// its count, or by one when that is no longer known; the places locate
// every entry only when nothing is counted otherwise.
func TestVersionUnread(t *testing.T) {
	place := func(key string) reader.Unread {
		return reader.Unread{Key: []byte(key), Reason: reader.UnreadPermissionDenied}
	}
	mount := func(key string) reader.Unread {
		return reader.Unread{Key: []byte(key), Reason: reader.UnreadOtherDevice}
	}
	split := []reader.RefreshedRange{
		{StartKey: []byte("a"), EndKey: []byte("a/b/"), Unread: []reader.Unread{place("a/")}},
		{StartKey: []byte("a/b/"), EndKey: []byte("a/b0"), Unread: []reader.Unread{place("a/b/x/"), place("a/b/y")}},
		{StartKey: []byte("a/b0"), EndKey: []byte("a0"), Unread: []reader.Unread{place("a/")}},
	}
	for _, test := range []struct {
		name     string
		listing  int64
		ranges   []reader.RefreshedRange
		count    int64
		counted  bool
		located  bool
		places   []string
		coverage bool
	}{
		{name: "a listing that read everything", counted: true, located: true},
		{name: "a listing's count", listing: 3, count: 3, counted: true},
		{name: "places in split ranges", ranges: split, count: 3, counted: true, located: true, places: []string{"a", "a/b/x", "a/b/y"}, coverage: true},
		{name: "places beside the listing's count", listing: 2, ranges: split, count: 3, places: []string{"a", "a/b/x", "a/b/y"}, coverage: true},
		{name: "places by their count", ranges: []reader.RefreshedRange{{UnreadTruncated: true, Unreadable: new(int64(1200))}}, count: 1200, coverage: true},
		{name: "a count no longer known", ranges: []reader.RefreshedRange{{UnreadTruncated: true}}, count: 1, coverage: true},
		{name: "a listing's count beside fewer places", listing: 4, ranges: split, count: 4, places: []string{"a", "a/b/x", "a/b/y"}, coverage: true},
		{name: "a nested mount alone", ranges: []reader.RefreshedRange{{StartKey: []byte("a"), EndKey: []byte("a0"), Unread: []reader.Unread{mount("a/mnt/")}}}, counted: true, located: true},
		{name: "a nested mount beside a place", ranges: []reader.RefreshedRange{{StartKey: []byte("a"), EndKey: []byte("a0"), Unread: []reader.Unread{place("a/locked/"), mount("a/mnt/")}}}, count: 1, counted: true, located: true, places: []string{"a/locked"}, coverage: true},
		{name: "a former mount whose row a later read restated", ranges: []reader.RefreshedRange{
			{StartKey: []byte("a"), EndKey: []byte("a/mnt/"), Unread: []reader.Unread{mount("a/mnt/")}},
			{StartKey: []byte("a/mnt/x0"), EndKey: []byte("a0"), Unread: []reader.Unread{mount("a/mnt/")}},
		}, count: 1, counted: true, located: true, places: []string{"a/mnt"}, coverage: true},
		{name: "nested mounts too many to record", ranges: []reader.RefreshedRange{{UnreadTruncated: true, Unreadable: new(int64(0))}}, count: 1, coverage: true},
		{name: "a listing's count beside a nested mount alone", listing: 10, ranges: []reader.RefreshedRange{{StartKey: []byte("a"), EndKey: []byte("a0"), Unread: []reader.Unread{mount("a/mnt/")}}}, count: 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			complete := test.listing == 0
			metadata := reader.Metadata{Coverage: &reader.Coverage{Unreadable: &test.listing, Complete: &complete}, RefreshedRanges: test.ranges}
			got := versionUnread(metadata)
			if got.count != test.count || got.counted != test.counted || got.located != test.located || !slices.Equal(got.places, test.places) {
				t.Fatalf("versionUnread = %+v, want %d entries (exact %t, located %t) at %q", got, test.count, test.counted, test.located, test.places)
			}
			if unreadEntries(metadata) != test.count {
				t.Fatalf("unreadEntries = %d, want %d", unreadEntries(metadata), test.count)
			}

			coverage := versionCoverage(metadata)
			if !test.coverage {
				if coverage != metadata.Coverage {
					t.Fatalf("coverage of a version with no partial range = %+v, want the listing's", coverage)
				}
				return
			}
			if *coverage.Unreadable != test.count || *coverage.Complete || *metadata.Coverage.Unreadable != test.listing {
				t.Fatalf("coverage = %d unreadable, complete %t; listing's now %d; want %d, incomplete, listing's kept", *coverage.Unreadable, *coverage.Complete, *metadata.Coverage.Unreadable, test.count)
			}
		})
	}
}

// TestSettleNewest: the newest time is known when the new rows are at
// least as new as the saved time, or the hidden rows were older than it;
// when the hidden rows may have held the newest file and the new rows are
// older, it is not.
func TestSettleNewest(t *testing.T) {
	sums := func(files int64, newest *time.Time) replacedRows {
		rows := listedRows{dirRow("p/f/")}
		for index := range files {
			rows = append(rows, fileRow("p/f/"+string(rune('a'+index)), 1, *newest))
		}
		return tallied(t, rows, false)
	}

	for _, test := range []struct {
		name            string
		parent          time.Time
		was, becomes    *time.Time
		files, replaced int64
		want            *time.Time
		wantErr         error
	}{
		{name: "the new rows are newer", parent: settleMid, was: &settleOld, becomes: &settleNew, files: 1, replaced: 1, want: &settleNew},
		{name: "the new rows are as new", parent: settleMid, was: &settleMid, becomes: &settleMid, files: 1, replaced: 1, want: &settleMid},
		{name: "the hidden rows were older", parent: settleNew, was: &settleOld, becomes: &settleMid, files: 1, replaced: 1, want: &settleNew},
		{name: "the hidden rows held no file", parent: settleNew, becomes: &settleMid, files: 0, replaced: 1, want: &settleNew},
		{name: "the newest file was hidden and the new rows are older", parent: settleNew, was: &settleNew, becomes: &settleMid, files: 1, replaced: 1, wantErr: errNewestRemoved},
		{name: "the newest file was hidden and nothing replaces it", parent: settleNew, was: &settleNew, files: 1, replaced: 0, wantErr: errNewestRemoved},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := savedDirectory(9, 100, 20*4096, test.parent)
			settled, err := settleSaved(saved, settleVersion, unreadGaps{}, sums(test.files, test.was), sums(test.replaced, test.becomes), "p/")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("settleSaved = %v, want %v", err, test.wantErr)
			}
			if test.wantErr == nil && !settled.Stats.ModifiedAt.Equal(*test.want) {
				t.Fatalf("newest = %v, want %v", settled.Stats.ModifiedAt, test.want)
			}
		})
	}

	// A directory that held no file takes the new rows' time.
	empty := savedDirectory(0, 0, 4096, settleOld)
	empty.Stats.ModifiedAt = nil
	settled, err := settleSaved(empty, settleVersion, unreadGaps{}, sums(0, nil), sums(1, &settleMid), "p/")
	if err != nil || !settled.Stats.ModifiedAt.Equal(settleMid) {
		t.Fatalf("an empty directory = (%+v, %v), want the new rows' time", settled.Stats, err)
	}
}

// TestSettleTotals: an inventory's totals are settled like a saved figure,
// an unknown total staying unknown, and measured again when its listing
// left something out or a guard on the rows fails.
func TestSettleTotals(t *testing.T) {
	hidden := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld)}, false)
	patch := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld), fileRow("p/f/b", 5, settleMid)}, false)
	files, size := int64(40), int64(1000)
	totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &size}

	settled, err := settleTotals(totals, false, unreadGaps{}, hidden, patch)
	if err != nil || *settled.ObjectCount != 41 || *settled.TotalBytes != 1005 || settled.AllocatedBytes != nil {
		t.Fatalf("settleTotals = (%+v, %v), want 41 files of 1005 bytes and no space on disk", settled, err)
	}
	if _, err := settleTotals(totals, true, unreadGaps{}, hidden, patch); !errors.Is(err, errSavedElsewhere) {
		t.Fatalf("a listing that left something out: %v, want %v", err, errSavedElsewhere)
	}
	if _, err := settleTotals(totals, true, unreadGaps{entries: 1}, hidden, patch); !errors.Is(err, errSavedElsewhere) {
		t.Fatalf("a listing with unread entries, past the limit on hard-linked files: %v, want %v", err, errSavedElsewhere)
	}
	settled, err = settleTotals(totals, true, unreadGaps{entries: 1, unreadOnly: true}, hidden, patch)
	if err != nil || *settled.ObjectCount != 41 || *settled.TotalBytes != 1005 {
		t.Fatalf("a listing truncated by its unread entries: (%+v, %v), want 41 files of 1005 bytes", settled, err)
	}

	two := uint32(2)
	linkedFile := fileRow("p/f/l", 1, settleOld)
	linkedFile.Links = &two
	linked := tallied(t, listedRows{dirRow("p/f/"), linkedFile}, false)
	if _, err := settleTotals(totals, false, unreadGaps{}, hidden, linked); !errors.Is(err, errRowsLinked) {
		t.Fatalf("a hard-linked file: %v, want %v", err, errRowsLinked)
	}
}

// TestTallyReplacedReadsOnlyTheReplacedKeys: the walked directory's path
// as a file's key, its subtree, and each restated directory's own row are
// summed; a sibling that sorts between them, and what a restated directory
// holds elsewhere, are not.
func TestTallyReplacedReadsOnlyTheReplacedKeys(t *testing.T) {
	rows := listedRows{
		dirRow("p/"),
		fileRow("p/a.txt", 1000, settleOld),
		fileRow("p/f", 3, settleOld),
		fileRow("p/f-1", 2000, settleOld),
		fileRow("p/f.txt", 4000, settleOld),
		dirRow("p/f/"),
		fileRow("p/f/a", 10, settleOld),
		dirRow("p/f/sub/"),
		fileRow("p/f/sub/b", 20, settleOld),
	}

	replaced := tallied(t, rows, true)
	under := replaced.under("p/")
	if under.Files != 3 || under.Size != 33 || under.Allocated != 6*4096 {
		t.Errorf("under p/ = %d files, %d bytes, %d on disk; want 3, 33, %d", under.Files, under.Size, under.Allocated, 6*4096)
	}
	if all := replaced.under(""); all.Files != under.Files || all.Size != under.Size || all.Allocated != under.Allocated {
		t.Errorf("under the root = %+v, want what p/ holds, %+v", all, under)
	}
	if !replaced.whole() || !replaced.singlyLinked() || !replaced.onRootDevice() {
		t.Errorf("guards = %+v, want all holding", replaced)
	}
}

// TestReplacedInRefusesARangeOfNoFolder: key ranges that are not one
// folder's subtree and keys alone, such as a Bucket's prefix that ends
// short of a "/", or no folder's range at all, name no replaced keys.
func TestReplacedInRefusesARangeOfNoFolder(t *testing.T) {
	for _, test := range []struct {
		name   string
		ranges []reader.RefreshedRange
	}{
		{name: "a prefix of no folder", ranges: []reader.RefreshedRange{{StartKey: []byte("p/f"), EndKey: []byte("p/g")}}},
		{name: "keys alone", ranges: []reader.RefreshedRange{{StartKey: []byte("p/f"), EndKey: []byte("p/f\x00")}}},
		{name: "two folders", ranges: []reader.RefreshedRange{{StartKey: []byte("p/"), EndKey: []byte("p0")}, {StartKey: []byte("q/"), EndKey: []byte("q0")}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if keys, err := replacedIn(test.ranges, nil); err == nil {
				t.Fatalf("replacedIn = %+v, want an error", keys)
			}
		})
	}
}

// rootRows is a listing's top level held in memory, read by the pages
// that find its root's device (localfs.InventoryRootDevice): a page of
// the root is every row, and a page under a directory is its one entry.
type rootRows struct {
	listedRows
}

func (rows rootRows) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	if len(request.Prefix) == 0 {
		return listing.Page{Entries: rows.listedRows}, nil
	}
	return listing.Page{Entries: []listing.Entry{fileRow(string(request.Prefix)+"f", 1, settleOld)}}, nil
}

// TestSameRootDevice: two versions of a listing read other paths alike
// only when both show one device for the listing's root.
func TestSameRootDevice(t *testing.T) {
	onDevice := func(device *uint64) localfs.Inventory {
		directory := dirRow("a/")
		directory.Device = device
		return localfs.Inventory{Lister: rootRows{listedRows{directory}}}
	}
	other := listedDevice + 1

	for _, test := range []struct {
		name          string
		before, after *uint64
		want          bool
	}{
		{name: "the same device", before: new(listedDevice), after: new(listedDevice), want: true},
		{name: "another device", before: new(listedDevice), after: &other},
		{name: "no device in the new version", before: new(listedDevice)},
		{name: "no device in either"},
	} {
		t.Run(test.name, func(t *testing.T) {
			same, err := sameRootDevice(t.Context(), onDevice(test.before), onDevice(test.after))
			if err != nil || same != test.want {
				t.Fatalf("sameRootDevice = %v, %v; want %v", same, err, test.want)
			}
		})
	}
}

// replacementInventory uses the in-memory page and walk with exact lookups
// that mark matching rows present.
type replacementInventory struct {
	reversedInventory
}

func (inventory replacementInventory) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	return listedRows(inventory.entries).Lookup(ctx, key)
}

// TestFilesystemSettlementWithNestedMounts compares ancestor settlement
// with an independent recount of the new inventory.
func TestFilesystemSettlementWithNestedMounts(t *testing.T) {
	unread := int64(1)
	other := listedDevice + 1
	mount := func(key string) listing.Entry {
		entry := dirRow(key)
		entry.Device = &other
		return entry
	}
	work := func(modified time.Time) []listing.Entry {
		return []listing.Entry{dirRow("p/"), dirRow("p/f/"), fileRow("p/f/a", 10, modified), fileRow("survivor", 1, settleNew)}
	}
	stable := append([]listing.Entry{mount("disk/")}, work(settleOld)...)
	newStable := append([]listing.Entry{mount("disk/")}, work(settleNew)...)
	newStable = append(newStable, fileRow("p/f/b", 7, settleNew))
	anchor := fileRow("a/file", 3, settleNew)
	anchor.Device = &other
	changedDevice := []listing.Entry{mount("a/"), anchor, mount("disk/"), fileRow("survivor", 1, settleNew)}
	restatedMount := []listing.Entry{dirRow("a/"), fileRow("a/file", 3, settleOld), mount("disk/"), mount("p/")}
	sortedRows := func(rows []listing.Entry) []listing.Entry {
		rows = slices.Clone(rows)
		slices.SortFunc(rows, func(left, right listing.Entry) int { return bytes.Compare(left.Key, right.Key) })
		return rows
	}
	for _, test := range []struct {
		name          string
		before, after []listing.Entry
		liveBefore    uint64
		restated      bool
		settles       bool
		sameDevice    bool
	}{
		{name: "sibling_mount", before: stable, after: newStable, settles: true, sameDevice: true},
		{name: "changed_device", before: stable, after: changedDevice},
		{name: "unknown_old_device", before: []listing.Entry{mount("disk/")}, after: newStable, liveBefore: listedDevice},
		{name: "unknown_new_device", before: stable, after: []listing.Entry{mount("disk/"), fileRow("survivor", 1, settleNew)}},
		{name: "boundary_appears", before: stable, after: append(slices.Clone(newStable), mount("p/f/m/")), sameDevice: true},
		{name: "boundary_disappears", before: append(slices.Clone(stable), mount("p/f/m/")), after: newStable, sameDevice: true},
		{name: "boundary_count_grows", before: append(slices.Clone(stable), mount("p/f/m/")), after: append(slices.Clone(newStable), mount("p/f/m/"), mount("p/f/n/")), sameDevice: true},
		{name: "boundary_stays_inside", before: append(slices.Clone(stable), mount("p/f/m/")), after: append(slices.Clone(newStable), mount("p/f/m/")), sameDevice: true},
		{name: "boundary_moves_inside", before: append(slices.Clone(stable), mount("p/f/m/")), after: append(slices.Clone(newStable), mount("p/f/n/")), sameDevice: true},
		{name: "boundary_in_restated_key", before: restatedMount, after: restatedMount, restated: true, sameDevice: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			oldRows := replacementInventory{reversedInventory{entries: sortedRows(test.before)}}
			newRows := replacementInventory{reversedInventory{entries: sortedRows(test.after)}}
			before := localfs.Inventory{Lister: oldRows, Unreadable: unread, UnreadEntriesOnly: &unread}
			if test.liveBefore != 0 {
				before.OpenRootDevice = func(context.Context) *uint64 { return &test.liveBefore }
			}
			after := localfs.Inventory{Lister: newRows, Unreadable: unread, UnreadEntriesOnly: &unread}

			recount := func(inventory localfs.Inventory) storage.ObservationRecord {
				t.Helper()
				results, err := localfs.ObserveInventory(ctx, inventory, observation.Target{}, []string{""}, "")
				if err != nil {
					t.Fatal(err)
				}
				record := storage.ObservationOf(results[0].Result)
				// Compare the byte count as read back from the record.
				record.Stats.Bytes = storage.ShownBytes(record.Stats.SizeBytes, record.Stats.AllocatedBytes)
				return record
			}
			saved := recount(before)
			saved.Source, saved.InventoryID, saved.Run = storage.ObservationSourceInventory, &settleVersion.InventoryID, settleVersion.ManifestSHA256
			if saved.NestedMountCount == 0 || saved.UnreadEntriesOnly == nil {
				t.Fatalf("saved root has %d mounts and unread-only count %v", saved.NestedMountCount, saved.UnreadEntriesOnly)
			}

			keys := replacedFolder(t, test.restated)
			hidden, patch, err := tallyFilesystemReplacement(ctx, before, after, keys, []string{""})
			if err != nil {
				t.Fatal(err)
			}

			ranges := &filesystemRanges{}
			measure := versionMeasure{
				capture: &versionCapture{
					inventory: storage.InventoryInUse{ID: settleVersion.InventoryID},
					handle:    storage.InventoryHandleRecord{ManifestSHA256: settleVersion.ManifestSHA256},
				},
				ranges:     ranges,
				rows:       newRows,
				metadata:   reader.Metadata{Coverage: &reader.Coverage{Unreadable: &unread}},
				gaps:       unreadGaps{entries: unread, unreadOnly: true},
				unreadOnly: &unread,
			}
			ancestors, err := measure.ancestors(ctx, []storage.SavedAncestor{{Observation: &saved}}, hidden, patch)
			if err != nil || len(ancestors) != 1 {
				t.Fatalf("ancestors = %+v, %v; want one root figure", ancestors, err)
			}

			var log strings.Builder
			browser := &inventoryBrowser{logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
			browser.logVersion(ctx, &storage.InventoryVersionUpdate{Ancestors: ancestors}, false, 0)
			wantLog := "parents_settled=0 parents_measured=1"
			if test.settles {
				wantLog = "parents_settled=1 parents_measured=0"
			}
			if !strings.Contains(log.String(), wantLog) {
				t.Fatalf("want %s; got %s", wantLog, log.String())
			}

			got, want := ancestors[0].Record, recount(after)
			got.Source, got.InventoryID, got.Run = "", nil, ""
			got.Stats.Bytes = storage.ShownBytes(got.Stats.SizeBytes, got.Stats.AllocatedBytes)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("ancestor stats = %+v, want %+v; mounts = %d, want %d; coverage = %s, want %s", got.Stats, want.Stats, got.NestedMountCount, want.NestedMountCount, got.Coverage, want.Coverage)
			}
			if test.settles {
				totals := func(rows replacementInventory) storage.InventoryTotals {
					t.Helper()
					full, err := tallyFilesystemScope(ctx, rows, int64(len(rows.entries)), nil, new(listedDevice), maxLinkedFiles)
					if err != nil {
						t.Fatal(err)
					}
					return storage.InventoryTotals{ObjectCount: &full.files, TotalBytes: full.size, AllocatedBytes: full.allocated}
				}
				got, err := settleTotals(totals(oldRows), true, measure.gaps, hidden, patch)
				if want := totals(newRows); err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("inventory totals = %+v, %v; want %+v", got, err, want)
				}
			}
			if same, err := sameRootDevice(ctx, before, after); err != nil || same != test.sameDevice {
				t.Fatalf("carry device guard = %v, %v; want %v", same, err, test.sameDevice)
			}
		})
	}
}

// TestFilesystemSettlementTallyLimits verifies that a stopped inventory
// tally cannot supply an unread-only qualifier or settle replaced rows.
func TestFilesystemSettlementTallyLimits(t *testing.T) {
	first := fileRow("p/f/a", 10, settleOld)
	first.Links, first.Inode = new(uint32(2)), new(uint64(1))
	second := fileRow("p/f/b", 20, settleNew)
	second.Links, second.Inode = new(uint32(2)), new(uint64(2))
	rows := reversedInventory{entries: []listing.Entry{dirRow("p/"), dirRow("p/f/"), first, second}}
	unread := int64(1)
	inventory := localfs.Inventory{Lister: rows, Unreadable: unread, UnreadEntriesOnly: &unread, MaxLinkedFiles: 1}

	t.Run("inventory_refresh", func(t *testing.T) {
		results, err := localfs.ObserveInventory(t.Context(), inventory, observation.Target{}, []string{""}, "")
		if err != nil {
			t.Fatal(err)
		}
		root := results[0].Result
		if root.UnreadEntriesOnly != nil || root.Stats.Count != 1 || root.Exclusions.IOError != unread {
			t.Fatalf("inventory refresh counted %d files, unread-only = %v, I/O errors = %d; want one file, no qualifier and one I/O error", root.Stats.Count, root.UnreadEntriesOnly, root.Exclusions.IOError)
		}
	})

	t.Run("replaced_rows", func(t *testing.T) {
		hidden, patch, err := tallyFilesystemReplacement(t.Context(), inventory, inventory, replacedFolder(t, false), []string{""})
		if err != nil || !hidden.limited || !patch.limited || !errors.Is(rowsSettle(hidden, patch), errRowsIncomplete) {
			t.Fatalf("replaced tally limit: hidden=%v patch=%v err=%v; want both tallies stopped", hidden.limited, patch.limited, err)
		}
	})

	t.Run("contents_page", func(t *testing.T) {
		linkedFiles := inventory.MaxLinkedFiles

		page, err := measurePage(t.Context(), reversedInventory{}, []string{"p/f/"}, nil, linkedFiles)
		if err != nil {
			t.Fatal(err)
		}
		// The page's collector enforces the same limit before feeding the
		// tally. Feed the empty page's tally directly to test its options.
		if err := page.tally.Add([]listing.Entry{first, second}); !errors.Is(err, du.ErrInodeLimit) {
			t.Fatalf("contents page tally returned %v; want %v", err, du.ErrInodeLimit)
		}
	})
}

// TestWithUnreadAsksWhereForARangeOfNestedMountsAlone hands on the
// inventory's gaps for a version whose listing counts unread entries
// without their places and that holds a range a refresh of a folder that
// is not registered wrote with a nested mount as its one place: the
// version says where its read's entries lie, so a path in that range is
// not truncated for the listing's count. A version whose ranges record no
// place truncates every path, as a fresh listing does.
func TestWithUnreadAsksWhereForARangeOfNestedMountsAlone(t *testing.T) {
	unread, complete := int64(428), false
	stop := "end_of_scope"
	coverage := &reader.Coverage{Unreadable: &unread, Complete: &complete, StopReason: &stop}
	mount := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0"), Unread: []reader.Unread{{Key: []byte("a/m/"), Reason: reader.UnreadOtherDevice}}}
	read := reader.RefreshedRange{StartKey: []byte("b/"), EndKey: []byte("b0")}
	gaps := placedGapReader{}

	for _, test := range []struct {
		name   string
		ranges []reader.RefreshedRange
		asks   bool
	}{
		{name: "a range of a nested mount alone", ranges: []reader.RefreshedRange{mount}, asks: true},
		{name: "a range read in full", ranges: []reader.RefreshedRange{read}},
		{name: "no range"},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata := reader.Metadata{Coverage: coverage, RefreshedRanges: test.ranges}
			listed := withUnread(localfs.Inventory{}, metadata, gaps, true)
			if (listed.Gaps != nil) != test.asks || listed.Unreadable != unread {
				t.Fatalf("gaps handed on %t, unreadable %d; want %t, %d", listed.Gaps != nil, listed.Unreadable, test.asks, unread)
			}
		})
	}
}

// placedGapReader is a gap reader that reports no gap.
type placedGapReader struct{}

func (placedGapReader) Gaps([]byte, bool) (view.Gaps, error) { return view.Gaps{}, nil }

// TestGapsOfAReadBackThatNowAsksOtherwise: the listing counts one unread
// entry, and a refresh of a recorded a nested mount at a/m as its one
// place, so a reader asked where the entry lies and found a/clean full.
// A refresh of a/m removed that place, so a reader now truncates every
// path: the two versions read the same rows otherwise, so no figure is
// carried, though both count the same one entry.
func TestGapsOfAReadBackThatNowAsksOtherwise(t *testing.T) {
	unread, complete := int64(1), false
	coverage := &reader.Coverage{Unreadable: &unread, Complete: &complete}
	mount := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0"), Unread: []reader.Unread{{Key: []byte("a/m/"), Reason: reader.UnreadOtherDevice}}}
	read := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0")}
	replaced := reader.Metadata{Coverage: coverage, RefreshedRanges: []reader.RefreshedRange{mount}}
	next := reader.Metadata{Coverage: coverage, RefreshedRanges: []reader.RefreshedRange{read}}

	gaps := gapsOf(replaced, next, &unread)
	if !gaps.changed || gaps.unreadOnly || gaps.carriesFigures() {
		t.Fatalf("gaps = %+v, want changed and carrying no figure", gaps)
	}
}

// TestVersionUnreadOfALocatedListing counts a listing that records where
// each entry it could not read lies (reader.Coverage.Located) by those
// places, but for nested mounts and those a refreshed range read again:
// the count stays exact and located.
func TestVersionUnreadOfALocatedListing(t *testing.T) {
	one, complete, stop := int64(1), false, "end_of_scope"
	coverage := &reader.Coverage{Unreadable: &one, Complete: &complete, StopReason: &stop, UnreadRecorded: true, Filters: []reader.Filter{}, Exclusions: []string{}, Unread: []reader.Unread{
		{Key: []byte("a/l/"), Reason: reader.UnreadPermissionDenied},
		{Key: []byte("b/m/"), Reason: reader.UnreadOtherDevice},
	}}
	for _, test := range []struct {
		name   string
		ranges []reader.RefreshedRange
		count  int64
	}{
		{name: "a range elsewhere", ranges: []reader.RefreshedRange{{StartKey: []byte("c/"), EndKey: []byte("c0")}}, count: 1},
		{name: "a range that read the place again", ranges: []reader.RefreshedRange{{StartKey: []byte("a/"), EndKey: []byte("a0")}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := versionUnread(reader.Metadata{Coverage: coverage, RefreshedRanges: test.ranges})
			if got.count != test.count || !got.counted || !got.located {
				t.Fatalf("versionUnread = %+v, want %d entries, exact and located", got, test.count)
			}
		})
	}
}

// TestVersionUnreadKeepsAListedPlaceARefreshBelowItLeaves: a refresh of
// a folder below a place the listing recorded restates the place's own
// row and reads no other part of it, so the place stays; ranges that
// together hold all of it read it again. A nested mount the listing met,
// whose count is 0, is a gap once a refresh below it releases it.
func TestVersionUnreadKeepsAListedPlaceARefreshBelowItLeaves(t *testing.T) {
	one, zero, incomplete, complete, stop := int64(1), int64(0), false, true, "end_of_scope"
	locked := &reader.Coverage{Unreadable: &one, Complete: &incomplete, StopReason: &stop, UnreadRecorded: true, Filters: []reader.Filter{}, Exclusions: []string{}, Unread: []reader.Unread{
		{Key: []byte("a/b/"), Reason: reader.UnreadPermissionDenied},
	}}
	mounted := &reader.Coverage{Unreadable: &zero, Complete: &complete, StopReason: &stop, UnreadRecorded: true, Filters: []reader.Filter{}, Exclusions: []string{}, Unread: []reader.Unread{
		{Key: []byte("m/"), Reason: reader.UnreadOtherDevice},
	}}
	row := func(key string) reader.RefreshedRange {
		return reader.RefreshedRange{StartKey: []byte(key), EndKey: append([]byte(key), 0)}
	}
	span := func(start, end string) reader.RefreshedRange {
		return reader.RefreshedRange{StartKey: []byte(start), EndKey: []byte(end)}
	}
	for _, test := range []struct {
		name     string
		coverage *reader.Coverage
		ranges   []reader.RefreshedRange
		places   []string
	}{
		{name: "a refresh below the place", coverage: locked, ranges: []reader.RefreshedRange{row("a/b/"), span("a/b/d/", "a/b/d0")}, places: []string{"a/b"}},
		{name: "ranges that hold all of the place", coverage: locked, ranges: []reader.RefreshedRange{span("a/b/", "a/b/d/"), span("a/b/d/", "a/b0")}},
		{name: "a refresh below a former mount", coverage: mounted, ranges: []reader.RefreshedRange{row("m/"), span("m/child/", "m/child0")}, places: []string{"m"}},
		{name: "a refresh beside a mount still held", coverage: mounted, ranges: []reader.RefreshedRange{span("n/", "n0")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := versionUnread(reader.Metadata{Coverage: test.coverage, RefreshedRanges: test.ranges})
			if !slices.Equal(got.places, test.places) || got.count != int64(len(test.places)) || !got.counted {
				t.Fatalf("versionUnread = %+v, want the places %q, counted exactly", got, test.places)
			}
		})
	}
}

type stubAncestorRanges struct {
	versionRanges
	measuredAt time.Time
}

func (stub stubAncestorRanges) key(path string) string {
	if path == "" {
		return ""
	}
	return path + "/"
}

func (stub stubAncestorRanges) measured(_ context.Context, _ versionMeasure, paths []string, _ bool) ([]observation.TargetResult, error) {
	results := make([]observation.TargetResult, len(paths))
	for i, path := range paths {
		if path == "missing" {
			results[i] = observation.TargetResult{Path: path, Meaningful: false}
			continue
		}
		results[i] = observation.TargetResult{
			Path:       path,
			Meaningful: true,
			Result: observation.Result{
				Kind:       observation.KindDirectory,
				Coverage:   observation.CoverageFull,
				ObservedAt: stub.measuredAt,
				Stats:      &observation.Stats{Count: 1, Bytes: 15},
			},
		}
	}
	return results, nil
}

// TestAncestorsRecomputesCurrentThrough verifies both saved-total settlement
// and full ancestor remeasurement recompute CurrentThroughAt from the final
// ancestor observation window rather than keeping a stale prior cutoff, while
// leaving unchanged ancestors untouched.
func TestAncestorsRecomputesCurrentThrough(t *testing.T) {
	baseStart := settleOld
	baseEnd := settleMid
	newEnd := settleNew
	staleThrough := baseStart.Add(-12 * time.Hour)

	savedSettle := savedDirectory(2, 20, 8192, settleOld)
	savedSettle.ObservedFrom = &baseStart
	savedSettle.ObservedAt = baseEnd
	savedSettle.CurrentThroughAt = staleThrough

	hidden := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 10, settleOld)}, false)
	patch := tallied(t, listedRows{dirRow("p/f/"), fileRow("p/f/a", 15, settleMid)}, false)

	// Verify settleSaved itself clears stale CurrentThroughAt.
	settledDirect, err := settleSaved(savedSettle, settleVersion, unreadGaps{}, hidden, patch, "")
	if err != nil {
		t.Fatalf("settleSaved: %v", err)
	}
	if !settledDirect.CurrentThroughAt.IsZero() {
		t.Fatalf("settleSaved left stale CurrentThroughAt = %v, want zero", settledDirect.CurrentThroughAt)
	}

	// Verify versionMeasure.ancestors recomputes CurrentThroughAt for both
	// saved-total adjustment ("") and ancestor remeasurement ("p"), where
	// ObservationOf initially stamped an older ObservedAt (baseEnd), and skips
	// unchanged ("missing").
	measure := versionMeasure{
		capture: &versionCapture{
			id:        extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}},
			inventory: storage.InventoryInUse{ID: settleVersion.InventoryID, ListingStartedAt: &baseStart, ListingFinishedAt: &baseEnd},
			handle:    storage.InventoryHandleRecord{ManifestSHA256: settleVersion.ManifestSHA256},
		},
		metadata: reader.Metadata{
			RefreshedRanges: []reader.RefreshedRange{
				{
					StartKey:          []byte("p/f/"),
					EndKey:            []byte("p/f0"),
					ListingStartedAt:  newEnd.Add(-time.Minute),
					ListingFinishedAt: newEnd,
				},
			},
		},
		ranges: stubAncestorRanges{measuredAt: baseEnd},
		readAt: newEnd,
	}

	ancestors, err := measure.ancestors(t.Context(), []storage.SavedAncestor{
		{Path: "", Observation: savedSettle},
		{Path: "p", Observation: nil},       // triggers remeasurement via measuredAncestors
		{Path: "missing", Observation: nil}, // triggers Unchanged=true
	}, hidden, patch)
	if err != nil {
		t.Fatalf("ancestors: %v", err)
	}

	byPath := map[string]storage.AncestorObservation{}
	for _, anc := range ancestors {
		byPath[anc.Path] = anc
	}

	rootAnc, ok := byPath[""]
	if !ok || !rootAnc.FromSaved {
		t.Fatalf("root ancestor = (%+v, %t), want FromSaved=true", rootAnc, ok)
	}
	if !rootAnc.Record.ObservedAt.Equal(newEnd) || !rootAnc.Record.CurrentThroughAt.Equal(newEnd) {
		t.Errorf("saved-settled root: ObservedAt=%v CurrentThroughAt=%v, want both %v (not stale %v)", rootAnc.Record.ObservedAt, rootAnc.Record.CurrentThroughAt, newEnd, staleThrough)
	}

	pAnc, ok := byPath["p"]
	if !ok || pAnc.FromSaved || pAnc.Unchanged {
		t.Fatalf("p ancestor = (%+v, %t), want remeasured (FromSaved=false, Unchanged=false)", pAnc, ok)
	}
	if !pAnc.Record.ObservedAt.Equal(newEnd) || !pAnc.Record.CurrentThroughAt.Equal(newEnd) {
		t.Errorf("remeasured p: ObservedAt=%v CurrentThroughAt=%v, want both %v (not stale %v)", pAnc.Record.ObservedAt, pAnc.Record.CurrentThroughAt, newEnd, baseEnd)
	}

	missingAnc, ok := byPath["missing"]
	if !ok || !missingAnc.Unchanged || !missingAnc.Record.CurrentThroughAt.IsZero() {
		t.Fatalf("missing ancestor = (%+v, %t), want Unchanged=true with zero Record", missingAnc, ok)
	}
}
