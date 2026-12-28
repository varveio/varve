// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/testwalk"
)

// entryRow is a Filesystem entry of a run: a directory when kind is "dir",
// else a file, one of a hard-linked file's names when inode is not 0.
func entryRow(key, kind string, size int64, inode uint64) testRow {
	item := row(key, size, 24*time.Hour, "")
	item.StorageClass = nil
	item.Kind = kind
	item.Inode = inode
	return item
}

// TestComputeCountsAFilesystemByARefreshsRules counts a tree as a refresh's
// tally does: a hard-linked file once in each figure, so once in the scope
// and in each folder, registered path and tag value that holds a name of
// it, and the directories' own blocks in every place-based figure. Inode 7
// has two names in a and one in b, which share a tag value.
func TestComputeCountsAFilesystemByARefreshsRules(t *testing.T) {
	run := writeRun(t, []testRow{
		entryRow("a/", "dir", 10, 0),
		entryRow("a/x", "file", 100, 7),
		entryRow("a/y", "file", 100, 7),
		entryRow("b/", "dir", 10, 0),
		entryRow("b/z", "file", 100, 7),
		entryRow("c", "file", 5, 0),
	})
	request := Request{Parts: AllParts, Components: true, Registrations: []Registration{
		{Path: "a", Description: "A", Tags: map[string]string{"team": "one"}},
		{Path: "b", Description: "B", Tags: map[string]string{"team": "one"}},
	}}

	result, err := Compute(context.Background(), run, request)
	if err != nil {
		t.Fatal(err)
	}

	whole := Measure{Objects: 2, Bytes: 10 + 10 + 100 + 5}
	folder := Measure{Objects: 1, Bytes: 110}
	if result.Scoped != whole || result.Total != whole || result.Direct != (Measure{Objects: 1, Bytes: 5}) {
		t.Fatalf("scoped %+v, total %+v, direct %+v", result.Scoped, result.Total, result.Direct)
	}
	if a, b := group(t, folderGroups(result.Children), "a/"), group(t, folderGroups(result.Children), "b/"); a != folder || b != folder {
		t.Fatalf("children a %+v, b %+v, want each %+v", a, b, folder)
	}
	if sizes := sumGroups(result.Sizes); sizes != (Measure{Objects: 2, Bytes: 105}) {
		t.Fatalf("sizes sum to %+v, want the two files' bytes alone", sizes)
	}
	if len(result.Registered) != 2 {
		t.Fatalf("registered = %+v, want a and b", result.Registered)
	}
	for _, path := range result.Registered {
		if path.Own != folder || path.Inclusive != folder {
			t.Fatalf("registered %q = %+v", path.Path, path)
		}
	}
	tags := result.Tags[0]
	if len(tags.Values) != 1 || tags.Values[0].Measure != (Measure{Objects: 1, Bytes: 120}) || tags.None != (Measure{Objects: 1, Bytes: 5}) {
		t.Fatalf("tag team = %+v, want one: the file once with both directories", tags)
	}
	if result.Described != (Measure{Objects: 1, Bytes: 120}) || result.Unregistered != (Measure{Objects: 1, Bytes: 5}) {
		t.Fatalf("described %+v, unregistered %+v", result.Described, result.Unregistered)
	}
	if types := result.Types.Other.Objects + sumGroups(result.Types.Top).Objects; types != 2 {
		t.Fatalf("types count %d files, want the file once under no extension, and c", types)
	}
}

// TestComputeHandlesKindHardlink ensures that an entry of kind
// listing.KindHardlink is accepted as a visible non-file entry with zero
// logical bytes and never causes ErrInvalidObject or ErrIdentityUnknown.
func TestComputeHandlesKindHardlink(t *testing.T) {
	fileSize := int64(256)
	zero := int64(0)
	one := uint32(1)
	walk := entryWalker{
		{Key: []byte("a/"), Kind: listing.KindDir},
		{Key: []byte("a/file.txt"), Kind: listing.KindFile, Size: &fileSize, Links: &one},
		{Key: []byte("a/alias.txt"), Kind: listing.KindHardlink, Size: &zero, LinkTarget: []byte("a/file.txt")},
	}

	run := Run{
		Objects:     WalkedLinksLengths(walk, nil),
		ID:          "inv_hardlink",
		PublishedAt: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
	}
	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Components: true})
	if err != nil {
		t.Fatalf("Compute() = %v", err)
	}
	if result.Total.Objects != 1 || result.Total.Bytes != 256 {
		t.Errorf("Total = %+v, want 1 file and 256 bytes", result.Total)
	}
	if hardlinks := group(t, result.Kinds, "hardlink"); hardlinks.Objects != 1 || hardlinks.Bytes != 0 {
		t.Errorf("Kinds[hardlink] = %+v, want 1 entry and 0 bytes", hardlinks)
	}
}

// TestComputeFilterKeepsFiles counts no directory's blocks once a filter
// is set: the filter keeps files, and the file linked twice is one.
func TestComputeFilterKeepsFiles(t *testing.T) {
	run := writeRun(t, []testRow{
		entryRow("a/", "dir", 10, 0),
		entryRow("a/x", "file", 100, 7),
		entryRow("a/y", "file", 100, 7),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Components: true, Filter: Filter{Types: []string{""}}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scoped != (Measure{Objects: 1, Bytes: 110}) || result.Total != (Measure{Objects: 1, Bytes: 100}) {
		t.Fatalf("scoped %+v, total %+v", result.Scoped, result.Total)
	}
}

// TestComputeFolderWithAnUndatedFileHasNoNewestTime follows a refresh's
// aggregate time: a folder whose counted file has no time has none.
func TestComputeFolderWithAnUndatedFileHasNoNewestTime(t *testing.T) {
	undated := entryRow("mixed/undated", "file", 3, 0)
	undated.LastModified = nil
	run := writeRun(t, []testRow{
		entryRow("dated/", "dir", 0, 0),
		entryRow("dated/a", "file", 1, 0),
		entryRow("mixed/", "dir", 0, 0),
		entryRow("mixed/a", "file", 1, 0),
		undated,
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Components: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, child := range result.Children {
		if known := child.Newest != nil; known != (child.Label == "dated/") {
			t.Fatalf("child %q newest = %v", child.Label, child.Newest)
		}
	}
}

func sumGroups(groups []Group) Measure {
	var sum Measure
	for _, group := range groups {
		sum.merge(group.Measure)
	}
	return sum
}

// reversedRun hands its rows over one at a time from the largest key, the
// order no scan promises against, so a count that depends on order shows.
type reversedRun []testRow

func (rows reversedRun) ScanBatches(_ context.Context, prefix []byte, _ int, fn func(Batch) error) error {
	for index := len(rows) - 1; index >= 0; index-- {
		if !bytes.HasPrefix([]byte(rows[index].Key), prefix) {
			continue
		}
		if err := fn(lendBatch(rows[index:index+1], nil)); err != nil {
			return err
		}
	}
	return nil
}

// TestComputeCountsAHardLinkedFileUnderItsSmallestName counts a file whose
// two names were listed with different space on disk under the smaller
// name, as a refresh reading the listing in key order does, in whichever
// order the names arrive, and leaves the folder's newest time unknown for
// the other name's missing time.
func TestComputeCountsAHardLinkedFileUnderItsSmallestName(t *testing.T) {
	undated := entryRow("a/z", "file", 8192, 9)
	undated.LastModified = nil
	rows := []testRow{entryRow("a/", "dir", 0, 0), entryRow("a/b", "file", 4096, 9), undated}

	for name, objects := range map[string]Scanner{"in key order": memoryRun(rows), "reversed": reversedRun(rows)} {
		run := Run{Objects: objects, ID: "run", PublishedAt: published}
		result, err := Compute(context.Background(), run, Request{Parts: AllParts, Components: true})
		if err != nil {
			t.Fatal(err)
		}
		child := result.Children[0]
		if child.Measure != (Measure{Objects: 1, Bytes: 4096}) || child.Newest != nil || result.Total.Bytes != 4096 {
			t.Errorf("%s: child %+v newest %v, total %+v, want the file once at 4096 bytes with no newest time", name, child.Measure, child.Newest, result.Total)
		}
	}
}

// TestComputeKeepsTheRequestedPathsFiguresWhenItCollapses reports scoped for
// the requested folder, its own blocks included, after the summary
// collapses into its one child.
func TestComputeKeepsTheRequestedPathsFiguresWhenItCollapses(t *testing.T) {
	run := writeRun(t, []testRow{
		entryRow("p/", "dir", 512, 0),
		entryRow("p/c/", "dir", 512, 0),
		entryRow("p/c/f", "file", 4096, 0),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: "p/", Components: true, CollapseSingleChild: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope != "p/c/" || result.Scoped != (Measure{Objects: 1, Bytes: 5120}) || result.Total != (Measure{Objects: 1, Bytes: 4608}) {
		t.Fatalf("scope %q, scoped %+v, total %+v, want p's 5120 bytes and its child's 4608", result.Scope, result.Scoped, result.Total)
	}
}

// TestComputeCountsAPathWithSpaceAndNoFiles keeps a registered, tagged
// directory that holds no file in the tags and registered paths, with its
// blocks, so they still add up to the total.
func TestComputeCountsAPathWithSpaceAndNoFiles(t *testing.T) {
	run := writeRun(t, []testRow{entryRow("f", "file", 4096, 0), entryRow("t/", "dir", 4096, 0)})
	request := Request{Parts: AllParts, Components: true, Registrations: []Registration{{Path: "t", Tags: map[string]string{"kind": "empty"}}}}

	result, err := Compute(context.Background(), run, request)
	if err != nil {
		t.Fatal(err)
	}
	space := Measure{Bytes: 4096}
	if len(result.Tags) != 1 || len(result.Tags[0].Values) != 1 || result.Tags[0].Values[0].Measure != space {
		t.Fatalf("tags = %+v, want kind=empty with t's blocks", result.Tags)
	}
	if len(result.Registered) != 1 || result.Registered[0].Own != space || result.Total != (Measure{Objects: 1, Bytes: 8192}) {
		t.Fatalf("registered %+v, total %+v", result.Registered, result.Total)
	}
}

// entryWalker is a Filesystem listing in memory, entries in key order: a
// Walk hands them over as testwalk.Listing does, and a Page lists what is
// below a key.
type entryWalker []listing.Entry

func (entries entryWalker) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return testwalk.Listing{Entries: entries}.Walk(ctx, request, emit)
}

func (entries entryWalker) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	for _, entry := range entries {
		if bytes.Equal(entry.Key, key) {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	return listing.LookupResult{}, nil
}

func (entries entryWalker) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, entry := range entries {
		if bytes.HasPrefix(entry.Key, request.Prefix) && !bytes.Equal(entry.Key, request.Prefix) && len(page.Entries) < request.Limit {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, nil
}

func localEntry(key string, allocated int64, device *uint64) listing.Entry {
	links := uint32(1)
	entry := listing.Entry{Key: []byte(key), Kind: listing.KindFile, AllocatedBytes: &allocated, Device: device, Links: &links}
	if strings.HasSuffix(key, "/") {
		entry.Kind = listing.KindDir
	}
	return entry
}

// TestWalkedFilesystemStopsWhereARefreshStops counts a directory without a
// device, whose rows below it a damaged listing still holds, as a refresh
// from it does below that directory. The directory’s own blocks are uncertain. A file without its
// space on disk counts nowhere, and the rest of the listing still counts.
func TestWalkedFilesystemStopsWhereARefreshStops(t *testing.T) {
	device := uint64(1)
	unsized := localEntry("a/unsized", 0, &device)
	unsized.AllocatedBytes = nil
	entries := entryWalker{
		localEntry("a/", 512, &device),
		unsized,
		localEntry("a/x", 4096, &device),
		localEntry("m/", 512, nil),
		localEntry("m/y", 4096, &device),
	}
	slices.SortFunc(entries, func(left, right listing.Entry) int { return bytes.Compare(left.Key, right.Key) })

	run := Run{Objects: WalkedFilesystem(entries, NewBounds(entries, &device)), ID: "run", PublishedAt: published}
	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Components: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scoped != (Measure{Objects: 1, Bytes: 512 + 4096}) || !result.UncertainBoundary {
		t.Fatalf("scoped = %+v, want a's file and directory blocks, with uncertain coverage for m", result.Scoped)
	}
}

// TestWalkedFilesystemCountsNothingBelowAStoppingDirectory summarizes a
// scope inside a directory without a device: a refresh does not reach it,
// so neither scope contributes known blocks.
func TestWalkedFilesystemCountsNothingBelowAStoppingDirectory(t *testing.T) {
	device := uint64(1)
	entries := entryWalker{
		localEntry("a/", 512, &device),
		localEntry("a/x", 4096, &device),
		localEntry("m/", 512, nil),
		localEntry("m/d/", 512, &device),
		localEntry("m/d/y", 4096, &device),
	}

	for scope, want := range map[string]Measure{"m/d/": {}, "m/": {}} {
		run := Run{Objects: WalkedFilesystem(entries, NewBounds(entries, &device)), ID: "run", PublishedAt: published}
		result, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: scope, Components: true})
		if err != nil {
			t.Fatal(err)
		}
		if result.Scoped != want {
			t.Errorf("%q scoped = %+v, want %+v", scope, result.Scoped, want)
		}
	}
}

// A hard-linked file is inclusive in each subtree that contains it, but
// only the nearest registration owns it. Its length survives absent blocks.
func TestFilesystemMeasurePartitionsHardLinks(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allocation *int64
		want       Allocation
	}{
		{"known", pointer(int64(4096)), Allocation{Bytes: 4096, Known: 1}},
		{"unknown", nil, Allocation{Missing: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := listing.Entry{Kind: listing.KindFile, Size: pointer(int64(7)), AllocatedBytes: tc.allocation,
				Links: pointer(uint32(4)), Device: pointer(uint64(1)), Inode: pointer(uint64(2))}
			var entries entryWalker
			for _, name := range []string{"a", "dir/a", "dir/deep/a", "dir/deep/leaf/a"} {
				entry.Key = []byte(name)
				entries = append(entries, entry)
			}
			request := Request{Parts: AllParts, FilesystemMeasures: true, Components: true, ChildDepth: 3, Registrations: []Registration{{Path: "dir"}, {Path: "dir/deep"}}}
			result, err := Compute(t.Context(), Run{Objects: WalkedLengths(entries, nil)}, request)
			if err != nil {
				t.Fatal(err)
			}
			want := Measure{Objects: 1, Bytes: 7, Allocation: tc.want}
			// The root's own entry, which has no row, is in the subtree
			// and, unregistered, in unregistered, with unknown blocks.
			root := Measure{Allocation: Allocation{Missing: 1}}
			subtree := want
			subtree.merge(root)
			if result.Scoped != subtree || result.Direct != want || result.Unregistered != root || len(result.Registered) != 2 ||
				result.Registered[0].Path != "dir/deep" || result.Registered[0].Own != want || result.Registered[0].Inclusive != want ||
				result.Registered[1].Path != "dir" || result.Registered[1].Own != (Measure{}) || result.Registered[1].Inclusive != want {
				t.Fatalf("subtree %+v, direct %+v, unregistered %+v, registered %+v", result.Scoped, result.Direct, result.Unregistered, result.Registered)
			}

			children := result.Children
			for _, label := range []string{"dir/", "dir/deep/", "dir/deep/leaf/"} {
				if len(children) != 1 || children[0].Label != label || children[0].Measure != want {
					t.Fatalf("children at %q = %+v, want one folder with %+v", label, children, want)
				}
				children = children[0].Children
			}
			if len(children) != 0 {
				t.Fatalf("leaf children = %+v, want none", children)
			}
		})
	}
}

// TestWalkedLinksLengthsLeavesOutWhatTheListingCannotIdentify reads a
// links-tier listing of a Windows system drive: a locked file whose own
// handle swath could not open, with no link count and no device, and an
// entry of kind unknown. The report is not refused: both are left out of
// every figure but Kinds, as a refresh leaves them out, and counted in
// UncountedEntries whatever the filter keeps, so a caller can mark the
// figures a lower bound. A listing of another tier, whose files have no
// link count because the tier reads none, is refused.
func TestWalkedLinksLengthsLeavesOutWhatTheListingCannotIdentify(t *testing.T) {
	device := uint64(1)
	sized := func(entry listing.Entry, length int64) listing.Entry {
		entry.Size = &length
		return entry
	}
	locked := sized(localEntry("Windows/DumpStack.log.tmp", 4096, nil), 5)
	locked.Links = nil
	entries := entryWalker{
		localEntry("Windows/", 0, &device),
		locked,
		sized(localEntry("Windows/ok.dll", 4096, &device), 10),
		{Key: []byte("Windows/unknown"), Kind: listing.KindUnknown},
	}
	slices.SortFunc(entries, func(left, right listing.Entry) int { return bytes.Compare(left.Key, right.Key) })

	for _, filter := range []Filter{{}, {Types: []string{"tmp"}}} {
		run := Run{Objects: WalkedLinksLengths(entries, NewBounds(entries, &device)), ID: "run", PublishedAt: published, RootAllocatedBytes: pointer(int64(0))}
		request := Request{Parts: AllParts, FilesystemMeasures: true, Components: true, Ranking: RankByAllocation, Filter: filter}
		result, err := Compute(t.Context(), run, request)
		if err != nil {
			t.Fatalf("filter %+v: %v, want figures without the entries the listing cannot identify", filter, err)
		}
		if result.UncountedEntries != 2 {
			t.Errorf("filter %+v: uncounted entries = %d, want the locked file and the unknown entry", filter, result.UncountedEntries)
		}
		if filter.Types != nil {
			if result.Total != (Measure{}) {
				t.Errorf("total of the .tmp files = %+v, want none counted", result.Total)
			}
			continue
		}
		// ok.dll, with the root's and Windows/'s own blocks, both 0.
		want := Measure{Objects: 1, Bytes: 10, Allocation: Allocation{Bytes: 4096, Known: 3}}
		if result.Total != want || result.Scoped != want {
			t.Errorf("total = %+v, scoped = %+v, want %+v", result.Total, result.Scoped, want)
		}
	}

	stat := Run{Objects: WalkedLengths(entries, NewBounds(entries, &device)), ID: "run", PublishedAt: published}
	if _, err := Compute(t.Context(), stat, Request{FilesystemMeasures: true, Components: true}); !errors.Is(err, ErrIdentityUnknown) {
		t.Fatalf("stat-tier read = %v, want %v", err, ErrIdentityUnknown)
	}
	unknownOnly := entryWalker{entries[0], entries[2], entries[3]}
	if name := string(entries[2].Key); name != "Windows/ok.dll" {
		t.Fatalf("entries in order = %q, want ok.dll third", name)
	}
	result, err := Compute(t.Context(), Run{Objects: WalkedLengths(unknownOnly, nil), ID: "run", PublishedAt: published}, Request{FilesystemMeasures: true, Components: true})
	if err != nil || result.UncountedEntries != 1 {
		t.Fatalf("stat-tier read of an unknown entry = (%d uncounted, %v), want it left out", result.UncountedEntries, err)
	}
}
