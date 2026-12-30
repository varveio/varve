// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"golang.org/x/sys/unix"
)

// driveVersion is one refresh of path in the storage id taken apart, as
// the refresher runs it up to the publication: the capture is armed
// against the inventory in use, armed, when it is not nil, sees the
// observer so armed, the path is read, edit, when it is not nil, changes
// the read as it ended, and the version is prepared. It answers the
// version, nil when the read was written into none, and the observer,
// whose declined says why.
func driveVersion(t *testing.T, lister *listerRecord, id extid.StorageID, path string, armed func(*listingread.TestVersionObserver), edit func(*storage.PathRead)) (*storage.InventoryVersionUpdate, *listingread.TestVersionObserver) {
	t.Helper()
	ctx := t.Context()
	store := lister.Store

	binding, err := store.InventoryListingBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	resolver := listingread.NewTestRefreshResolver(t, store, lister.limits, nil, nil, nil)
	src, writer, observer, err := listingread.ResolveVersionObserverForTest(ctx, resolver, id, binding)
	if err != nil {
		t.Fatal(err)
	}
	if closer, ok := src.(interface{ Close() error }); ok {
		t.Cleanup(func() { _ = closer.Close() })
	}

	inUse, ok, err := store.InventoryInUse(ctx, id)
	if err != nil || !ok {
		t.Fatalf("inventory in use = %v, %v", ok, err)
	}
	if captured, err := writer.CaptureRange(ctx, id, path, inUse, storage.CaptureWhole); err != nil || !captured {
		t.Fatalf("CaptureRange = %v, %v (declined: %v)", captured, err, observer.Declined())
	}
	if armed != nil {
		armed(observer)
	}

	rows, err := store.RegisteredPathsUnder(ctx, id, path)
	if err != nil {
		t.Fatal(err)
	}
	read := storage.PathRead{StorageID: id, Path: path, Source: storage.ObservationSourceLive, Captured: map[string]bool{}, Found: map[string]storage.ObservationRecord{}}
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.Path)
		read.Captured[row.Path] = true
	}
	results, err := src.ObserveMany(ctx, reconcile.Target{Path: path}, paths, reconcile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.Meaningful && result.Result.Kind != reconcile.KindAbsent {
			read.Found[result.Path] = storage.ObservationOf(result.Result)
		}
	}
	read.BeganAt, read.EndedAt = results[0].Result.StartedAt, results[0].Result.ObservedAt
	read.LeftOut = !results[0].Meaningful || results[0].Result.Coverage != reconcile.CoverageFull
	if edit != nil {
		edit(&read)
	}

	var ancestors []storage.SavedAncestor
	for _, above := range storage.PathAndAbove(id, path)[1:] {
		row, err := store.GetRegisteredPath(ctx, id.Owner(), above)
		if errors.Is(err, storage.ErrPathRecordNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		ancestors = append(ancestors, storage.SavedAncestor{Path: above, Observation: row.Observation})
	}

	prepared, err := writer.PrepareVersion(ctx, read, ancestors)
	if err != nil {
		t.Fatal(err)
	}
	return prepared, observer
}

func (record versionedRecord) measuredFromInventory(t *testing.T, path string) storage.ObservationRecord {
	t.Helper()
	resolver := listingread.NewTestRefreshResolver(t, record.Lister.Store, listingread.TestLimits{}, nil, nil, nil).(storage.InventoryRefreshObserverResolver)
	return record.MeasuredFromInventory(t, resolver, path)
}

func (record versionedRecord) namingCurrentVersion(t *testing.T, paths ...string) map[string]bool {
	t.Helper()
	resolver := listingread.NewTestRefreshResolver(t, record.Lister.Store, listingread.TestLimits{}, nil, nil, nil).(storage.InventoryRefreshObserverResolver)
	return record.NamingCurrentVersion(t, resolver, paths...)
}

// TestReplacedInReadsSwathsRanges: the key ranges swath names for a
// version of data/sub/ are that folder's subtree and, alone, the keys of a
// file named data/sub and of data stated again above it, as a file's and
// as a directory's.
func TestReplacedInReadsSwathsRanges(t *testing.T) {
	record := newVersionedRecord(t)
	handle := record.Handle(t)
	version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.Work, "data/sub/")

	scope, exact, err := listingread.ReplacedInForTest(version.Replaced)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"data", "data/", "data/sub"}; scope != "data/sub/" || !slices.Equal(exact, want) {
		t.Fatalf("replacedIn = (%q, %q), want data/sub/ and %q alone", scope, exact, want)
	}
}

// A folder refresh settles the inventory totals and its ancestors when
// unread entries alone truncated their figures, even when the listing
// has more rows than the hard-link limit.
func TestFolderRefreshSettlesAFigureTruncatedByUnplacedEntriesPastTheRowCount(t *testing.T) {
	record := newVersionedRecord(t)
	record.limits.SetLinkedFiles(3)

	record.LockFolder(t, "data/locked")
	record.Current = record.List(t)
	record.Register(t, "data/sub", false)
	if figure := record.SavedFigure(t, "data"); !strings.HasPrefix(figure, "directory truncated ") || record.Unread(t, "data") != 1 {
		t.Fatalf("data read from the inventory = %s with %d unread, want a directory truncated by the one unread entry", figure, record.Unread(t, "data"))
	}

	record.Write(t, "data/sub/newest.txt", 4)
	refreshed := record.refreshInto(t, "data/sub", refreshOptions{})
	prepared := refreshed.Version
	if prepared == nil {
		t.Fatal("the read was written into no version")
	}
	if want := `parents_settled=2 parents_measured=0 totals=settled carries_others=true`; !strings.Contains(refreshed.Log, want) {
		t.Fatalf("the record of the version = %q, want %s", refreshed.Log, want)
	}
	if files := prepared.Totals.ObjectCount; prepared.Coverage != storage.InventoryCoverageTruncated || files == nil || *files != 5 {
		t.Fatalf("the inventory = %v files, %s; want its 5 files, truncated still", files, prepared.Coverage)
	}
	if files, coverage := swathtest.At(record.Lister.Inventory(t, record.Current), "result.file_count"), record.InventoryCoverage(t); files != 5.0 || coverage != "truncated" {
		t.Fatalf("the inventory after the refresh = %v files, %s; want 5, truncated", files, coverage)
	}

	if figure := record.SavedFigure(t, "data"); !strings.HasPrefix(figure, "directory truncated ") || record.Unread(t, "data") != 1 || record.Unread(t, "") != 1 {
		t.Fatalf("data settled = %s with %d unread and the root %d, want truncated by the one unread entry", figure, record.Unread(t, "data"), record.Unread(t, ""))
	}
	if naming := record.namingCurrentVersion(t, "data", ""); !naming["data"] || !naming[""] {
		t.Fatalf("figures that name the current version = %v, want data and the root", naming)
	}
	if unread := record.Unread(t, "data"); unread != 1 {
		t.Fatalf("data read from the new version counts %d unread, want 1", unread)
	}
	record.SameAsFreshListing(t, "data", "")
}

// TestFolderRefreshPastTheLimitOnLinkedFilesMeasuresAgain verifies fallback
// when the inventory tally stopped and did not save an unread-only count.
func TestFolderRefreshPastTheLimitOnLinkedFilesMeasuresAgain(t *testing.T) {
	record := newVersionedRecord(t)
	record.LockFolder(t, "data/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.Work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}

	record.limits.SetLinkedFiles(1)

	record.Current = record.List(t)
	// The tally stopped before it counted a file.
	record.Use(t, record.Current)
	record.Register(t, "data/sub", false)
	record.Register(t, "other", false)
	fromInventory := storage.EntrySourceInventory
	record.Refresh(t, "other", storage.PathRefreshRequest{Source: &fromInventory})
	handle := record.Handle(t)
	if handle.UnreadEntriesOnly != nil || record.Unread(t, "") != 1 {
		t.Fatalf("inventory unread-only count = %v and root unread count = %d, want no unread-only count and one unread entry", handle.UnreadEntriesOnly, record.Unread(t, ""))
	}
	files, ok := swathtest.At(record.Lister.Inventory(t, record.Current), "result.file_count").(float64)
	if !ok || files >= 4 {
		t.Fatalf("inventory tally counted %v files, want fewer than four after the hard-link limit", files)
	}
	before := handle.ManifestSHA256

	record.Write(t, "data/sub/newest.txt", 4)
	refreshed := record.refreshInto(t, "data/sub", refreshOptions{})
	prepared := refreshed.Version
	if prepared == nil {
		t.Fatal("the read was written into no version")
	}
	if want := `parents_settled=0 parents_measured=2 totals=summed carries_others=false`; !strings.Contains(refreshed.Log, want) {
		t.Fatalf("the record of the version = %q, want %s", refreshed.Log, want)
	}

	row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), "other")
	if err != nil || row.Observation == nil || row.Observation.Run != before {
		t.Fatalf("other = (%+v, %v), want its figure left at the version replaced", row.Observation, err)
	}
	record.SameAsFreshListing(t, "data")
	root, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), "")
	if err != nil || root.Observation == nil || root.Observation.Stats == nil {
		t.Fatalf("root = (%+v, %v), want its partial recount", root, err)
	}
	got, full := root.Observation, record.measuredFromInventory(t, "")
	if got.Coverage != reconcile.CoverageTruncated || got.UnreadEntriesOnly != nil || got.IOErrorCount != 1 || got.Stats.Count > full.Stats.Count {
		t.Fatalf("root after its bounded recount = %s (%s), want at most %d files, one I/O error and no unread-only qualifier", swathtest.FigureOf(got), swathtest.UnreadOf(got), full.Stats.Count)
	}
}

// TestFolderRefreshDeclinesAnEntryChangedBeforeTheWalk: a registered path
// that changes after the refresh looked it up and before its walk reached
// it would have one figure in the version and another in its row, so the
// read is written into no version, for that disagreement
// (errEntryChanged), and the inventory stays as it was. That
// holds for a file that grew, a folder that became a file, and each kind
// of entry created where the lookup found nothing, also under a folder
// that did not exist when it was looked up.
func TestFolderRefreshDeclinesAnEntryChangedBeforeTheWalk(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, record versionedRecord)
		path    string
		change  func(t *testing.T, record versionedRecord)
	}{
		{name: "a file that grew", path: "data/a.txt", change: func(t *testing.T, record versionedRecord) {
			swathtest.AppendByte(t, filepath.Join(record.Work, "data", "a.txt"))
		}},
		{
			name:    "a folder that became a file",
			prepare: func(t *testing.T, record versionedRecord) { record.Write(t, "data/sub/inner.txt", 4) },
			path:    "data/sub",
			change: func(t *testing.T, record versionedRecord) {
				folder := filepath.Join(record.Work, "data", "sub")
				if err := os.RemoveAll(folder); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(folder, []byte("now a file"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{name: "a file created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			record.Write(t, "data/new", 3)
		}},
		{name: "a folder created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := os.Mkdir(filepath.Join(record.Work, "data", "new"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a symbolic link created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := os.Symlink("a.txt", filepath.Join(record.Work, "data", "new")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "another entry created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := syscall.Mkfifo(filepath.Join(record.Work, "data", "new"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a file created in a new folder", path: "data/new/inner.txt", change: func(t *testing.T, record versionedRecord) {
			record.Write(t, "data/new/inner.txt", 3)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			if test.prepare != nil {
				test.prepare(t, record)
			}
			record.Register(t, test.path, false)
			before := record.Handle(t)

			changed := false
			var observer *listingread.TestVersionObserver
			refreshed := record.refreshInto(t, "data", refreshOptions{
				beforeWalk: func() { test.change(t, record); changed = true },
				observed:   func(bound *listingread.TestVersionObserver) { observer = bound },
			})
			if !changed {
				t.Fatal("the tree was not changed before the walk")
			}
			if refreshed.Version != nil {
				t.Fatalf("the read was written into a version, with %s as %s", test.path, swathtest.FigureOf(new(refreshed.Version.Read.Found[test.path])))
			}
			if observer == nil || !listingread.IsEntryChangedErr(observer.Declined()) {
				t.Fatalf("the version was declined for %v, want entry changed", declinedBy(observer))
			}
			if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
				t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
			}
		})
	}
}

// TestFolderRefreshDeclinesWhatSwathCannotPatch: a folder the walk cannot
// read whole is written into no version, by swath's own refusal
// (refresh.ErrIncompleteWalk), and leaves nothing in the inventory's
// folder.
func TestFolderRefreshDeclinesWhatSwathCannotPatch(t *testing.T) {
	record := newVersionedRecord(t)
	record.LockFolder(t, "data/sub")
	files := record.Files(t)

	var observer *listingread.TestVersionObserver
	refreshed := record.refreshInto(t, "data", refreshOptions{observed: func(bound *listingread.TestVersionObserver) { observer = bound }})
	if refreshed.Version != nil || observer == nil || !errors.Is(observer.Declined(), refresh.ErrIncompleteWalk) {
		t.Fatalf("the refresh offered %v, declined for %v; want it declined for %v", refreshed.Version, declinedBy(observer), refresh.ErrIncompleteWalk)
	}
	if written, _ := swathtest.Added(files, record.Files(t)); len(written) != 0 {
		t.Fatalf("written into the inventory's folder: %v", written)
	}
}

// declinedBy is why observer wrote its last read into no version, or nil
// for no observer.
func declinedBy(observer *listingread.TestVersionObserver) error {
	if observer == nil {
		return nil
	}
	return observer.Declined()
}

// TestFolderRefreshKeepsAPartialReadWithAnEntryCreatedBeforeTheWalk: a
// read of a folder that is not registered that left entries out, here
// those of a folder it could not list, settles no registered path absent,
// so an entry created at one after its lookup and before the walk reached
// it does not decline the version, which records what the read left out.
func TestFolderRefreshKeepsAPartialReadWithAnEntryCreatedBeforeTheWalk(t *testing.T) {
	record := newVersionedRecord(t)
	record.LockFolder(t, "other/locked")
	record.Register(t, "other/new", false)

	refreshed := record.refreshInto(t, "other", refreshOptions{beforeWalk: func() { record.Write(t, "other/new", 3) }})
	if refreshed.Version == nil {
		t.Fatal("the read was written into no version")
	}
	if !refreshed.Version.Read.LeftOut {
		t.Fatal("the read left nothing out, want a partial one")
	}
	if _, found := refreshed.Version.Read.Found["other/new"]; found {
		t.Fatal("the read found other/new, want it looked up before it was created")
	}
}

// TestFolderRefreshKeepsABlockedPathWithAnEntryCreatedBeforeTheWalk: a
// registered path the read says it did not reach is not settled absent,
// so an entry the walk lists there, created before the walk, does not
// decline the version.
func TestFolderRefreshKeepsABlockedPathWithAnEntryCreatedBeforeTheWalk(t *testing.T) {
	record := newVersionedRecord(t)
	record.Register(t, "data/new", false)

	createBeforeWalk := func(observer *listingread.TestVersionObserver) {
		observer.WrapFolderWalk(func(walk func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)) func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			return func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
				record.Write(t, "data/new", 3)
				return walk(ctx, live, request, emit)
			}
		})
	}
	notReached := func(read *storage.PathRead) {
		if _, found := read.Found["data/new"]; found {
			t.Fatal("the read found data/new, want it looked up before it was created")
		}
		read.Blocked = map[string]bool{"data/new": true}
	}
	prepared, observer := driveVersion(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, "data", createBeforeWalk, notReached)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.Declined())
	}
}

// TestFolderRefreshSetsTheInventoryCoverage: a refresh that measures the
// inventory's totals again judges its coverage again, as a fresh listing
// of the same rows is judged, and writes it with them: an inventory whose
// record is truncated while its new version leaves nothing out becomes
// full. One whose listing could not read an entry, which its versions
// keep, stays truncated.
func TestFolderRefreshSetsTheInventoryCoverage(t *testing.T) {
	t.Run("a gap no longer there", func(t *testing.T) {
		record := newVersionedRecord(t)
		handle := record.Handle(t)
		version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.Work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		swathtest.PublishInventoryVersion(t, record.Lister.Store, record.ID, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
		if coverage := record.InventoryCoverage(t); coverage != "truncated" {
			t.Fatalf("coverage before = %q, want truncated", coverage)
		}
		record.Register(t, "other", false)
		fromInventory := storage.EntrySourceInventory
		record.Refresh(t, "other", storage.PathRefreshRequest{Source: &fromInventory})

		record.Write(t, "data/more.txt", 3)
		record.Refresh(t, "data", storage.PathRefreshRequest{})
		if after := record.Handle(t); after.ManifestSHA256 == version.ManifestSHA256 {
			t.Fatal("the refresh wrote no version")
		}
		if coverage := record.InventoryCoverage(t); coverage != "full" {
			t.Fatalf("coverage after = %q, want full", coverage)
		}

		// other was read while the inventory was judged truncated. The
		// version judges it otherwise, so other's figure is not carried
		// to it and still names the version it was read from.
		row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), "other")
		if err != nil || row.Observation == nil || row.Observation.Run != version.ManifestSHA256 {
			t.Fatalf("other = (%+v, %v), want its figure left at the version replaced", row.Observation, err)
		}
	})

	t.Run("an entry the listing could not read", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.LockFolder(t, "other/locked")
		record.Current = record.List(t)
		record.Write(t, "data/more.txt", 3)
		record.Refresh(t, "data", storage.PathRefreshRequest{})
		if coverage := record.InventoryCoverage(t); coverage != "truncated" {
			t.Fatalf("coverage after = %q, want truncated", coverage)
		}
	})

	// The record says, beside a truncated coverage, how many entries the
	// listing could not read when they alone truncate it. A version
	// writes what it judged, and one that judges the coverage again says
	// it again.
	t.Run("the unread entries that alone truncate it", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.LockFolder(t, "other/locked")
		record.Current = record.List(t)
		unreadOnly := func() any {
			return swathtest.At(record.Lister.Inventory(t, record.Current), "result.unread_entries_only")
		}
		if unread := unreadOnly(); unread != 1.0 {
			t.Fatalf("unread entries alone, as listed = %v, want 1", unread)
		}

		handle := record.Handle(t)
		version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.Work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		swathtest.PublishInventoryVersion(t, record.Lister.Store, record.ID, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
		if unread := unreadOnly(); unread != nil {
			t.Fatalf("unread entries alone, after a version that states none = %v, want none", unread)
		}

		limit := record.limits.SetLinkedFiles(3)
		t.Cleanup(func() { record.limits.SetLinkedFiles(limit) })
		record.Write(t, "data/more.txt", 3)
		record.Refresh(t, "data", storage.PathRefreshRequest{})
		if after := record.Handle(t); after.ManifestSHA256 == version.ManifestSHA256 || after.UnreadEntriesOnly == nil || *after.UnreadEntriesOnly != 1 {
			t.Fatalf("the handle after the refresh = %+v, want a new version with 1 unread entry alone", after)
		}
		if coverage, unread := record.InventoryCoverage(t), unreadOnly(); coverage != "truncated" || unread != 1.0 {
			t.Fatalf("after a refresh that summed the totals again: coverage %q with %v unread entries alone, want truncated with 1", coverage, unread)
		}
	})
}

// lockable reports whether the lock file at path can be held exclusive now,
// as a removal of the inventory holds it, and lets it go again.
func lockable(t *testing.T, path string) bool {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return false
	}
	return unix.Flock(int(file.Fd()), unix.LOCK_UN) == nil
}

// TestFolderRefreshFallsBackWithoutTheVersionsLock: a refresh whose version
// swath refused before the walk, here for a base version the inventory
// does not hold, falls back to a plain walk for its figures alone, and
// holds the inventory's owner lock no longer, so a removal of the
// inventory need not wait for that walk.
func TestFolderRefreshFallsBackWithoutTheVersionsLock(t *testing.T) {
	record := newVersionedRecord(t)
	owner := record.Handle(t).Location + ".owner"

	var free []bool
	watch := func(observer *listingread.TestVersionObserver) {
		observer.SpoilBaseManifest(strings.Repeat("0", 64))
		observer.WrapFolderWalk(func(walk func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)) func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			return func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
				return walk(ctx, live, request, func(batch listing.WalkBatch) error {
					free = append(free, lockable(t, owner))
					return emit(batch)
				})
			}
		})
	}
	prepared, observer := driveVersion(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, "data", watch, nil)
	if prepared != nil || observer.Declined() == nil {
		t.Fatalf("prepared = %v, declined %v, want swath's refusal", prepared, observer.Declined())
	}
	if len(free) == 0 || slices.Contains(free, false) {
		t.Fatalf("the owner lock could be held exclusive at the plain walk's batches: %v, want at every one", free)
	}
}

// TestFolderReadFromALocatedListingWithAnotherShortfallIsTruncated: the
// listing records where its one unread entry lies, but the inventory's
// tally also stopped at its hard-link limit, so its unread entries are not
// its only shortfall. A folder read from it that holds no unread place is
// then truncated for that entry, as a page or a usage report of it is.
func TestFolderReadFromALocatedListingWithAnotherShortfallIsTruncated(t *testing.T) {
	record := newVersionedRecord(t)
	record.LockFolder(t, "other/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.Work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}
	record.limits.SetLinkedFiles(1)

	record.Current = record.List(t)
	// The tally stopped before it counted a file.
	record.Use(t, record.Current)
	if handle := record.Handle(t); handle.UnreadEntriesOnly != nil {
		t.Fatalf("inventory unread-only count = %v, want none", *handle.UnreadEntriesOnly)
	}
	record.Register(t, "data/sub", false)
	fromInventory := storage.EntrySourceInventory
	record.Refresh(t, "data/sub", storage.PathRefreshRequest{Source: &fromInventory})
	if figure := record.SavedFigure(t, "data/sub"); !strings.HasPrefix(figure, "directory truncated ") || record.Unread(t, "data/sub") != 1 {
		t.Fatalf("data/sub read from the inventory = %s with %d unread, want truncated by the one unread entry", figure, record.Unread(t, "data/sub"))
	}
}

// TestFolderReadFromALocatedListingWithAPartialRangeAndAnotherShortfall:
// as TestFolderReadFromALocatedListingWithAnotherShortfallIsTruncated,
// once a refresh of a folder that is not registered wrote a range that
// records the place it could not read: the inventory's other shortfall
// still truncates a folder read from it.
func TestFolderReadFromALocatedListingWithAPartialRangeAndAnotherShortfall(t *testing.T) {
	record := newVersionedRecord(t)
	record.LockFolder(t, "other/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.Work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}
	record.limits.SetLinkedFiles(1)

	record.Current = record.List(t)
	// The tally stopped before it counted a file.
	record.Use(t, record.Current)
	record.Refresh(t, "other", storage.PathRefreshRequest{})
	if !slices.ContainsFunc(record.metadata(t).RefreshedRanges, func(refreshed reader.RefreshedRange) bool { return refreshed.Partial() }) {
		t.Fatal("the refresh of other wrote no range that records its place")
	}
	if handle := record.Handle(t); handle.UnreadEntriesOnly != nil {
		t.Fatalf("inventory unread-only count = %v, want none", *handle.UnreadEntriesOnly)
	}
	record.Register(t, "data/sub", false)
	fromInventory := storage.EntrySourceInventory
	record.Refresh(t, "data/sub", storage.PathRefreshRequest{Source: &fromInventory})
	if figure := record.SavedFigure(t, "data/sub"); !strings.HasPrefix(figure, "directory truncated ") {
		t.Fatalf("data/sub read from the inventory = %s, want truncated", figure)
	}
}

// metadata is the metadata of the inventory in use of record.
func (record versionedRecord) metadata(t *testing.T) reader.Metadata {
	t.Helper()
	handle := record.Handle(t)
	return swathtest.OpenSnapshot(t, handle.Location, handle.ManifestSHA256).Metadata()
}

// TestAFolderRefreshWhoseCallerLeavesPublishesNothing refreshes a
// registered folder of a Filesystem against its managed inventory while
// its caller leaves: at the capture's admission (Options.Admit), before
// anything of the listing is read, and as the walk starts. Either fails
// with the cause the caller left with: no version is offered, and neither
// is a declined version, read live instead, or a path not found.
func TestAFolderRefreshWhoseCallerLeavesPublishesNothing(t *testing.T) {
	record := newVersionedRecord(t)
	for _, test := range []struct {
		name     string
		admitted bool
	}{
		{"at its admission", false},
		{"at the walk", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, leave := context.WithCancelCause(t.Context())
			defer leave(nil)
			var asked atomic.Int32
			limits := record.limits.CloneWithAdmission(storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
				asked.Add(1)
				if test.admitted {
					return ctx, func() {}, nil
				}
				leave(errGone)
				return nil, nil, context.Cause(ctx)
			}))
			store := &swathtest.OfferingStore{RefreshRepository: record.Lister.Store}
			resolver, openCount := listingread.NewTestRefreshResolverWithOpenCount(t, record.Lister.Store, limits, nil, nil, func() { leave(errGone) })
			refresher := storage.NewRefresher(store, resolver, record.Lister.Backend.Service, nil)

			_, err := refresher.RefreshPath(ctx, record.ID, "data", storage.PathRefreshRequest{})
			if !errorsIsGone(err) {
				t.Fatalf("refresh = %v, want the cause its caller left with", err)
			}
			if asked.Load() != 1 || len(store.Offered) != 0 {
				t.Fatalf("admissions asked %d, versions offered %d; want one asked, none offered", asked.Load(), len(store.Offered))
			}
			if !test.admitted && openCount() != 0 {
				t.Fatalf("%d listings opened before the capture was admitted, want none", openCount())
			}
		})
	}
}
