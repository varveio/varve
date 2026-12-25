// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

// savedFigure is what a registered path's row holds of its observation, as
// text, but for when it was observed and where it came from.
func (record versionedRecord) savedFigure(t *testing.T, path string) string {
	t.Helper()
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), path)
	if err != nil {
		t.Fatalf("%q: %v", path, err)
	}
	return swathtest.FigureOf(row.Observation)
}

// savedFigures is savedFigure of each of paths.
func (record versionedRecord) savedFigures(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	figures := make(map[string]string, len(paths))
	for _, path := range paths {
		figures[path] = record.savedFigure(t, path)
	}
	return figures
}

// sameAsFreshListing fails unless the saved figures of paths are those a
// fresh listing of the whole Filesystem, put in use, gives them.
func (record versionedRecord) sameAsFreshListing(t *testing.T, paths ...string) {
	t.Helper()
	settled := record.savedFigures(t, paths...)
	record.list(t)
	for path, fresh := range record.savedFigures(t, paths...) {
		if settled[path] != fresh {
			t.Errorf("%q after the folder refresh:\n  %s\nafter a fresh listing:\n  %s", path, settled[path], fresh)
		}
	}
}

func (record versionedRecord) register(t *testing.T, path string, refresh bool) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "refresh": %t}`, path, refresh)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/work/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

func (record versionedRecord) write(t *testing.T, name string, size int) {
	t.Helper()
	path := filepath.Join(record.work, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// refresh refreshes path through the record's refresher, as refreshPath
// does.
func (record versionedRecord) refresh(t *testing.T, path string, request storage.PathRefreshRequest) storage.PathRefreshResult {
	t.Helper()
	result, err := record.lister.backend.Refresher.RefreshPath(t.Context(), record.id, path, request)
	if err != nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	return result
}

// files are the files the folder of the inventory in use holds.
func (record versionedRecord) files(t *testing.T) map[string]bool {
	t.Helper()
	return swathtest.FolderFiles(t, record.handle(t).Location)
}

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
	store := lister.store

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

// measuredFromInventory is the figure a refresh from the inventory in use
// gives path, measured from the current version's rows and written
// nowhere.
func (record versionedRecord) measuredFromInventory(t *testing.T, path string) storage.ObservationRecord {
	t.Helper()
	ctx := t.Context()
	store := record.lister.store
	binding, err := store.InventoryListingBinding(ctx, record.id)
	if err != nil {
		t.Fatal(err)
	}
	resolver := listingread.NewTestRefreshResolver(t, store, listingread.TestLimits{}, nil, nil, nil).(storage.InventoryRefreshObserverResolver)
	observer, err := resolver.ResolveInventory(ctx, record.id, binding, record.handle(t))
	if err != nil {
		t.Fatal(err)
	}
	if closer, ok := observer.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}

	results, err := observer.ObserveMany(ctx, reconcile.Target{Path: path}, []string{path}, reconcile.Limits{})
	if err != nil || len(results) != 1 || !results[0].Meaningful {
		t.Fatalf("measure %q from the inventory = %+v, %v", path, results, err)
	}
	return storage.ObservationOf(results[0].Result)
}

// namingCurrentVersion is which of paths have a saved figure that names
// the current version of the inventory in use. It fails unless each such
// figure, with what it counts as left out, is what a refresh of its path
// from that inventory measures from the version's rows
// (measuredFromInventory).
func (record versionedRecord) namingCurrentVersion(t *testing.T, paths ...string) map[string]bool {
	t.Helper()
	handle := record.handle(t)
	current := storage.InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}

	naming := map[string]bool{}
	for _, path := range paths {
		row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		if row.Observation == nil {
			continue
		}
		if version, ok := row.Observation.FromVersion(); !ok || version != current {
			continue
		}
		naming[path] = true

		measured := record.measuredFromInventory(t, path)
		saved, read := swathtest.FigureOf(row.Observation)+" "+swathtest.UnreadOf(row.Observation), swathtest.FigureOf(&measured)+" "+swathtest.UnreadOf(&measured)
		if saved != read {
			t.Errorf("%q names the current version with the figure\n  %s\nand a read of that version gives\n  %s", path, saved, read)
		}
	}
	return naming
}

// TestReplacedInReadsSwathsRanges: the key ranges swath names for a
// version of data/sub/ are that folder's subtree and, alone, the keys of a
// file named data/sub and of data stated again above it, as a file's and
// as a directory's.
func TestReplacedInReadsSwathsRanges(t *testing.T) {
	record := newVersionedRecord(t)
	handle := record.handle(t)
	version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/sub/")

	scope, exact, err := listingread.ReplacedInForTest(version.Replaced)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"data", "data/", "data/sub"}; scope != "data/sub/" || !slices.Equal(exact, want) {
		t.Fatalf("replacedIn = (%q, %q), want data/sub/ and %q alone", scope, exact, want)
	}
}

// lockFolder makes the folder name of the record's Filesystem unreadable
// until the test ends.
func (record versionedRecord) lockFolder(t *testing.T, name string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	locked := filepath.Join(record.work, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Join(locked, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
}

// unread is the I/O errors the saved figure of path counts.
func (record versionedRecord) unread(t *testing.T, path string) int64 {
	t.Helper()
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), path)
	if err != nil || row.Observation == nil {
		t.Fatalf("%q = (%+v, %v)", path, row, err)
	}
	return row.Observation.IOErrorCount
}

// A folder refresh settles the inventory totals and its ancestors when
// unread entries alone truncated their figures, even when the listing
// has more rows than the hard-link limit.
func TestFolderRefreshSettlesAFigureTruncatedByUnplacedEntriesPastTheRowCount(t *testing.T) {
	record := newVersionedRecord(t)
	record.lister.limits.SetLinkedFiles(3)

	record.lockFolder(t, "data/locked")
	record.current = record.list(t)
	record.register(t, "data/sub", false)
	if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory truncated ") || record.unread(t, "data") != 1 {
		t.Fatalf("data read from the inventory = %s with %d unread, want a directory truncated by the one unread entry", figure, record.unread(t, "data"))
	}

	record.write(t, "data/sub/newest.txt", 4)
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
	if files, coverage := swathtest.At(record.lister.Inventory(t, record.current), "result.file_count"), record.inventoryCoverage(t); files != 5.0 || coverage != "truncated" {
		t.Fatalf("the inventory after the refresh = %v files, %s; want 5, truncated", files, coverage)
	}

	if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory truncated ") || record.unread(t, "data") != 1 || record.unread(t, "") != 1 {
		t.Fatalf("data settled = %s with %d unread and the root %d, want truncated by the one unread entry", figure, record.unread(t, "data"), record.unread(t, ""))
	}
	if naming := record.namingCurrentVersion(t, "data", ""); !naming["data"] || !naming[""] {
		t.Fatalf("figures that name the current version = %v, want data and the root", naming)
	}
	if unread := record.unread(t, "data"); unread != 1 {
		t.Fatalf("data read from the new version counts %d unread, want 1", unread)
	}
	record.sameAsFreshListing(t, "data", "")
}

// TestFolderRefreshPastTheLimitOnLinkedFilesMeasuresAgain verifies fallback
// when the inventory tally stopped and did not save an unread-only count.
func TestFolderRefreshPastTheLimitOnLinkedFilesMeasuresAgain(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "data/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}

	record.lister.limits.SetLinkedFiles(1)

	record.current = record.list(t)
	record.register(t, "data/sub", false)
	record.register(t, "other", false)
	fromInventory := storage.EntrySourceInventory
	record.refresh(t, "other", storage.PathRefreshRequest{Source: &fromInventory})
	handle := record.handle(t)
	if handle.UnreadEntriesOnly != nil || record.unread(t, "") != 1 {
		t.Fatalf("inventory unread-only count = %v and root unread count = %d, want no unread-only count and one unread entry", handle.UnreadEntriesOnly, record.unread(t, ""))
	}
	files, ok := swathtest.At(record.lister.Inventory(t, record.current), "result.file_count").(float64)
	if !ok || files >= 4 {
		t.Fatalf("inventory tally counted %v files, want fewer than four after the hard-link limit", files)
	}
	before := handle.ManifestSHA256

	record.write(t, "data/sub/newest.txt", 4)
	refreshed := record.refreshInto(t, "data/sub", refreshOptions{})
	prepared := refreshed.Version
	if prepared == nil {
		t.Fatal("the read was written into no version")
	}
	if want := `parents_settled=0 parents_measured=2 totals=summed carries_others=false`; !strings.Contains(refreshed.Log, want) {
		t.Fatalf("the record of the version = %q, want %s", refreshed.Log, want)
	}

	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "other")
	if err != nil || row.Observation == nil || row.Observation.Run != before {
		t.Fatalf("other = (%+v, %v), want its figure left at the version replaced", row.Observation, err)
	}
	record.sameAsFreshListing(t, "data")
	root, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "")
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
			swathtest.AppendByte(t, filepath.Join(record.work, "data", "a.txt"))
		}},
		{
			name:    "a folder that became a file",
			prepare: func(t *testing.T, record versionedRecord) { record.write(t, "data/sub/inner.txt", 4) },
			path:    "data/sub",
			change: func(t *testing.T, record versionedRecord) {
				folder := filepath.Join(record.work, "data", "sub")
				if err := os.RemoveAll(folder); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(folder, []byte("now a file"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{name: "a file created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			record.write(t, "data/new", 3)
		}},
		{name: "a folder created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := os.Mkdir(filepath.Join(record.work, "data", "new"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a symbolic link created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := os.Symlink("a.txt", filepath.Join(record.work, "data", "new")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "another entry created", path: "data/new", change: func(t *testing.T, record versionedRecord) {
			if err := syscall.Mkfifo(filepath.Join(record.work, "data", "new"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a file created in a new folder", path: "data/new/inner.txt", change: func(t *testing.T, record versionedRecord) {
			record.write(t, "data/new/inner.txt", 3)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			if test.prepare != nil {
				test.prepare(t, record)
			}
			record.register(t, test.path, false)
			before := record.handle(t)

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
			if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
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
	record.lockFolder(t, "data/sub")
	files := record.files(t)

	var observer *listingread.TestVersionObserver
	refreshed := record.refreshInto(t, "data", refreshOptions{observed: func(bound *listingread.TestVersionObserver) { observer = bound }})
	if refreshed.Version != nil || observer == nil || !errors.Is(observer.Declined(), refresh.ErrIncompleteWalk) {
		t.Fatalf("the refresh offered %v, declined for %v; want it declined for %v", refreshed.Version, declinedBy(observer), refresh.ErrIncompleteWalk)
	}
	if written, _ := swathtest.Added(files, record.files(t)); len(written) != 0 {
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
	record.lockFolder(t, "other/locked")
	record.register(t, "other/new", false)

	refreshed := record.refreshInto(t, "other", refreshOptions{beforeWalk: func() { record.write(t, "other/new", 3) }})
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
	record.register(t, "data/new", false)

	createBeforeWalk := func(observer *listingread.TestVersionObserver) {
		observer.WrapFolderWalk(func(walk func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)) func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			return func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
				record.write(t, "data/new", 3)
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
	prepared, observer := driveVersion(t, record.lister, record.id, "data", createBeforeWalk, notReached)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.Declined())
	}
}

// inventoryCoverage is the coverage the record holds for the inventory in
// use, as its handle names it now.
func (record versionedRecord) inventoryCoverage(t *testing.T) string {
	t.Helper()
	inUse := extid.NewInventoryID(*record.handle(t).InventoryID).String()
	coverage, _ := swathtest.At(record.lister.Inventory(t, inUse), "result.coverage").(string)
	return coverage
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
		handle := record.handle(t)
		version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		swathtest.PublishInventoryVersion(t, record.lister.store, record.id, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
		if coverage := record.inventoryCoverage(t); coverage != "truncated" {
			t.Fatalf("coverage before = %q, want truncated", coverage)
		}
		record.register(t, "other", false)
		fromInventory := storage.EntrySourceInventory
		record.refresh(t, "other", storage.PathRefreshRequest{Source: &fromInventory})

		record.write(t, "data/more.txt", 3)
		record.refresh(t, "data", storage.PathRefreshRequest{})
		if after := record.handle(t); after.ManifestSHA256 == version.ManifestSHA256 {
			t.Fatal("the refresh wrote no version")
		}
		if coverage := record.inventoryCoverage(t); coverage != "full" {
			t.Fatalf("coverage after = %q, want full", coverage)
		}

		// other was read while the inventory was judged truncated. The
		// version judges it otherwise, so other's figure is not carried
		// to it and still names the version it was read from.
		row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "other")
		if err != nil || row.Observation == nil || row.Observation.Run != version.ManifestSHA256 {
			t.Fatalf("other = (%+v, %v), want its figure left at the version replaced", row.Observation, err)
		}
	})

	t.Run("an entry the listing could not read", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.lockFolder(t, "other/locked")
		record.current = record.list(t)
		record.write(t, "data/more.txt", 3)
		record.refresh(t, "data", storage.PathRefreshRequest{})
		if coverage := record.inventoryCoverage(t); coverage != "truncated" {
			t.Fatalf("coverage after = %q, want truncated", coverage)
		}
	})

	// The record says, beside a truncated coverage, how many entries the
	// listing could not read when they alone truncate it. A version
	// writes what it judged, and one that judges the coverage again says
	// it again.
	t.Run("the unread entries that alone truncate it", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.lockFolder(t, "other/locked")
		record.current = record.list(t)
		unreadOnly := func() any {
			return swathtest.At(record.lister.Inventory(t, record.current), "result.unread_entries_only")
		}
		if unread := unreadOnly(); unread != 1.0 {
			t.Fatalf("unread entries alone, as listed = %v, want 1", unread)
		}

		handle := record.handle(t)
		version := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		swathtest.PublishInventoryVersion(t, record.lister.store, record.id, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
		if unread := unreadOnly(); unread != nil {
			t.Fatalf("unread entries alone, after a version that states none = %v, want none", unread)
		}

		limit := record.lister.limits.SetLinkedFiles(3)
		t.Cleanup(func() { record.lister.limits.SetLinkedFiles(limit) })
		record.write(t, "data/more.txt", 3)
		record.refresh(t, "data", storage.PathRefreshRequest{})
		if after := record.handle(t); after.ManifestSHA256 == version.ManifestSHA256 || after.UnreadEntriesOnly == nil || *after.UnreadEntriesOnly != 1 {
			t.Fatalf("the handle after the refresh = %+v, want a new version with 1 unread entry alone", after)
		}
		if coverage, unread := record.inventoryCoverage(t), unreadOnly(); coverage != "truncated" || unread != 1.0 {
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
	owner := record.handle(t).Location + ".owner"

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
	prepared, observer := driveVersion(t, record.lister, record.id, "data", watch, nil)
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
	record.lockFolder(t, "other/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}
	record.lister.limits.SetLinkedFiles(1)

	record.current = record.list(t)
	if handle := record.handle(t); handle.UnreadEntriesOnly != nil {
		t.Fatalf("inventory unread-only count = %v, want none", *handle.UnreadEntriesOnly)
	}
	record.register(t, "data/sub", false)
	fromInventory := storage.EntrySourceInventory
	record.refresh(t, "data/sub", storage.PathRefreshRequest{Source: &fromInventory})
	if figure := record.savedFigure(t, "data/sub"); !strings.HasPrefix(figure, "directory truncated ") || record.unread(t, "data/sub") != 1 {
		t.Fatalf("data/sub read from the inventory = %s with %d unread, want truncated by the one unread entry", figure, record.unread(t, "data/sub"))
	}
}

// TestFolderReadFromALocatedListingWithAPartialRangeAndAnotherShortfall:
// as TestFolderReadFromALocatedListingWithAnotherShortfallIsTruncated,
// once a refresh of a folder that is not registered wrote a range that
// records the place it could not read: the inventory's other shortfall
// still truncates a folder read from it.
func TestFolderReadFromALocatedListingWithAPartialRangeAndAnotherShortfall(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "other/locked")
	for _, name := range []string{"README", "other/c.txt"} {
		path := filepath.Join(record.work, name)
		if err := os.Link(path, path+".link"); err != nil {
			t.Skipf("no hard links here: %v", err)
		}
	}
	record.lister.limits.SetLinkedFiles(1)

	record.current = record.list(t)
	record.refresh(t, "other", storage.PathRefreshRequest{})
	if !slices.ContainsFunc(record.metadata(t).RefreshedRanges, func(refreshed reader.RefreshedRange) bool { return refreshed.Partial() }) {
		t.Fatal("the refresh of other wrote no range that records its place")
	}
	if handle := record.handle(t); handle.UnreadEntriesOnly != nil {
		t.Fatalf("inventory unread-only count = %v, want none", *handle.UnreadEntriesOnly)
	}
	record.register(t, "data/sub", false)
	fromInventory := storage.EntrySourceInventory
	record.refresh(t, "data/sub", storage.PathRefreshRequest{Source: &fromInventory})
	if figure := record.savedFigure(t, "data/sub"); !strings.HasPrefix(figure, "directory truncated ") {
		t.Fatalf("data/sub read from the inventory = %s, want truncated", figure)
	}
}

// metadata is the metadata of the inventory in use of record.
func (record versionedRecord) metadata(t *testing.T) reader.Metadata {
	t.Helper()
	handle := record.handle(t)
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
			limits := record.lister.limits.CloneWithAdmission(storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
				asked.Add(1)
				if test.admitted {
					return ctx, func() {}, nil
				}
				leave(errGone)
				return nil, nil, context.Cause(ctx)
			}))
			store := &offeringStore{Store: record.lister.store}
			resolver, openCount := listingread.NewTestRefreshResolverWithOpenCount(t, record.lister.store, limits, nil, nil, func() { leave(errGone) })
			refresher := storage.NewRefresher(store, resolver, record.lister.backend.Service, nil)

			_, err := refresher.RefreshPath(ctx, record.id, "data", storage.PathRefreshRequest{})
			if !errorsIsGone(err) {
				t.Fatalf("refresh = %v, want the cause its caller left with", err)
			}
			if asked.Load() != 1 || len(store.offered) != 0 {
				t.Fatalf("admissions asked %d, versions offered %d; want one asked, none offered", asked.Load(), len(store.offered))
			}
			if !test.admitted && openCount() != 0 {
				t.Fatalf("%d listings opened before the capture was admitted, want none", openCount())
			}
		})
	}
}
