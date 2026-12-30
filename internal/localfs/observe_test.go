// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

// Live fixtures need Unix allocated blocks, device IDs, or FIFOs.
package localfs

import (
	"context"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
	"golang.org/x/sys/unix"
)

func TestObserveManyTotalsEveryDirectoryPathFromOneWalk(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "big"), make([]byte, 64<<10))
	writeFile(t, filepath.Join(root, "top"), []byte("one"))
	mustMkdir(t, filepath.Join(root, "runs"))
	writeFile(t, filepath.Join(root, "runs", "direct"), []byte("four"))
	mustMkdir(t, filepath.Join(root, "runs", "nested"))
	deep := filepath.Join(root, "runs", "nested", "deep")
	writeFile(t, deep, []byte("five!"))
	if err := os.Link(deep, filepath.Join(root, "runs", "hard")); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, outside, filepath.Join(root, "runs", "link"))
	if err := unix.Mkfifo(filepath.Join(root, "runs", "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Date(2026, 8, 15, 13, 0, 0, 0, time.UTC)
	if err := os.Chtimes(deep, later, later); err != nil {
		t.Fatal(err)
	}

	results := observeMany(t, root, "", []string{"", "runs", "runs/nested", "runs-old"}, observation.Limits{})

	top, runs, direct := filepath.Join(root, "top"), filepath.Join(root, "runs"), filepath.Join(root, "runs", "direct")
	nested, link, fifo := filepath.Join(root, "runs", "nested"), filepath.Join(root, "runs", "link"), filepath.Join(root, "runs", "fifo")
	// By du's rules: every directory's own blocks, the root's included, and
	// the hard-linked file's once; the symbolic link and the FIFO add their
	// own blocks and no count.
	assertStats(t, results[0], 3, onDisk(t, root, top, runs, direct, nested, deep, link, fifo), observation.CoverageFull)
	assertStats(t, results[1], 2, onDisk(t, runs, direct, nested, deep, link, fifo), observation.CoverageFull)
	assertStats(t, results[2], 1, onDisk(t, nested, deep), observation.CoverageFull)
	if results[0].Result.Exclusions.Symlink != 1 || results[2].Result.Exclusions.Symlink != 0 {
		t.Fatalf("symlink diagnostics = %#v / %#v", results[0].Result.Exclusions, results[2].Result.Exclusions)
	}
	if modified := results[2].Result.Stats.ModifiedAt; modified == nil || !modified.Equal(later) {
		t.Fatalf("modified time = %v", modified)
	}
	if !results[3].Meaningful || results[3].Result.Kind != observation.KindAbsent {
		t.Fatalf("component sibling = %#v", results[3])
	}
	if !results[0].Result.StartedAt.Equal(results[2].Result.StartedAt) || !results[0].Result.ObservedAt.Equal(results[2].Result.ObservedAt) {
		t.Fatalf("results do not share one observation window: %#v", results)
	}
}

// TestObserveManyCountsAHardLinkedFileOnceWithinEachPath gives one file a
// name in two sibling registered paths: each counts it, as du -s on it
// alone does, and their registered parent counts it once.
func TestObserveManyCountsAHardLinkedFileOnceWithinEachPath(t *testing.T) {
	root := t.TempDir()
	data, project, store := filepath.Join(root, "data"), filepath.Join(root, "data", "project"), filepath.Join(root, "data", "store")
	for _, directory := range []string{data, project, store} {
		mustMkdir(t, directory)
	}
	file := filepath.Join(project, "file")
	writeFile(t, file, make([]byte, 64<<10))
	if err := os.Link(file, filepath.Join(store, "file")); err != nil {
		t.Skipf("the test filesystem refuses a hard link: %v", err)
	}

	results := observeMany(t, root, "data", []string{"data", "data/project", "data/store"}, observation.Limits{})

	assertStats(t, results[0], 1, onDisk(t, data, project, store, file), observation.CoverageFull)
	assertStats(t, results[1], 1, onDisk(t, project, file), observation.CoverageFull)
	assertStats(t, results[2], 1, onDisk(t, store, file), observation.CoverageFull)
}

func TestObserveManyEmptyDirectoryReportsItsOwnBlocks(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "empty")
	mustMkdir(t, empty)

	nested := observeMany(t, root, "", []string{"", "empty"}, observation.Limits{})
	addressed := observeMany(t, root, "empty", []string{"empty"}, observation.Limits{})

	assertStats(t, nested[0], 0, onDisk(t, root, empty), observation.CoverageFull)
	assertStats(t, nested[1], 0, onDisk(t, empty), observation.CoverageFull)
	assertStats(t, addressed[0], 0, onDisk(t, empty), observation.CoverageFull)
}

// TestObserveManyTruncatedTotalsNeverExceedCompleteOnes stops a refresh
// after each possible number of entries: no answered path's count or bytes
// may pass those of the complete refresh.
func TestObserveManyTruncatedTotalsNeverExceedCompleteOnes(t *testing.T) {
	root := t.TempDir()
	for _, directory := range []string{"a", "a/b", "c", "c/d"} {
		mustMkdir(t, filepath.Join(root, directory))
	}
	first := filepath.Join(root, "a", "first")
	writeFile(t, first, make([]byte, 32<<10))
	writeFile(t, filepath.Join(root, "a", "second"), make([]byte, 16<<10))
	writeFile(t, filepath.Join(root, "a", "b", "third"), []byte("third"))
	for _, name := range []string{"a/b/linked", "c/linked"} {
		if err := os.Link(first, filepath.Join(root, name)); err != nil {
			t.Skipf("the test filesystem refuses a hard link: %v", err)
		}
	}
	testtemp.Symlink(t, first, filepath.Join(root, "c", "link"))
	paths := []string{"", "a", "a/b", "c", "c/d"}

	complete := observeMany(t, root, "", paths, observation.Limits{})

	for limit := int64(1); limit <= 12; limit++ {
		truncated := observeMany(t, root, "", paths, observation.Limits{MaxEntries: limit})
		for index, result := range truncated {
			if !result.Meaningful {
				continue
			}
			got, want := result.Result.Stats, complete[index].Result.Stats
			if got == nil || got.Count > want.Count || got.Bytes > want.Bytes {
				t.Fatalf("limit %d, %q = %#v; complete %#v", limit, paths[index], got, want)
			}
		}
	}
}

// TestObserveManyExcludesWhatTheTallyCannotCount feeds the walk entries
// without space on disk or identity: each truncates its paths as an IO
// error and counts in no figure, while directories' own blocks count.
func TestObserveManyExcludesWhatTheTallyCannotCount(t *testing.T) {
	blocks, one, two := int64(4096), uint32(1), uint32(2)
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{"a": presentDirectory("a", 1)},
		walk: []listing.WalkBatch{{Entries: []listing.Entry{
			{Key: []byte("a/"), Kind: listing.KindDir, AllocatedBytes: &blocks, Device: new(uint64(1))},
			{Key: []byte("a/counted"), Kind: listing.KindFile, AllocatedBytes: &blocks, Links: &one},
			{Key: []byte("a/unsized"), Kind: listing.KindFile, Links: &one},
			{Key: []byte("a/unidentified"), Kind: listing.KindFile, AllocatedBytes: &blocks, Links: &two},
			{Key: []byte("a/unstatted/"), Kind: listing.KindDir},
		}}},
	}

	results := observeFake(t, lister, []string{"", "a"}, fileMetadata{Device: 1, Allocated: 512})

	for index, bytes := range []int64{512 + 2*blocks, 2 * blocks} {
		result := results[index].Result
		if result.Stats.Count != 1 || result.Stats.Bytes != bytes || result.Coverage != observation.CoverageTruncated || result.Exclusions != (observation.Exclusions{IOError: 3}) {
			t.Fatalf("%q = %#v, stats %#v", results[index].Path, result, result.Stats)
		}
	}
}

func TestObserveManyPublishesLookupKindsAndAbsenceBelowThem(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "1"), []byte("outside"))
	writeFile(t, filepath.Join(root, "file"), []byte("hello"))
	testtemp.Symlink(t, outside, filepath.Join(root, "link"))
	if err := unix.Mkfifo(filepath.Join(root, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(root, "file"), 1<<30); err != nil {
		t.Fatal(err)
	}

	paths := []string{"", "file", "file/below", "link", "link/1", "fifo", "missing", "missing/below"}
	results := observeMany(t, root, "", paths, observation.Limits{})

	file := results[1].Result
	if file.Kind != observation.KindFile || file.Exact == nil || file.Exact.SizeBytes == nil || *file.Exact.SizeBytes != 1<<30 || file.Exact.Bytes != onDisk(t, filepath.Join(root, "file")) || file.Exact.ModifiedAt == nil || file.Stats != nil {
		t.Fatalf("sparse file = %#v", file)
	}
	if link := results[3].Result; link.Kind != observation.KindSymlink || link.Exact != nil || link.Stats != nil || link.Exclusions.Symlink != 1 {
		t.Fatalf("symlink = %#v", link)
	}
	if fifo := results[5].Result; fifo.Kind != observation.KindOther || fifo.Exact != nil || fifo.Stats != nil {
		t.Fatalf("fifo = %#v", fifo)
	}
	for _, index := range []int{2, 4, 6, 7} {
		if !results[index].Meaningful || results[index].Result.Kind != observation.KindAbsent || results[index].Result.Coverage != observation.CoverageFull {
			t.Fatalf("%s = %#v", paths[index], results[index])
		}
	}
	assertStats(t, results[0], 1, onDisk(t, root, filepath.Join(root, "file"), filepath.Join(root, "link"), filepath.Join(root, "fifo")), observation.CoverageFull)
}

func TestObserveManyKeepsAFilesModificationTimeToTheNanosecond(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a")
	writeFile(t, file, []byte("abcd"))
	modified := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
	if err := os.Chtimes(file, modified, modified); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(modified) {
		t.Skipf("filesystem keeps %v of %v", info.ModTime(), modified)
	}

	for _, target := range []string{"", "a"} {
		paths := []string{target}
		if target == "" {
			paths = append(paths, "a")
		}
		results := observeMany(t, root, target, paths, observation.Limits{})
		exact := results[len(results)-1].Result.Exact
		if exact == nil || exact.ModifiedAt == nil || !exact.ModifiedAt.Equal(modified) {
			t.Fatalf("target %q: file = %#v, want modified at %v", target, exact, modified)
		}
	}
}

func TestObserveManyKeepsTheNanosecondsOfAFileItCannotRead(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a")
	writeFile(t, file, []byte("abcd"))
	modified := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
	if err := os.Chtimes(file, modified, modified); err != nil {
		t.Fatal(err)
	}
	testtemp.Unreadable(t, file)
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(modified) {
		t.Skipf("filesystem keeps %v of %v", info.ModTime(), modified)
	}

	exact := observeMany(t, root, "a", []string{"a"}, observation.Limits{})[0].Result.Exact
	if exact == nil || exact.ModifiedAt == nil || !exact.ModifiedAt.Equal(modified) {
		t.Fatalf("file = %#v, want modified at %v", exact, modified)
	}
}

func TestObserveManyAddressedFileOrSymlinkHasNoWalk(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "1"), []byte("outside"))
	writeFile(t, filepath.Join(root, "file"), []byte("hello"))
	testtemp.Symlink(t, outside, filepath.Join(root, "link"))

	file := observeMany(t, root, "file", []string{"file", "file/x"}, observation.Limits{})
	if file[0].Result.Kind != observation.KindFile || file[1].Result.Kind != observation.KindAbsent {
		t.Fatalf("file = %#v", file)
	}
	link := observeMany(t, root, "link", []string{"link", "link/1"}, observation.Limits{})
	if link[0].Result.Kind != observation.KindSymlink || link[1].Result.Kind != observation.KindAbsent {
		t.Fatalf("symlink = %#v", link)
	}
}

func TestObserveManyDoesNotReachPastASymlinkedAncestor(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	mustMkdir(t, filepath.Join(outside, "dir"))
	testtemp.Symlink(t, outside, filepath.Join(root, "link"))
	mustMkdir(t, filepath.Join(root, "dir"))

	results := observeMany(t, root, "dir", []string{"dir"}, observation.Limits{})
	if !results[0].Meaningful {
		t.Fatalf("dir = %#v", results[0])
	}

	bound := mustBindSource(t, root)
	through, err := observation.ObserveMany(context.Background(), bound, observation.Target{Path: "link/dir"}, []string{"link/dir"}, observation.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if through[0].Meaningful || through[0].Result.Exclusions.Symlink != 1 {
		t.Fatalf("path through a symlink = %#v", through[0])
	}
}

func TestObserveManyTruncatesOnlyThePathsHoldingAnUnreadDirectory(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "a"))
	locked := filepath.Join(root, "a", "locked")
	mustMkdir(t, locked)
	writeFile(t, filepath.Join(locked, "x"), []byte("unread"))
	mustMkdir(t, filepath.Join(root, "b"))
	writeFile(t, filepath.Join(root, "b", "y"), []byte("read"))
	testtemp.Unreadable(t, locked)

	results := observeMany(t, root, "", []string{"", "a", "a/locked", "a/locked/x", "b"}, observation.Limits{})

	for _, index := range []int{0, 1, 2} {
		result := results[index].Result
		if !results[index].Meaningful || result.Coverage != observation.CoverageTruncated || result.Exclusions.PermissionDenied != 1 {
			t.Fatalf("path %d = %#v", index, results[index])
		}
	}
	if results[3].Meaningful || results[3].Result.Exclusions.PermissionDenied != 1 {
		t.Fatalf("path below the unread directory = %#v", results[3])
	}
	assertStats(t, results[4], 1, onDisk(t, filepath.Join(root, "b"), filepath.Join(root, "b", "y")), observation.CoverageFull)

	// The walk cannot open it; its own blocks come from its lookup.
	addressed := observeMany(t, root, "a/locked", []string{"a/locked"}, observation.Limits{})
	assertStats(t, addressed[0], 0, onDisk(t, locked), observation.CoverageTruncated)
	if addressed[0].Result.Exclusions.PermissionDenied != 1 {
		t.Fatalf("addressed unread directory = %#v", addressed[0])
	}
}

// TestObserveManyEntryLimitAnswersWhatTheWalkReached stops a walk of the
// root after one entry: the root is truncated, and of the two paths in it
// at most the one the walk handed on is answered.
func TestObserveManyEntryLimitAnswersWhatTheWalkReached(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "a"))
	mustMkdir(t, filepath.Join(root, "a", "b"))
	for _, name := range []string{"1", "2", "3"} {
		writeFile(t, filepath.Join(root, "a", "b", name), []byte(name))
	}
	writeFile(t, filepath.Join(root, "file"), []byte("exact"))

	results := observeMany(t, root, "", []string{"", "a", "file"}, observation.Limits{MaxEntries: 1})

	if addressed := results[0]; !addressed.Meaningful || addressed.Result.Coverage != observation.CoverageTruncated || addressed.Result.Stats == nil {
		t.Fatalf("root = %#v", addressed)
	}
	if results[1].Meaningful && results[2].Meaningful {
		t.Fatalf("both paths answered after one entry: %#v", results[1:])
	}
	if directory := results[1]; directory.Meaningful && directory.Result.Coverage != observation.CoverageTruncated {
		t.Fatalf("directory = %#v", directory)
	}

	files := observeMany(t, root, "a/b", []string{"a/b"}, observation.Limits{MaxEntries: 2})
	if count := files[0].Result.Stats.Count; count > 2 {
		t.Fatalf("counted %d files past a limit of two entries", count)
	}
}

func TestObserveManyUnreadBeforeEntryLimit(t *testing.T) {
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{"data": presentDirectory("data", 1)},
		walk: []listing.WalkBatch{
			{Unread: []listing.Unread{{Key: []byte("data/locked/"), Reason: listing.ErrAuth}}},
			{Entries: []listing.Entry{walkedDirectory("data/deep/"), walkedDirectory("data/deep/next/")}},
		},
		held: map[string][]listing.Entry{"data/deep/next/": {walkedFile("data/deep/next/file")}},
	}

	result := observeFakeWithin(t, lister, []string{"data"}, fileMetadata{Device: 1}, 1)[0].Result
	if result.Coverage != observation.CoverageTruncated || result.Exclusions.PermissionDenied != 1 || result.Exclusions.Budget == 0 {
		t.Fatalf("want an unread entry followed by a budget stop, got %#v", result)
	}
	if result.UnreadEntriesOnly != nil {
		t.Fatalf("unread_entries_only = %d after the walk hit its budget", *result.UnreadEntriesOnly)
	}
}

// TestObserveManyEntryLimitDoesNotCountTheAddressedDirectory reads a
// directory with exactly as many entries below it as the limit allows: the
// walk hands on the directory's own entry too, which the limit does not
// count, and the read ends whole.
func TestObserveManyEntryLimitDoesNotCountTheAddressedDirectory(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "a"))
	for _, name := range []string{"1", "2", "3"} {
		writeFile(t, filepath.Join(root, "a", name), []byte(name))
	}

	results := observeMany(t, root, "a", []string{"a"}, observation.Limits{MaxEntries: 3})

	if result := results[0].Result; result.Coverage != observation.CoverageFull || result.Exclusions != (observation.Exclusions{}) || result.Stats.Count != 3 {
		t.Fatalf("a with exactly three entries under a limit of three = %#v", result)
	}
}

// TestObserveManyEntryLimitLeavesAPathTheWalkDidNotReach registers a file
// the walk meets only after its limit: its lookup found it, but the read
// stopped before it, so it gets no answer.
func TestObserveManyEntryLimitLeavesAPathTheWalkDidNotReach(t *testing.T) {
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{
			"data":     presentDirectory("data", 1),
			"data/far": presentFile("data/far"),
		},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{walkedDirectory("data/"), walkedFile("data/1"), walkedFile("data/2")}},
			{Entries: []listing.Entry{walkedFile("data/far")}},
		},
	}

	results := observeFakeWithin(t, lister, []string{"data", "data/far"}, fileMetadata{Device: 1}, 2)

	if addressed := results[0].Result; !results[0].Meaningful || addressed.Coverage != observation.CoverageTruncated || addressed.Stats.Count != 2 {
		t.Fatalf("data = %#v", results[0])
	}
	if results[1].Meaningful {
		t.Fatalf("a file past the limit was answered: %#v", results[1])
	}
}

// TestObserveManyEntryLimitCountsTheFoldersItDidNotEnter stops one walk
// after it met a folder it had not entered, and another among files alone:
// over_budget counts that folder in the paths that hold it, and is zero
// for a stop among files.
func TestObserveManyEntryLimitCountsTheFoldersItDidNotEnter(t *testing.T) {
	folder := &fakeLister{
		lookups: map[string]listing.LookupResult{
			"data":     presentDirectory("data", 1),
			"data/sub": presentDirectory("data/sub", 1),
			"data/run": presentDirectory("data/run", 1),
		},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{walkedDirectory("data/"), walkedDirectory("data/run/"), walkedDirectory("data/sub/"), walkedFile("data/1")}},
			{Entries: []listing.Entry{walkedFile("data/run/1"), walkedFile("data/run/2")}},
		},
		held: map[string][]listing.Entry{"data/sub/": {walkedFile("data/sub/1")}},
	}
	files := &fakeLister{
		lookups: map[string]listing.LookupResult{"data": presentDirectory("data", 1)},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{walkedDirectory("data/"), walkedFile("data/1"), walkedFile("data/2"), walkedFile("data/3")}},
		},
	}

	met := observeFakeWithin(t, folder, []string{"data", "data/sub", "data/run"}, fileMetadata{Device: 1}, 4)
	stoppedAmongFiles := observeFakeWithin(t, files, []string{"data"}, fileMetadata{Device: 1}, 2)

	for index, want := range []int64{1, 1, 0} {
		if result := met[index]; !result.Meaningful || result.Result.Coverage != observation.CoverageTruncated || result.Result.Exclusions.Budget != want {
			t.Fatalf("%q = %#v, want truncated with over_budget %d", result.Path, result, want)
		}
	}
	if result := stoppedAmongFiles[0].Result; result.Coverage != observation.CoverageTruncated || result.Exclusions != (observation.Exclusions{}) {
		t.Fatalf("a stop among files = %#v, want truncated with over_budget 0", result)
	}
}

// TestObserveManyEntryLimitDoesNotCountAnEmptyFolder stops a walk among
// files after it met an empty folder: the folder left nothing out, so it is
// no folder over budget, and its own path, which the walk handed on, is
// read whole.
func TestObserveManyEntryLimitDoesNotCountAnEmptyFolder(t *testing.T) {
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{
			"data":       presentDirectory("data", 1),
			"data/empty": presentDirectory("data/empty", 1),
		},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{walkedDirectory("data/"), walkedDirectory("data/empty/"), walkedFile("data/1")}},
			{Entries: []listing.Entry{walkedFile("data/2"), walkedFile("data/3")}},
		},
	}

	results := observeFakeWithin(t, lister, []string{"data", "data/empty"}, fileMetadata{Device: 1}, 2)

	if result := results[0]; result.Result.Coverage != observation.CoverageTruncated || result.Result.Exclusions != (observation.Exclusions{}) {
		t.Fatalf("data = %#v, want truncated with over_budget 0", result)
	}
	if result := results[1]; !result.Meaningful || result.Result.Coverage != observation.CoverageFull || result.Result.Exclusions != (observation.Exclusions{}) || result.Result.Stats.Count != 0 {
		t.Fatalf("data/empty = %#v, want full", result)
	}
}

// TestObserveManyEntryLimitTruncatesAFolderReplacedBeforeItsProbe stops a
// walk after it tallied a registered folder's own blocks and before it
// entered the folder. The folder is then renamed away and an empty one of
// another inode and size put at its path: the probe finds nothing below
// the path, but not the folder the walk met, so the path stays truncated
// and its folder over budget.
func TestObserveManyEntryLimitTruncatesAFolderReplacedBeforeItsProbe(t *testing.T) {
	device, inode, allocated := uint64(1), uint64(77), int64(8192)
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{
			"data":   presentDirectory("data", 1),
			"data/a": presentDirectory("data/a", 1),
		},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{walkedDirectory("data/"), walkedDirectory("data/a/"), walkedFile("data/1")}},
			{Entries: []listing.Entry{walkedFile("data/a/1")}},
		},
		replaced: map[string]listing.Entry{
			"data/a/": {Key: []byte("data/a/"), Kind: listing.KindDir, Device: &device, Inode: &inode, AllocatedBytes: &allocated},
		},
	}

	results := observeFakeWithin(t, lister, []string{"data", "data/a"}, fileMetadata{Device: 1}, 1)

	if result := results[1]; !result.Meaningful || result.Result.Coverage != observation.CoverageTruncated || result.Result.Exclusions.Budget != 1 {
		t.Fatalf("data/a = %#v, want truncated with over_budget 1", result)
	}
}

// TestObserveManyEntryLimitDoesNotCountAnEmptyFolderOnDisk stops a real
// walk of a folder holding an empty folder and two files at its second
// entry. Whichever the walk met first, the empty folder is no folder over
// budget.
func TestObserveManyEntryLimitDoesNotCountAnEmptyFolderOnDisk(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "data"))
	mustMkdir(t, filepath.Join(root, "data", "empty"))
	writeFile(t, filepath.Join(root, "data", "1"), []byte("1"))
	writeFile(t, filepath.Join(root, "data", "2"), []byte("2"))

	results := observeMany(t, root, "data", []string{"data", "data/empty"}, observation.Limits{MaxEntries: 2})

	if result := results[0].Result; result.Coverage != observation.CoverageTruncated || result.Exclusions != (observation.Exclusions{}) {
		t.Fatalf("data = %#v, want truncated with over_budget 0", result)
	}
	if result := results[1]; result.Meaningful && result.Result.Coverage != observation.CoverageFull {
		t.Fatalf("data/empty = %#v, want full or unanswered", result)
	}
}

func TestObserveManyRootThatCannotBeWalkedTruncatesEveryDirectory(t *testing.T) {
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{"a": presentDirectory("a", 1)},
		walk:    []listing.WalkBatch{{Unread: []listing.Unread{{Key: []byte(""), Reason: listing.ErrAuth}}}},
	}

	for _, result := range observeFake(t, lister, []string{"", "a"}, fileMetadata{Device: 1}) {
		if result.Result.Coverage != observation.CoverageTruncated || result.Result.Exclusions.PermissionDenied != 1 {
			t.Fatalf("%q = %#v", result.Path, result.Result)
		}
	}
}

func TestObserveManyUnreachedTargetTruncatesTheDirectoriesBelowIt(t *testing.T) {
	lister := &fakeLister{lookups: map[string]listing.LookupResult{
		"a":   {State: listing.LookupUnknown, Reason: listing.ErrUnavailable},
		"a/b": presentDirectory("a/b", 1),
	}}
	refresh := mustRefreshPlans(t, "a", []string{"a", "a/b"})
	if err := refresh.lookUp(context.Background(), lister, listedRoot{device: new(uint64(1))}); err != nil {
		t.Fatal(err)
	}
	if refresh.walkable() {
		t.Fatal("an unreached target is walkable")
	}

	below := refresh.results(time.Now(), time.Now(), "test")[1]
	if !below.Meaningful || below.Result.Coverage != observation.CoverageTruncated || below.Result.Exclusions.IOError != 1 {
		t.Fatalf("directory below an unreached target = %#v", below)
	}
}

// TestObserveManyKeepsADirectoryOnAnotherDeviceWithoutCountingIt registers
// a directory on another device: an ancestor's walk lists it without
// entering it, and a refresh of it alone does not walk it. Either way it
// keeps the boundary with full coverage and zero blocks.
func TestObserveManyKeepsADirectoryOnAnotherDeviceWithoutCountingIt(t *testing.T) {
	blocks, other := int64(4096), uint64(2)
	mount := listing.Entry{Key: []byte("mnt/"), Kind: listing.KindDir, AllocatedBytes: &blocks, Device: &other}
	lookup := mount
	lookup.Key = []byte("mnt")
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{"mnt": {State: listing.LookupPresent, Entry: &lookup}},
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{mount}},
			{Unread: []listing.Unread{{Key: []byte("mnt/"), Reason: listing.ErrOtherDevice}}},
		},
	}

	ancestor := observeFake(t, lister, []string{"", "mnt"}, fileMetadata{Device: 1, Allocated: 512})
	direct := observeFake(t, lister, []string{"mnt"}, fileMetadata{Device: 1, Allocated: 512})

	for _, result := range []observation.TargetResult{ancestor[0], ancestor[1], direct[0]} {
		if !result.Meaningful || result.Result.Kind != observation.KindDirectory || result.Result.Coverage != observation.CoverageFull || result.Result.Exclusions != (observation.Exclusions{NestedMount: 1}) {
			t.Fatalf("%q = %#v", result.Path, result.Result)
		}
	}
	if ancestor[0].Result.Stats.Bytes != 512 || ancestor[1].Result.Stats.Bytes != 0 || direct[0].Result.Stats.Bytes != 0 {
		t.Fatalf("bytes = %d, %d, %d", ancestor[0].Result.Stats.Bytes, ancestor[1].Result.Stats.Bytes, direct[0].Result.Stats.Bytes)
	}

	lister.walked = false
	lister.walk = append(lister.walk, listing.WalkBatch{Unread: []listing.Unread{{Key: []byte("unread"), Reason: listing.ErrAuth}}})
	mixed := observeFake(t, lister, []string{"", "mnt"}, fileMetadata{Device: 1})[0].Result
	if mixed.Coverage != observation.CoverageTruncated || mixed.UnreadEntriesOnly == nil || *mixed.UnreadEntriesOnly != 1 ||
		mixed.Exclusions != (observation.Exclusions{PermissionDenied: 1, NestedMount: 1}) {
		t.Fatalf("mount with unread entry = %+v, want one mount and one unread as the only shortfall", mixed)
	}

	lister.walked = false
	lister.walk = []listing.WalkBatch{{Entries: []listing.Entry{mount, {Key: []byte("z"), Kind: listing.KindFile, AllocatedBytes: &blocks}}}}
	limited := observeFakeWithin(t, lister, []string{"", "mnt"}, fileMetadata{Device: 1}, 1)
	if limited[0].Result.Coverage != observation.CoverageTruncated || limited[0].Result.Exclusions != (observation.Exclusions{NestedMount: 1}) ||
		limited[0].Result.Stats.Count != 0 || limited[1].Result.Coverage != observation.CoverageFull {
		t.Fatalf("boundary must charge the entry budget without truncating itself: root %+v, mount %+v", limited[0].Result, limited[1].Result)
	}

	// A live walk hands the place it did not enter on before the entry.
	lister.walked = false
	lister.walk = []listing.WalkBatch{
		{Unread: []listing.Unread{{Key: []byte("mnt/"), Reason: listing.ErrOtherDevice}}},
		{Entries: []listing.Entry{mount}},
		{Unread: []listing.Unread{{Key: []byte("unread/"), Reason: listing.ErrAuth}}},
	}
	first := observeFake(t, lister, []string{"", "mnt"}, fileMetadata{Device: 1})
	if root := first[0].Result; root.Coverage != observation.CoverageTruncated || root.UnreadEntriesOnly == nil || *root.UnreadEntriesOnly != 1 ||
		root.Exclusions != (observation.Exclusions{PermissionDenied: 1, NestedMount: 1}) {
		t.Fatalf("mount handed on before its entry, beside an unread entry = %+v, want one mount and one unread as the only shortfall", root)
	}
	if mnt := first[1].Result; mnt.Coverage != observation.CoverageFull || mnt.Exclusions != (observation.Exclusions{NestedMount: 1}) {
		t.Fatalf("mount handed on before its entry = %+v, want full", mnt)
	}
}

// TestObserveManyCountsAnAddressedDirectoryOnceWhenItsWalkFails hands on
// the addressed directory's own entry and then fails the walk: its blocks
// are not added again from its lookup.
func TestObserveManyCountsAnAddressedDirectoryOnceWhenItsWalkFails(t *testing.T) {
	blocks, device := int64(4096), uint64(1)
	own := listing.Entry{Key: []byte("a/"), Kind: listing.KindDir, AllocatedBytes: &blocks, Device: &device}
	lookup := own
	lookup.Key = []byte("a")
	lister := &fakeLister{
		lookups: map[string]listing.LookupResult{"a": {State: listing.LookupPresent, Entry: &lookup}},
		walk:    []listing.WalkBatch{{Entries: []listing.Entry{own}}},
		walkErr: listing.ErrUnavailable,
	}

	result := observeFake(t, lister, []string{"a"}, fileMetadata{Device: device})[0].Result

	if result.Stats.Bytes != blocks || result.Coverage != observation.CoverageTruncated || result.Exclusions != (observation.Exclusions{IOError: 1}) {
		t.Fatalf("a = %#v, stats %#v", result, result.Stats)
	}
}

// TestObserveManyTallyFailureOutlivesTheDeadline takes one batch, then
// overflows a sum on the next while the time limit passes before the walk
// returns: the refresh fails rather than publish a budget stop.
func TestObserveManyTallyFailureOutlivesTheDeadline(t *testing.T) {
	huge, small, one := int64(math.MaxInt64), int64(1), uint32(1)
	lister := &fakeLister{
		walk: []listing.WalkBatch{
			{Entries: []listing.Entry{{Key: []byte("a"), Kind: listing.KindFile, AllocatedBytes: &small, Links: &one}}},
			{Entries: []listing.Entry{{Key: []byte("b"), Kind: listing.KindFile, AllocatedBytes: &huge, Links: &one}}},
		},
		wait: true,
	}
	budgetCtx, cancel := context.WithDeadlineCause(context.Background(), time.Now().Add(20*time.Millisecond), errBudgetReached)
	defer cancel()
	refresh := mustRefreshPlans(t, "", []string{""})
	if err := refresh.lookUp(budgetCtx, lister, listedRoot{device: new(uint64(1))}); err != nil {
		t.Fatal(err)
	}

	err := refresh.stop(context.Background(), budgetCtx, refresh.sum(budgetCtx, lister, 0))

	if budgetCtx.Err() == nil || !errors.Is(err, du.ErrOverflow) {
		t.Fatalf("deadline %v, error = %v", budgetCtx.Err(), err)
	}
}

// fakeLister answers lookups from a map and hands its first walk its
// batches, then returns walkErr. With wait set, a walk whose emit fails
// waits for its context to end before returning that failure. A later walk
// is of one folder: it hands on the folder's own entry, the one replaced
// has under its key when it has one, and what held has under its key,
// nothing when held has none.
type fakeLister struct {
	swathsource.Lister
	lookups  map[string]listing.LookupResult
	walk     []listing.WalkBatch
	walkErr  error
	wait     bool
	held     map[string][]listing.Entry
	replaced map[string]listing.Entry
	walked   bool
}

func (lister *fakeLister) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	return lister.lookups[string(key)], nil
}

func (lister *fakeLister) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if lister.walked {
		key := string(request.Prefix)
		own, ok := lister.replaced[key]
		if !ok {
			own = walkedDirectory(key)
		}
		entries := append([]listing.Entry{own}, lister.held[key]...)
		return listing.WalkSummary{}, emit(listing.WalkBatch{Entries: entries})
	}
	lister.walked = true

	for _, batch := range lister.walk {
		if err := emit(batch); err != nil {
			if lister.wait {
				<-ctx.Done()
			}
			return listing.WalkSummary{}, err
		}
	}

	return listing.WalkSummary{}, lister.walkErr
}

// observeFake refreshes paths, the addressed one first, from lister over
// a root of the given stat, with no limits.
func observeFake(t *testing.T, lister *fakeLister, paths []string, root fileMetadata) []observation.TargetResult {
	t.Helper()

	return observeFakeWithin(t, lister, paths, root, 0)
}

// observeFakeWithin refreshes as observeFake does, stopping the walk past
// maxEntries entries when it is above zero.
func observeFakeWithin(t *testing.T, lister *fakeLister, paths []string, root fileMetadata, maxEntries int64) []observation.TargetResult {
	t.Helper()

	refresh := mustRefreshPlans(t, paths[0], paths)
	if maxEntries > 0 {
		refresh.folders = make(map[string]folderState)
	}
	err := refresh.lookUp(context.Background(), lister, listedRoot{device: &root.Device, allocated: &root.Allocated})
	if err == nil {
		refresh.cascadeAbsence()
		err = refresh.sum(context.Background(), lister, maxEntries)
	}
	if err := refresh.stop(context.Background(), context.Background(), err); err != nil {
		t.Fatal(err)
	}

	return refresh.results(time.Now(), time.Now(), "test")
}

func presentDirectory(key string, device uint64) listing.LookupResult {
	return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: []byte(key), Kind: listing.KindDir, Device: &device}}
}

func presentFile(key string) listing.LookupResult {
	entry := walkedFile(key)
	return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}
}

// walkedDirectory is a directory's entry as a walk hands it on, on the
// root's device of the fake refreshes, its inode one per key length.
func walkedDirectory(key string) listing.Entry {
	device, inode, allocated := uint64(1), uint64(1000+len(key)), int64(4096)
	return listing.Entry{Key: []byte(key), Kind: listing.KindDir, Device: &device, Inode: &inode, AllocatedBytes: &allocated}
}

// walkedFile is a file's entry with a length, its space on disk and one
// link, which no tally takes for another name of the same file.
func walkedFile(key string) listing.Entry {
	device, inode, links := uint64(1), uint64(len(key)), uint32(1)
	size, allocated := int64(1), int64(4096)
	return listing.Entry{Key: []byte(key), Kind: listing.KindFile, Size: &size, AllocatedBytes: &allocated, Device: &device, Inode: &inode, Links: &links}
}

func mustRefreshPlans(t *testing.T, target string, paths []string) *refreshPlans {
	t.Helper()

	refresh, err := newRefreshPlans(observation.Target{Path: target}, paths)
	if err != nil {
		t.Fatal(err)
	}

	return refresh
}

// TestObserveManyTimeLimitBeforeTheRootAnswersNothing stops a read whose
// time limit ends before the root opens: it found nothing, and the path
// named gets no answer.
func TestObserveManyTimeLimitBeforeTheRootAnswersNothing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "1"), []byte("one"))

	results := observeMany(t, root, "", []string{""}, observation.Limits{MaxDuration: time.Nanosecond})

	if results[0].Meaningful {
		t.Fatalf("result = %#v, want no answer", results[0])
	}
}

func TestObserveManyCountsADirectoryDeeperThan128Levels(t *testing.T) {
	root := t.TempDir()
	deep := root
	counted := []string{root}
	for range 140 {
		deep = filepath.Join(deep, "d")
		mustMkdir(t, deep)
		counted = append(counted, deep)
	}
	writeFile(t, filepath.Join(deep, "leaf"), []byte("leaf"))
	counted = append(counted, filepath.Join(deep, "leaf"))

	results := observeMany(t, root, "", []string{""}, observation.Limits{})

	assertStats(t, results[0], 1, onDisk(t, counted...), observation.CoverageFull)
}

func TestObserveManyRefusesAReplacedFilesystemRoot(t *testing.T) {
	container := t.TempDir()
	root := filepath.Join(container, "1")
	mustMkdir(t, root)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "1"), []byte("outside"))
	if err := os.Rename(root, filepath.Join(container, "2")); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, outside, root)

	_, err := observation.ObserveMany(context.Background(), mustBindSource(t, root), observation.Target{}, []string{""}, observation.Limits{})
	assertAPIErrorCode(t, err, apierr.CodeInvalidPath)
}

func TestObserveManyReturnsTheCallersCancellation(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := mustBindSource(t, root).ObserveMany(ctx, observation.Target{}, []string{""}, observation.Limits{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func TestObserveManyRejectsTargetsOutsideTheAddressedPrefix(t *testing.T) {
	root := t.TempDir()
	for _, paths := range [][]string{{"a", "ab"}, {"b", "a"}, {"a", "a/../b"}} {
		_, err := mustBindSource(t, root).ObserveMany(context.Background(), observation.Target{Path: paths[0]}, paths, observation.Limits{})
		if err == nil || (!strings.Contains(err.Error(), "prefix") && !strings.Contains(err.Error(), "canonical")) {
			t.Fatalf("paths %q: error = %v", paths, err)
		}
	}
}

func observeMany(t *testing.T, root, target string, paths []string, limits observation.Limits) []observation.TargetResult {
	t.Helper()

	results, err := observation.ObserveMany(context.Background(), mustBindSource(t, root), observation.Target{Path: target}, paths, limits)
	if err != nil {
		t.Fatalf("observe many: %v", err)
	}

	return results
}

func mustBindSource(t *testing.T, root string) *BoundSource {
	t.Helper()

	bound, err := NewSource("test").Bind((&url.URL{Scheme: "file", Path: root}).String())
	if err != nil {
		t.Fatal(err)
	}

	return bound
}

func TestFilesystemRootRefusesNonFolder(t *testing.T) {
	parent := t.TempDir()
	file := filepath.Join(parent, "file")
	writeFile(t, file, nil)
	link := filepath.Join(parent, "link")
	testtemp.Symlink(t, parent, link)

	source := NewSource("test")
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"root file", file, "registered filesystem root or a folder above it is not a folder"},
		{"ancestor file", filepath.Join(file, "root"), "registered filesystem root or a folder above it is not a folder"},
		{"root symlink", link, "registered filesystem is a symlink"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := source.openFilesystemRoot(context.Background(), fileLocator(tc.path))
			if root != nil {
				root.Close()
			}
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath || failure.Message() != tc.want {
				t.Fatalf("root refusal = %v, want INVALID_PATH with %q", err, tc.want)
			}
		})
	}
}

func TestObservePlanHandlesKindHardlink(t *testing.T) {
	zero := int64(0)
	var plan refreshPlan
	plan.observe(listing.LookupResult{
		State: listing.LookupPresent,
		Entry: &listing.Entry{Key: []byte("a/alias"), Kind: listing.KindHardlink, Size: &zero, LinkTarget: []byte("a/file")},
	}, nil)
	if !plan.meaningful || plan.unresolved || plan.kind != observation.KindOther || plan.exact != nil {
		t.Errorf("plan = %+v, want meaningful KindOther with no exact bytes and not unresolved", plan)
	}
}
