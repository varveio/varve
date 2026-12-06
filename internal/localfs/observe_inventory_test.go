// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	"github.com/varveio/varve/internal/observation"
)

// fakeInventory answers as swath's view of a filtered local listing does:
// it has no row for the root, a directory's key ends in "/", a path names a
// file or a directory, and a key it lacks is unknown without a reason, or
// absent when provesAbsence is set, as a reader that trusts the listing
// answers. entries are in key order.
type fakeInventory struct {
	entries       []listing.Entry
	provesAbsence bool
	walkErr       error

	// unread are places a partial refresh recorded, which a walk hands on
	// after its entries, as swath's view does.
	unread []listing.Unread
}

func (inventory *fakeInventory) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, entry := range inventory.entries {
		name, under := bytes.CutPrefix(entry.Key, request.Prefix)
		if under && len(name) > 0 && !bytes.Contains(bytes.TrimSuffix(name, []byte("/")), []byte("/")) && len(page.Entries) < request.Limit {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, nil
}

func (inventory *fakeInventory) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	for _, entry := range inventory.entries {
		if string(entry.Key) == string(key) || string(entry.Key) == string(key)+"/" {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	if inventory.provesAbsence {
		return listing.LookupResult{State: listing.LookupAbsent}, nil
	}
	return listing.LookupResult{}, nil
}

func (inventory *fakeInventory) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if inventory.walkErr != nil {
		return listing.WalkSummary{}, inventory.walkErr
	}
	for _, entry := range inventory.entries {
		if !bytes.HasPrefix(entry.Key, request.Prefix) {
			continue
		}
		if err := emit(listing.WalkBatch{Entries: []listing.Entry{entry}}); err != nil {
			return listing.WalkSummary{}, err
		}
	}
	var unread []listing.Unread
	for _, place := range inventory.unread {
		if bytes.HasPrefix(place.Key, request.Prefix) {
			unread = append(unread, place)
		}
	}
	if len(unread) > 0 {
		if err := emit(listing.WalkBatch{Unread: unread}); err != nil {
			return listing.WalkSummary{}, err
		}
	}
	return listing.WalkSummary{Unread: int64(len(unread))}, nil
}

func (inventory *fakeInventory) Close() error {
	return nil
}

// listed is one row of a fake inventory: a directory when key ends in "/",
// else a file with one link, of 4096 bytes on disk.
func listed(key string, device uint64) listing.Entry {
	blocks, links := int64(4096), uint32(1)
	entry := listing.Entry{Key: []byte(key), Kind: listing.KindFile, AllocatedBytes: &blocks, Device: &device, Links: &links}
	if strings.HasSuffix(key, "/") {
		entry.Kind = listing.KindDir
	}
	return entry
}

func observeFakeInventory(t *testing.T, inventory Inventory, paths []string) map[string]observation.TargetResult {
	t.Helper()

	inventory.ListedAt = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	results, err := ObserveInventory(context.Background(), inventory, observation.Target{Path: paths[0]}, paths, "test")
	if err != nil {
		t.Fatal(err)
	}

	byPath := make(map[string]observation.TargetResult, len(results))
	for _, result := range results {
		if result.Meaningful && !result.Result.ObservedAt.Equal(inventory.ListedAt) {
			t.Fatalf("%q observed at %s, not when listed", result.Path, result.Result.ObservedAt)
		}
		byPath[result.Path] = result
	}
	return byPath
}

// TestObserveInventoryStopsAtADirectoryOnAnotherDevice reads a listing of a
// tree with a mount point as a live walk reads the tree: the mount point
// counts no blocks and causes no shortfall. A path below it is not reached. The
// root's device is that of the directory the listing entered, whatever
// device a file directly in the root, itself a mount point, carries, and
// the root is not opened on this server.
func TestObserveInventoryStopsAtADirectoryOnAnotherDevice(t *testing.T) {
	entries := []listing.Entry{listed("a-file", 2), listed("home/", 1), listed("home/f", 1), listed("local.txt", 1), listed("mnt/", 2), listed("mnt/inside.txt", 2)}

	opened := func(context.Context) *uint64 {
		t.Error("the root was opened, though the listing entered a directory")
		return new(uint64(2))
	}

	results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}, OpenRootDevice: opened}, []string{"", "mnt", "mnt/inside.txt", "home"})

	nested := observation.Exclusions{NestedMount: 1}
	assertRootStats(t, results[""], 3, observation.CoverageFull)
	assertStats(t, results["mnt"], 0, 0, observation.CoverageFull)
	if results[""].Result.Exclusions != nested || results["mnt"].Result.Exclusions != nested {
		t.Fatalf("exclusions = %+v, %+v", results[""].Result.Exclusions, results["mnt"].Result.Exclusions)
	}
	if below := results["mnt/inside.txt"]; below.Meaningful || !below.Blocked {
		t.Fatalf("path below the mount point = %+v", below)
	}
	assertStats(t, results["home"], 1, 2*4096, observation.CoverageFull)
	if results["home"].Result.Exclusions != (observation.Exclusions{}) {
		t.Fatalf("home exclusions = %+v", results["home"].Result.Exclusions)
	}

	unread := int64(1)
	inventory := Inventory{Lister: &fakeInventory{entries: entries}, Unreadable: unread, UnreadEntriesOnly: &unread}
	mixed := observeFakeInventory(t, inventory, []string{""})[""].Result
	if mixed.Coverage != observation.CoverageTruncated || mixed.Exclusions != (observation.Exclusions{NestedMount: 1, IOError: 1}) ||
		mixed.UnreadEntriesOnly == nil || *mixed.UnreadEntriesOnly != unread {
		t.Fatalf("listed mount with unread entry = %+v, want one mount and one unplaced unread as the only shortfall", mixed)
	}
}

// TestObserveInventoryRootHasNoSpaceOnDisk reads the root of a listing
// that read every entry: it is complete, and its space on disk unknown,
// since the listing has no row for the root's own blocks, where a folder
// below it counts its own.
func TestObserveInventoryRootHasNoSpaceOnDisk(t *testing.T) {
	entries := []listing.Entry{listed("a.txt", 1), listed("sub/", 1), listed("sub/f", 1)}

	results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}}, []string{"", "sub"})

	assertRootStats(t, results[""], 2, observation.CoverageFull)
	if results[""].Result.Exclusions != (observation.Exclusions{}) {
		t.Fatalf("root exclusions = %+v", results[""].Result.Exclusions)
	}
	assertStats(t, results["sub"], 1, 2*4096, observation.CoverageFull)
}

// TestObserveInventoryRootDeviceFilesDisagree shows no device for the root
// from files directly in it, whether they show different devices or all
// show the same other one, since each may be mounted from another device:
// the root's device is the root's as this server opens it, so an empty
// directory on it is a plain directory, and is unknown when the root is
// not opened.
func TestObserveInventoryRootDeviceFilesDisagree(t *testing.T) {
	opened := func(context.Context) *uint64 { return new(uint64(7)) }

	for name, entries := range map[string][]listing.Entry{
		"one from another device":  {listed("a", 8), listed("b", 7), listed("empty/", 7)},
		"both from another device": {listed("a", 8), listed("b", 8), listed("empty/", 7)},
	} {
		t.Run(name, func(t *testing.T) {
			results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}, OpenRootDevice: opened}, []string{"", "empty"})
			assertRootStats(t, results[""], 2, observation.CoverageFull)
			assertStats(t, results["empty"], 0, 4096, observation.CoverageFull)
			if results[""].Result.Exclusions != (observation.Exclusions{}) || results["empty"].Result.Exclusions != (observation.Exclusions{}) {
				t.Fatalf("root = %+v, empty = %+v", results[""].Result, results["empty"].Result)
			}

			device, err := Inventory{Lister: &fakeInventory{entries: entries}}.RootDevice(context.Background())
			if err != nil || device != nil {
				t.Fatalf("root device without opening the root = %v, %v", device, err)
			}
		})
	}
}

// TestObserveInventoryRootDeviceOpened takes the root's device, when the
// listing shows none, from the root as this server opens it: an empty
// directory on it is a plain directory. Without it, no directory is known
// to be on the root's device, and coverage is truncated.
func TestObserveInventoryRootDeviceOpened(t *testing.T) {
	entries := []listing.Entry{listed("empty/", 1), listed("mnt/", 2)}
	opened := func(context.Context) *uint64 { return new(uint64(1)) }

	results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}, OpenRootDevice: opened}, []string{"", "empty"})
	assertStats(t, results["empty"], 0, 4096, observation.CoverageFull)
	if results[""].Result.Exclusions != (observation.Exclusions{NestedMount: 1}) {
		t.Fatalf("root with the opened root's device = %+v", results[""].Result)
	}

	results = observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}}, []string{"", "empty", "empty/below"})
	assertStats(t, results["empty"], 0, 0, observation.CoverageTruncated)
	if results[""].Result.Exclusions != (observation.Exclusions{IOError: 2}) || results["empty/below"].Meaningful || !results["empty/below"].Blocked {
		t.Fatalf("root without a device = %+v, empty/below = %+v", results[""].Result, results["empty/below"])
	}
}

func TestObserveInventoryUnknownDirectoryAllocation(t *testing.T) {
	unknown := listed("data/unknown/", 1)
	unknown.Device = nil
	entries := []listing.Entry{listed("data/", 1), listed("data/file", 1), unknown}
	inventory := Inventory{Lister: &fakeInventory{entries: entries}}

	t.Run("direct", func(t *testing.T) {
		results := observeFakeInventory(t, inventory, []string{"data/unknown"})
		assertStats(t, results["data/unknown"], 0, 0, observation.CoverageTruncated)
	})
	t.Run("ancestor", func(t *testing.T) {
		results := observeFakeInventory(t, inventory, []string{"data"})
		assertStats(t, results["data"], 1, 8192, observation.CoverageTruncated)
	})
}

func TestObserveInventoryStopsAtUnknownDirectoryOrKind(t *testing.T) {
	for _, kind := range []listing.Kind{listing.KindDir, listing.KindUnknown} {
		t.Run(kind.String(), func(t *testing.T) {
			unknown := listed("unknown/", 1)
			unknown.Kind, unknown.Device = kind, nil
			if kind == listing.KindUnknown {
				unknown.Key = []byte("unknown")
			}
			entries := []listing.Entry{listed("home/", 1), listed("home/file", 1), unknown, listed("unknown/hidden", 1)}
			results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}}, []string{"", "unknown/hidden"})
			root, hidden := results[""].Result, results["unknown/hidden"]
			if root.Coverage != observation.CoverageTruncated || root.Exclusions != (observation.Exclusions{IOError: 1}) ||
				root.Stats.Count != 1 || root.UnreadEntriesOnly != nil || hidden.Meaningful || !hidden.Blocked {
				t.Fatalf("unknown %s must truncate without counting its child or reporting a mount: root %+v, child %+v", kind, root, hidden)
			}
		})
	}
}

// TestObserveInventoryPublishesNothingAbsent leaves unobserved every path
// the listing does not hold, whether the reader calls it unknown or absent:
// a path with no row, a path below a file, and a directory whose row is
// missing though a row lies beneath it, which stays present.
func TestObserveInventoryPublishesNothingAbsent(t *testing.T) {
	entries := []listing.Entry{listed("a.txt", 1), listed("keep/", 1), listed("keep/f", 1), listed("orphan/child", 1)}

	for name, provesAbsence := range map[string]bool{"unknown": false, "absent": true} {
		t.Run(name, func(t *testing.T) {
			inventory := Inventory{Lister: &fakeInventory{entries: entries, provesAbsence: provesAbsence}}
			results := observeFakeInventory(t, inventory, []string{"", "a.txt", "a.txt/below", "gone", "keep", "orphan", "orphan/child"})

			for _, path := range []string{"a.txt/below", "gone", "orphan"} {
				if results[path].Meaningful {
					t.Errorf("%q, which the listing does not hold = %+v, want it not observed", path, results[path])
				}
			}
			for path, result := range results {
				if result.Result.Kind == observation.KindAbsent {
					t.Errorf("%q is published absent", path)
				}
			}
			if child := results["orphan/child"]; !child.Meaningful || child.Result.Kind != observation.KindFile || child.Result.Exact == nil {
				t.Errorf("row below a missing directory = %+v, want the file it is", child)
			}
			assertStats(t, results["keep"], 1, 2*4096, observation.CoverageFull)
		})
	}
}

// TestObserveInventoryExclusions leaves a path the listing left out by
// design, such as varve's own inventory folder, unobserved, and counts it
// nowhere else: the paths that hold it are not truncated for it and no
// counter counts it, so a folder holding it is complete and the root's only
// exclusion is its mount point.
func TestObserveInventoryExclusions(t *testing.T) {
	entries := []listing.Entry{listed("a.txt", 1), listed("data/", 1), listed("data/f", 1), listed("keep/", 1), listed("keep/f", 1), listed("mnt/", 2)}
	inventory := Inventory{Lister: &fakeInventory{entries: entries}, Excluded: []string{"data/inventories/", "mnt/out/", "out/"}}

	results := observeFakeInventory(t, inventory, []string{"", "data", "data/inventories", "keep", "mnt", "mnt/out", "out", "out/run"})

	assertRootStats(t, results[""], 3, observation.CoverageFull)
	if results[""].Result.Exclusions != (observation.Exclusions{NestedMount: 1}) {
		t.Fatalf("root exclusions = %+v", results[""].Result.Exclusions)
	}
	assertStats(t, results["data"], 1, 2*4096, observation.CoverageFull)
	if results["data"].Result.Exclusions != (observation.Exclusions{}) || results["data/inventories"].Meaningful {
		t.Fatalf("folder holding the exclusion = %+v, excluded folder = %+v", results["data"].Result, results["data/inventories"])
	}
	if results["mnt"].Result.Exclusions != (observation.Exclusions{NestedMount: 1}) || !results["mnt/out"].Blocked {
		t.Fatalf("mount point = %+v, exclusion beyond it = %+v", results["mnt"].Result.Exclusions, results["mnt/out"].Result.Exclusions)
	}
	assertStats(t, results["keep"], 1, 2*4096, observation.CoverageFull)
	if results["mnt/out"].Meaningful || results["out"].Meaningful || results["out/run"].Meaningful {
		t.Fatalf("excluded paths = %+v, %+v, %+v", results["mnt/out"], results["out"], results["out/run"])
	}
}

// TestObserveInventoryTruncatesForARowItCannotCount never counts as zero a
// row that lacks what the measure needs: an entry without a kind, a file
// without its space on disk, and a file with several links but no inode
// each truncate the paths that hold them.
func TestObserveInventoryTruncatesForARowItCannotCount(t *testing.T) {
	unresolved, unsized, unidentified := listed("keep/kind", 1), listed("keep/size", 1), listed("keep/twice", 1)
	unresolved.Kind = listing.KindUnknown
	unsized.AllocatedBytes = nil
	links := uint32(2)
	unidentified.Links = &links
	bare := listed("keep/bare/", 1)
	bare.AllocatedBytes = nil
	entries := []listing.Entry{listed("keep/", 1), bare, listed("keep/f", 1), unresolved, unsized, unidentified, listed("sub/", 1), listed("sub/f", 1)}

	results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}}, []string{"", "keep", "keep/size", "sub"})

	uncounted := observation.Exclusions{IOError: 4}
	// The directory and the file without their space on disk are
	// unmeasured entries of each directory above them, and the root's own
	// entry is another.
	for path, want := range map[string]observation.Stats{"": {Count: 2, Bytes: 4 * 4096, UnmeasuredEntries: 3}, "keep": {Count: 1, Bytes: 2 * 4096, UnmeasuredEntries: 2}} {
		got := results[path]
		if stats := got.Result.Stats; !got.Meaningful || got.Result.Kind != observation.KindDirectory || got.Result.Coverage != observation.CoverageTruncated || stats == nil ||
			stats.Count != want.Count || stats.Bytes != want.Bytes || stats.UnmeasuredEntries != want.UnmeasuredEntries {
			t.Fatalf("%q = %+v, stats %+v; want %+v, a truncated directory", path, got.Result, stats, want)
		}
	}
	if results[""].Result.Exclusions != uncounted || results["keep"].Result.Exclusions != uncounted || results["keep/size"].Meaningful {
		t.Fatalf("root = %+v, keep = %+v, a file without its size = %+v", results[""].Result.Exclusions, results["keep"].Result.Exclusions, results["keep/size"])
	}
	assertStats(t, results["sub"], 1, 2*4096, observation.CoverageFull)
}

// linkedFiles is an inventory of count files with two links each, enough
// names to pass the tally's limit on the hard-linked files it remembers.
type linkedFiles struct {
	*fakeInventory
	count int
}

func (inventory linkedFiles) Walk(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	blocks, links, device := int64(4096), uint32(2), uint64(1)
	batch := make([]listing.Entry, 0, 10_000)
	for inode := uint64(0); inode < uint64(inventory.count); inode++ {
		batch = append(batch, listing.Entry{Key: fmt.Appendf(nil, "f%07d", inode), Kind: listing.KindFile, AllocatedBytes: &blocks, Device: &device, Inode: &inode, Links: &links})
		if len(batch) < cap(batch) && inode+1 < uint64(inventory.count) {
			continue
		}
		if err := emit(listing.WalkBatch{Entries: batch}); err != nil {
			return listing.WalkSummary{}, err
		}
		batch = batch[:0]
	}
	return listing.WalkSummary{}, nil
}

// TestObserveInventoryHardLinkLimitTruncates stops at the tally's limit on
// hard-linked files as a live walk does: the totals gathered so far, as a
// lower bound, never a failed refresh. A stop among files alone leaves no
// folder unentered, and counts none over budget.
func TestObserveInventoryHardLinkLimitTruncates(t *testing.T) {
	inventory := Inventory{
		Lister:            linkedFiles{fakeInventory: &fakeInventory{}, count: 1_010_000},
		Unreadable:        1,
		UnreadEntriesOnly: new(int64(1)),
	}
	results := observeFakeInventory(t, inventory, []string{""})

	root := results[""].Result
	if root.Coverage != observation.CoverageTruncated || root.Exclusions != (observation.Exclusions{IOError: 1}) ||
		root.UnreadEntriesOnly != nil || root.Stats == nil || root.Stats.Count == 0 || root.Stats.Count > 1_000_000 {
		t.Fatalf("root past the hard-link limit = %+v, stats %+v", root, root.Stats)
	}
}

// TestObserveInventoryFailsWhenTheDatasetCannotBeRead returns a failed read
// of the inventory, where a live walk would publish a directory it could
// not open as truncated.
func TestObserveInventoryFailsWhenTheDatasetCannotBeRead(t *testing.T) {
	inventory := Inventory{Lister: &fakeInventory{entries: []listing.Entry{listed("a.txt", 1)}, walkErr: listing.ErrUnavailable}}

	_, err := ObserveInventory(context.Background(), inventory, observation.Target{}, []string{""}, "test")
	if !errors.Is(err, listing.ErrUnavailable) {
		t.Fatalf("error = %v", err)
	}
}

func assertStats(t *testing.T, result observation.TargetResult, count, bytes int64, coverage observation.Coverage) {
	t.Helper()

	stats := result.Result.Stats
	if !result.Meaningful || result.Result.Kind != observation.KindDirectory || stats == nil || stats.Count != count || stats.Bytes != bytes || stats.UnmeasuredEntries != 0 || result.Result.Coverage != coverage {
		t.Fatalf("%q = %#v, stats %#v; want %d entries, %d bytes, %s", result.Path, result.Result, stats, count, bytes, coverage)
	}
}

// assertRootStats checks the root's entries and coverage, and that its
// space on disk leaves out one entry: an inventory has no row for the
// root, so it records none of the root's own blocks.
func assertRootStats(t *testing.T, result observation.TargetResult, count int64, coverage observation.Coverage) {
	t.Helper()

	stats := result.Result.Stats
	if !result.Meaningful || result.Result.Kind != observation.KindDirectory || stats == nil || stats.Count != count || stats.UnmeasuredEntries != 1 || result.Result.Coverage != coverage {
		t.Fatalf("root = %#v, stats %#v; want %d entries, no space on disk, %s", result.Result, stats, count, coverage)
	}
}

// TestObserveInventoryUnplacedUnreadEntriesTruncateAFile reads a file from
// a listing that could not read some entries and does not say where: the
// file, found, is truncated as the folders are, since the listing cannot
// say the entries were not there.
func TestObserveInventoryUnplacedUnreadEntriesTruncateAFile(t *testing.T) {
	entries := []listing.Entry{listed("sub/", 1), listed("sub/f", 1)}

	results := observeFakeInventory(t, Inventory{Lister: &fakeInventory{entries: entries}, Unreadable: 2}, []string{"sub", "sub/f"})

	if file := results["sub/f"]; !file.Meaningful || file.Result.Kind != observation.KindFile || file.Result.Coverage != observation.CoverageTruncated || file.Result.Exclusions.IOError != 2 {
		t.Fatalf("file = %+v, want it found and truncated", file)
	}
	assertStats(t, results["sub"], 1, 2*4096, observation.CoverageTruncated)
}

// TestObserveInventoryLocatedUnreadTruncatesOnlyThePathsTheyBearOn reads a
// listing whose one unread entry, a folder a partial refresh could not
// open, has a recorded place: the paths at, above and below it are
// truncated with the inventory's count as their I/O errors, a sibling has
// the coverage its own entries give it, and the place the walk hands on is
// not counted again as a live walk's would be.
func TestObserveInventoryLocatedUnreadTruncatesOnlyThePathsTheyBearOn(t *testing.T) {
	entries := []listing.Entry{listed("a/", 1), listed("a/f", 1), listed("a/locked/", 1), listed("b/", 1), listed("b/g", 1)}
	lister := &fakeInventory{entries: entries, unread: []listing.Unread{{Key: []byte("a/locked/"), Reason: listing.ErrAuth}}}
	unread := int64(1)
	inventory := Inventory{Lister: lister, Unreadable: unread, UnreadEntriesOnly: &unread, Gaps: placedGaps{"a/locked/"}}

	results := observeFakeInventory(t, inventory, []string{"", "a", "a/locked", "a/locked/x", "b"})

	counted := observation.Exclusions{IOError: 1}
	for _, path := range []string{"", "a", "a/locked"} {
		result := results[path].Result
		if !results[path].Meaningful || result.Coverage != observation.CoverageTruncated || result.Exclusions != counted ||
			result.UnreadEntriesOnly == nil || *result.UnreadEntriesOnly != unread {
			t.Fatalf("%q = %+v, want truncated by the one unread entry alone", path, result)
		}
	}
	if below := results["a/locked/x"]; below.Meaningful {
		t.Fatalf("path below the unread place = %+v, want it not reached", below)
	}
	assertStats(t, results["b"], 1, 2*4096, observation.CoverageFull)
	if sibling := results["b"].Result; sibling.Exclusions != (observation.Exclusions{}) || sibling.UnreadEntriesOnly != nil {
		t.Fatalf("sibling = %+v, want nothing left out", sibling)
	}

	inventory.Gaps = nil
	if sibling := observeFakeInventory(t, inventory, []string{"b"})["b"].Result; sibling.Coverage != observation.CoverageTruncated || sibling.Exclusions != counted {
		t.Fatalf("sibling from a listing that does not locate its unread entry = %+v, want truncated", sibling)
	}
}

// TestObserveInventoryCountOnlyRangeTruncatesWhatItHolds reads a listing
// whose one unread entry has a place, beside a refreshed range that
// recorded only a count of places: a path the range holds is truncated
// whether the places were all nested mounts
// (view.Gaps.UnlocatedOtherDevice) or of any class, since the range
// records no key of a mount and a later read that clipped it cannot show
// the mount still stands.
func TestObserveInventoryCountOnlyRangeTruncatesWhatItHolds(t *testing.T) {
	entries := []listing.Entry{listed("a/", 1), listed("a/locked/", 1), listed("b/", 1), listed("b/g", 1)}
	lister := &fakeInventory{entries: entries, unread: []listing.Unread{{Key: []byte("a/locked/"), Reason: listing.ErrAuth}}}
	unread := int64(1)
	for _, otherDevice := range []bool{true, false} {
		inventory := Inventory{Lister: lister, Unreadable: unread, UnreadEntriesOnly: &unread, Gaps: countedGaps{placed: placedGaps{"a/locked/"}, under: "b/", otherDevice: otherDevice}}
		if b := observeFakeInventory(t, inventory, []string{"", "b"})["b"].Result; b.Coverage != observation.CoverageTruncated || b.Exclusions.IOError != unread {
			t.Fatalf("b in a range of places counted alone, all mounts %t = %+v, want truncated", otherDevice, b)
		}
	}
}

// countedGaps answers Gaps as placed does, but for keys at or under
// under, a refreshed range that recorded only a count of places: all on
// another device with otherDevice, else of any class.
type countedGaps struct {
	placed      placedGaps
	under       string
	otherDevice bool
}

func (counted countedGaps) Gaps(key []byte, subtree bool) (view.Gaps, error) {
	gaps, err := counted.placed.Gaps(key, subtree)
	if strings.HasPrefix(string(key), counted.under) {
		gaps.Unlocated, gaps.UnlocatedOtherDevice = !counted.otherDevice, counted.otherDevice
	}
	return gaps, err
}

// placedGaps answers Gaps for places no later read restated: a place
// bears on a key at, above or below it.
type placedGaps []string

func (places placedGaps) Gaps(key []byte, _ bool) (view.Gaps, error) {
	var gaps view.Gaps
	for _, place := range places {
		if strings.HasPrefix(string(key), place) || strings.HasPrefix(place, string(key)) || string(key) == strings.TrimSuffix(place, "/") {
			gaps.Unread = append(gaps.Unread, listing.Unread{Key: []byte(place), Reason: listing.ErrAuth})
		}
	}
	return gaps, nil
}
