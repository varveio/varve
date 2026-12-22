// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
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

// TestFolderRefreshSettlesParentsAsTheirGuardsSay refreshes one folder
// into the inventory in use. A registered parent and the root are settled
// from their saved figures and the folder's old and new rows when every
// guard holds, and measured again from the new version when one fails: a
// figure that names no version, a hard-linked file, the newest file
// deleted, a figure written into the version replaced in an inventory
// that could not read an entry, a parent truncated by unread entries
// alone, or an unread entry inside the folder read whole. Each case names
// every parent the version settles or measures, and the inventory moves to
// the new version. Either way the record is what a fresh listing gives it.
func TestFolderRefreshSettlesParentsAsTheirGuardsSay(t *testing.T) {
	limit := int64(1000)
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, record versionedRecord)
		path    string
		settled map[string]bool
		fresh   []string
		check   func(t *testing.T, record versionedRecord, refreshed swathtest.VersionRefresh)
	}{
		{
			name: "every guard holding",
			prepare: func(t *testing.T, record versionedRecord) {
				record.register(t, "data/sub", false)
				record.write(t, "data/sub/new.txt", 9)
				if err := os.Remove(filepath.Join(record.work, "data", "sub", "b.bin")); err != nil {
					t.Fatal(err)
				}
			},
			path:    "data/sub",
			settled: map[string]bool{"data": true, "": true},
			fresh:   []string{"data/sub", "data", ""},
			check:   checkSettledVersion,
		},
		{
			name: "a parent refreshed into the inventory before",
			prepare: func(t *testing.T, record versionedRecord) {
				record.register(t, "data/sub", false)
				record.write(t, "data/one.txt", 1)
				record.refresh(t, "data", storage.PathRefreshRequest{})
				row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
				if err != nil || row.Observation == nil || row.Observation.Source != storage.ObservationSourceLive || row.Observation.WrittenInto == nil {
					t.Fatalf("data = (%+v, %v), want a live figure written into the inventory", row.Observation, err)
				}
				record.write(t, "data/sub/two.txt", 2)
			},
			path:    "data/sub",
			settled: map[string]bool{"data": true, "": true},
			fresh:   []string{"data/sub", "data", ""},
		},
		{
			name: "figures carried to the version of a refresh beside them",
			prepare: func(t *testing.T, record versionedRecord) {
				record.write(t, "other/deep/d.txt", 11)
				record.register(t, "other", false)
				record.register(t, "other/deep", false)
				record.refresh(t, "other", storage.PathRefreshRequest{})
				// A refresh of data moves the inventory on. other and
				// other/deep hold none of the keys it replaced, so their
				// figures are the new version's.
				record.write(t, "data/more.txt", 3)
				record.refresh(t, "data", storage.PathRefreshRequest{})
				if naming := record.namingCurrentVersion(t, "other", "other/deep", "data", ""); len(naming) != 4 {
					t.Fatalf("figures that name the current version = %v, want other, other/deep, data and the root", naming)
				}
				record.write(t, "other/deep/e.txt", 5)
			},
			path:    "other/deep",
			settled: map[string]bool{"other": true, "": true},
			fresh:   []string{"other/deep", "other", "data", ""},
			check: func(t *testing.T, record versionedRecord, _ swathtest.VersionRefresh) {
				if naming := record.namingCurrentVersion(t, "other", "other/deep", "data", ""); len(naming) != 4 {
					t.Fatalf("figures that name the current version = %v, want other, other/deep, data and the root", naming)
				}
			},
		},
		{
			name: "a parent kept at its version by a refresh that fell back",
			prepare: func(t *testing.T, record versionedRecord) {
				record.register(t, "data/sub", false)
				record.register(t, "other", false)
				record.refresh(t, "data/sub", storage.PathRefreshRequest{})
				record.write(t, "data/sub/more.txt", 4)
				record.refresh(t, "data/sub", storage.PathRefreshRequest{MaxEntries: &limit})
				record.write(t, "other/two.txt", 2)
				record.refresh(t, "other", storage.PathRefreshRequest{})
				if naming := record.namingCurrentVersion(t, "data/sub", "data", "other", ""); naming["data/sub"] || !naming["data"] || !naming["other"] || !naming[""] {
					t.Fatalf("figures that name the current version = %v, want data, other and the root, and not data/sub", naming)
				}
			},
			path:    "data/sub",
			settled: map[string]bool{"data": true, "": true},
			fresh:   []string{"data/sub", "data", "other", ""},
		},
		{
			name: "a parent whose figure names no version",
			prepare: func(t *testing.T, record versionedRecord) {
				record.write(t, "other/deep/d.txt", 11)
				record.register(t, "other", false)
				record.register(t, "other/deep", false)
				// A refresh under a limit publishes its figures alone:
				// other has a live figure that no version holds.
				record.refresh(t, "other", storage.PathRefreshRequest{MaxEntries: &limit})
				record.write(t, "other/deep/e.txt", 5)
			},
			path:    "other/deep",
			settled: map[string]bool{"other": false, "": true},
			fresh:   []string{"other/deep", "other", "data", ""},
		},
		{
			name: "a hard-linked file",
			prepare: func(t *testing.T, record versionedRecord) {
				record.register(t, "data/sub", false)
				if err := os.Link(filepath.Join(record.work, "data", "a.txt"), filepath.Join(record.work, "data", "sub", "a-again.txt")); err != nil {
					t.Skipf("no hard links here: %v", err)
				}
			},
			path:    "data/sub",
			settled: map[string]bool{"data": false, "": false},
			check:   checkLinkedFileCountedTwice,
		},
		{
			name: "the newest file deleted",
			prepare: func(t *testing.T, record versionedRecord) {
				record.register(t, "data/sub", false)
				newest := time.Now().Add(time.Hour)
				if err := os.Chtimes(filepath.Join(record.work, "data", "sub", "b.bin"), newest, newest); err != nil {
					t.Fatal(err)
				}
				record.refresh(t, "data/sub", storage.PathRefreshRequest{})
				if err := os.Remove(filepath.Join(record.work, "data", "sub", "b.bin")); err != nil {
					t.Fatal(err)
				}
			},
			path:    "data/sub",
			settled: map[string]bool{"data": false, "": false},
			fresh:   []string{"data/sub", "data", ""},
		},
		{
			name: "a full live parent in an inventory with an unread entry",
			prepare: func(t *testing.T, record versionedRecord) {
				record.lockFolder(t, "other/locked")
				record.list(t)
				record.register(t, "data/sub", false)
				record.refresh(t, "data", storage.PathRefreshRequest{})
				if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory full ") {
					t.Fatalf("data after its live refresh = %s, want a full directory", figure)
				}
				record.write(t, "data/sub/newest.txt", 4)
			},
			path:    "data/sub",
			settled: map[string]bool{"data": false, "": true},
			fresh:   []string{"data", ""},
			check: func(t *testing.T, record versionedRecord, _ swathtest.VersionRefresh) {
				if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory full ") {
					t.Fatalf("data after the refresh of data/sub = %s, want a full directory", figure)
				}
			},
		},
		{
			name: "a parent truncated by unread entries alone, over a hard-linked file",
			prepare: func(t *testing.T, record versionedRecord) {
				record.lockFolder(t, "data/locked")
				if err := os.Link(filepath.Join(record.work, "data", "sub", "b.bin"), filepath.Join(record.work, "data", "sub", "b-again.bin")); err != nil {
					t.Skipf("no hard links here: %v", err)
				}
				record.list(t)
				record.register(t, "data/sub", false)
				if unread := record.unreadOnly(t, "data"); unread != 1 {
					t.Fatalf("data read from the inventory says %d unread entries alone truncate it, want 1", unread)
				}
				record.write(t, "data/sub/newest.txt", 4)
			},
			path:    "data/sub",
			settled: map[string]bool{"data": false, "": false},
			fresh:   []string{"data"},
			check: func(t *testing.T, record versionedRecord, _ swathtest.VersionRefresh) {
				if unread := record.unreadOnly(t, "data"); unread != 1 {
					t.Fatalf("data measured again says %d unread entries alone truncate it, want 1", unread)
				}
			},
		},
		{
			name: "the unread entry inside the folder read whole",
			prepare: func(t *testing.T, record versionedRecord) {
				record.lockFolder(t, "other/locked")
				record.list(t)
				record.register(t, "other", false)
				if err := os.Chmod(filepath.Join(record.work, "other", "locked"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			path:    "other",
			settled: map[string]bool{"": false},
			fresh:   []string{""},
			check: func(t *testing.T, record versionedRecord, _ swathtest.VersionRefresh) {
				if figure := record.savedFigure(t, ""); !strings.HasPrefix(figure, "directory full ") || record.unread(t, "") != 0 {
					t.Fatalf("the root = %s with %d unread, want it full", figure, record.unread(t, ""))
				}
				if coverage := record.inventoryCoverage(t); coverage != "full" {
					t.Fatalf("the inventory = %s, want full", coverage)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			test.prepare(t, record)

			before := record.handle(t)
			refreshed := record.refreshInto(t, test.path, refreshOptions{})
			if refreshed.Version == nil {
				t.Fatal("the read was written into no version")
			}
			if settled := settledFromSaved(*refreshed.Version); !maps.Equal(settled, test.settled) {
				t.Fatalf("settled from their saved figures = %v, want exactly %v", settled, test.settled)
			}
			if after := record.handle(t); after.ManifestSHA256 == before.ManifestSHA256 || after.ManifestSHA256 != refreshed.Version.ManifestSHA256 {
				t.Fatalf("the inventory is at %s after the refresh, was at %s; want the new version %s", after.ManifestSHA256, before.ManifestSHA256, refreshed.Version.ManifestSHA256)
			}
			if test.check != nil {
				test.check(t, record, refreshed)
			}
			if test.fresh != nil {
				record.sameAsFreshListing(t, test.fresh...)
			}
		})
	}
}

// checkSettledVersion fails unless the version refreshed is the record's,
// published, with the inventory's space on disk the root's, its own blocks
// included, and the folder's files read from it.
func checkSettledVersion(t *testing.T, record versionedRecord, refreshed swathtest.VersionRefresh) {
	t.Helper()
	version := refreshed.Version
	if version.Totals.AllocatedBytes == nil || version.Totals.UnmeasuredEntries != 0 {
		t.Fatalf("the inventory's totals = %+v, want its space on disk", version.Totals)
	}
	root, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "")
	if err != nil {
		t.Fatal(err)
	}
	if root.Observation == nil || root.Observation.Stats == nil || root.Observation.Stats.AllocatedBytes == nil || *root.Observation.Stats.AllocatedBytes != *version.Totals.AllocatedBytes {
		t.Fatalf("the root = %s, want the inventory's %d bytes on disk", swathtest.FigureOf(root.Observation), *version.Totals.AllocatedBytes)
	}
	if after := record.handle(t); after.ManifestSHA256 != version.ManifestSHA256 || !after.PublishedAt.Equal(version.PublishedAt) {
		t.Fatalf("handle = %s published %v, want the new version %s published %v", after.ManifestSHA256, after.PublishedAt, version.ManifestSHA256, version.PublishedAt)
	}
	if reads := record.reads(t); len(reads.entries) == 0 || reads.data.Files != 2 {
		t.Fatalf("reads of the new version = %+v, want data's two files", reads)
	}
	if files := version.Totals.ObjectCount; files == nil || *files != 4 {
		t.Fatalf("the inventory's files = %v, want 4", files)
	}
}

// checkLinkedFileCountedTwice fails unless data's saved figure is what a
// reader of the new version counts: the file's other name, data/a.txt, is
// a row of the older listing, which has it with one link, so that reader
// counts the file under both names until the Filesystem is listed again.
func checkLinkedFileCountedTwice(t *testing.T, record versionedRecord, _ swathtest.VersionRefresh) {
	t.Helper()
	summary, err := record.lister.backend.Explore.Summarize(t.Context(), record.id, "data", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
	if err != nil || row.Observation == nil || row.Observation.Stats == nil {
		t.Fatalf("data = (%+v, %v)", row, err)
	}
	if stats := row.Observation.Stats; stats.Count != summary.Subtree.Files || stats.Count != 3 || swathtest.Known(stats.SizeBytes) != fmt.Sprint(summary.Subtree.SizeBytes) {
		t.Fatalf("data saved as %d files of %s bytes, and the inventory reads %d of %d; want both 3 files", stats.Count, swathtest.Known(stats.SizeBytes), summary.Subtree.Files, summary.Subtree.SizeBytes)
	}
}

// unreadOnly is the count of unread entries that alone truncate the saved
// figure of path, 0 for none.
func (record versionedRecord) unreadOnly(t *testing.T, path string) int64 {
	t.Helper()
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), path)
	if err != nil || row.Observation == nil {
		t.Fatalf("%q = (%+v, %v)", path, row, err)
	}
	if row.Observation.UnreadEntriesOnly == nil {
		return 0
	}
	return *row.Observation.UnreadEntriesOnly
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
	reads := listingread.New(store, listingread.Options{})
	defer func() { _ = reads.Close() }()

	observer, err := reads.Resolver("test").(storage.InventoryRefreshObserverResolver).ResolveInventory(ctx, record.id, binding, record.handle(t))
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

// TestFolderRefreshRecordsHowItWasSettled: the debug record of a version
// tells a refresh that settled the paths above it and the inventory's
// totals from what was saved from one that measured them again, and names
// no path.
func TestFolderRefreshRecordsHowItWasSettled(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)

	record.write(t, "data/sub/new.txt", 9)
	refreshed := record.refreshInto(t, "data/sub", refreshOptions{})
	if want := `msg="Inventory version" outcome=prepared parents_settled=2 parents_measured=0 totals=settled carries_others=true`; !strings.Contains(refreshed.Log, want) {
		t.Fatalf("the record of a settled version = %q, want %s", refreshed.Log, want)
	}

	if err := os.Link(filepath.Join(record.work, "data", "a.txt"), filepath.Join(record.work, "data", "sub", "a-again.txt")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	refreshed = record.refreshInto(t, "data/sub", refreshOptions{})
	if want := `outcome=prepared parents_settled=0 parents_measured=2 totals=summed carries_others=true`; !strings.Contains(refreshed.Log, want) || strings.Contains(refreshed.Log, "data") {
		t.Fatalf("the record of a version measured again = %q, want %s and no path", refreshed.Log, want)
	}
}

// TestFolderRefreshFallsBackToFiguresAlone: a refresh that cannot be
// written into the inventory in use publishes its figures as a live read
// does and leaves the inventory as it was, with nothing new in its folder:
// swath refuses before it writes.
func TestFolderRefreshFallsBackToFiguresAlone(t *testing.T) {
	one, many := int64(1), int64(1000)
	for _, test := range []struct {
		name    string
		path    string
		prepare func(t *testing.T, record versionedRecord)
		request storage.PathRefreshRequest
	}{
		{name: "a read its entry limit stopped", path: "data", request: storage.PathRefreshRequest{MaxEntries: &one}},
		{name: "a read under an entry limit it did not reach", path: "data", request: storage.PathRefreshRequest{MaxEntries: &many}},
		{name: "a read under a time limit it did not reach", path: "data", request: storage.PathRefreshRequest{MaxDuration: new(time.Hour)}},
		{name: "a file", path: "README", prepare: func(t *testing.T, record versionedRecord) { record.register(t, "README", false) }},
		{
			name: "a folder the walk cannot read whole",
			path: "data",
			prepare: func(t *testing.T, record versionedRecord) {
				if os.Getuid() == 0 {
					t.Skip("root reads every folder")
				}
				closed := filepath.Join(record.work, "data", "sub")
				if err := os.Chmod(closed, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			if test.prepare != nil {
				test.prepare(t, record)
			}
			record.write(t, "data/more.txt", 3)
			before, files := record.handle(t), record.files(t)

			result := record.refresh(t, test.path, test.request)
			row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), test.path)
			if err != nil || row.Observation == nil {
				t.Fatalf("%s = (%+v, %v)", test.path, row, err)
			}
			if result.Source != storage.EntrySourceLive || row.Observation.Source != storage.ObservationSourceLive || row.Observation.InventoryID != nil {
				t.Errorf("the refresh answered %s and saved a figure from %s, want a live read's", result.Source, row.Observation.Source)
			}
			if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 || !after.PublishedAt.Equal(before.PublishedAt) {
				t.Errorf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
			}
			if written, _ := swathtest.Added(files, record.files(t)); len(written) != 0 {
				t.Errorf("written into the inventory's folder: %v", written)
			}
		})
	}
}

// TestFolderRefreshWithoutAnInventoryInUse: a Filesystem with no inventory
// in use is refreshed as before.
func TestFolderRefreshWithoutAnInventoryInUse(t *testing.T) {
	lister := newListerRecord(t)
	_, described := lister.serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record := versionedRecord{lister: lister, id: id, work: lister.work}
	record.register(t, "data", false)

	result := record.refresh(t, "data", storage.PathRefreshRequest{})
	if result.Source != storage.EntrySourceLive || result.UpdatedCount != 1 {
		t.Fatalf("refresh = %+v, want one path from a live read", result)
	}
	if figure := record.savedFigure(t, "data"); figure == "never observed" {
		t.Fatalf("data = %s", figure)
	}
}

// TestFolderRefreshReadsAgainWhenTheVersionCannotBeWritten: swath hands a
// folder's rows on while it lists and writes them, so a version it cannot
// write, here into a patches folder it may not write in, ends its walk
// when only the folder's own row was handed on. The refresh keeps nothing
// of that walk: it reads the folder again plainly, and saves what a plain
// refresh saves, written into no version.
func TestFolderRefreshReadsAgainWhenTheVersionCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}
	record := newVersionedRecord(t)
	before := record.handle(t)
	patches := filepath.Join(before.Location, "patches")
	if err := os.Mkdir(patches, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(patches, 0o755) })
	files := record.files(t)

	record.write(t, "data/more.txt", 3)
	result := record.refresh(t, "data", storage.PathRefreshRequest{})
	if result.Source != storage.EntrySourceLive {
		t.Fatalf("refresh = %+v, want a live read", result)
	}
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
	if err != nil || row.Observation == nil || row.Observation.Stats == nil {
		t.Fatalf("data = (%+v, %v)", row, err)
	}
	observation := row.Observation
	if stats := observation.Stats; observation.Coverage != reconcile.CoverageFull || stats.Count != 3 || stats.SizeBytes == nil || *stats.SizeBytes != 5009 {
		t.Fatalf("data = %s, want the full figure of its 3 files of 5009 bytes", swathtest.FigureOf(observation))
	}
	if observation.Source != storage.ObservationSourceLive || observation.WrittenInto != nil {
		t.Fatalf("data = %+v, want a live figure written into no version", observation)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if written, _ := swathtest.Added(files, record.files(t)); len(written) != 0 {
		t.Fatalf("written into the inventory's folder: %v", written)
	}
}

// TestFolderRefreshStoppedBeforeItsTransaction: a refresh whose version is
// written but never published leaves the record at the old version, its
// reads the old version's; the next refresh publishes a version of its
// own and leaves the unpublished version's manifest where it is.
func TestFolderRefreshStoppedBeforeItsTransaction(t *testing.T) {
	record := newVersionedRecord(t)
	before, reads := record.handle(t), record.reads(t)
	record.write(t, "data/sub/new.txt", 9)

	stopped := errors.New("stopped before its transaction")
	refreshed := record.refreshInto(t, "data", refreshOptions{refuse: stopped})
	if refreshed.Version == nil || !errors.Is(refreshed.Err, stopped) {
		t.Fatalf("refresh = (%v, %v), want a version offered and the stop", refreshed.Version, refreshed.Err)
	}
	manifest := swathtest.VersionFile(t, before.Location, refreshed.Version.ManifestSHA256)

	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the record names %s, want the old version %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if again := record.reads(t); fmt.Sprint(again) != fmt.Sprint(reads) {
		t.Fatalf("reads = %+v, want the old version's %+v", again, reads)
	}

	record.refresh(t, "data", storage.PathRefreshRequest{})
	if after := record.handle(t); after.ManifestSHA256 == before.ManifestSHA256 || after.ManifestSHA256 == refreshed.Version.ManifestSHA256 {
		t.Fatalf("the record names %s, want a version of the next refresh", after.ManifestSHA256)
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("the unpublished version's manifest: %v, want it kept", err)
	}
	record.sameAsFreshListing(t, "data", "")
}

// holdingStore is the record's store whose first publication of a version
// waits, once it is reached, until it is released.
type holdingStore struct {
	*sqlite.Store
	reached   chan struct{}
	release   chan struct{}
	once      sync.Once
	publishes atomic.Int32
}

func (store *holdingStore) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.publishes.Add(1)
	store.once.Do(func() {
		close(store.reached)
		<-store.release
	})
	return store.Store.PublishInventoryVersion(ctx, id, update)
}

// TestFolderRefreshLosesARaceAndWalksAgain: two refreshes prepare against
// one version. The one that publishes second finds the version moved,
// drops its version, walks its folder again and publishes against the new
// version; the record ends as a fresh listing has it, and nothing written
// is removed.
func TestFolderRefreshLosesARaceAndWalksAgain(t *testing.T) {
	for _, test := range []struct {
		name          string
		first, second string
	}{
		{name: "the same folder", first: "data/sub", second: "data/sub"},
		{name: "sibling folders", first: "data/sub", second: "other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			record.register(t, "data/sub", false)
			record.register(t, "other", false)
			record.refresh(t, "other", storage.PathRefreshRequest{})
			record.write(t, "data/sub/one.txt", 1)
			backend := record.lister.backend
			earlier := record.files(t)

			held := &holdingStore{Store: record.lister.store, reached: make(chan struct{}), release: make(chan struct{})}
			reads := listingread.New(record.lister.store, listingread.Options{})
			t.Cleanup(func() { _ = reads.Close() })
			loser := storage.NewRefresher(held, reads.Resolver("test"), backend.Service, nil)

			done := make(chan error, 1)
			go func() {
				_, err := loser.RefreshPath(t.Context(), record.id, test.first, storage.PathRefreshRequest{})
				done <- err
			}()
			select {
			case <-held.reached:
			case err := <-done:
				t.Fatalf("the first refresh ended before it published a version: %v", err)
			case <-time.After(time.Minute):
				t.Fatal("the first refresh never reached its publication")
			}

			// The first refresh holds a prepared version. Both folders change,
			// and the second refresh prepares against the same version and
			// publishes: only another walk of the first folder finds its new
			// file.
			record.write(t, "data/sub/three.txt", 3)
			record.write(t, test.second+"/two.txt", 2)
			record.refresh(t, test.second, storage.PathRefreshRequest{})
			won := record.handle(t).ManifestSHA256

			close(held.release)
			if err := <-done; err != nil {
				t.Fatalf("the first refresh: %v", err)
			}
			if publishes := held.publishes.Load(); publishes != 2 {
				t.Fatalf("the first refresh published %d times, want a refused one and a second", publishes)
			}
			if final := record.handle(t).ManifestSHA256; final == won {
				t.Fatal("the first refresh published no version after the one that won")
			}
			if _, manifests := swathtest.Added(earlier, record.files(t)); manifests != 3 {
				t.Fatalf("new manifests = %d, want the loser's two and the winner's, none removed", manifests)
			}
			if naming := record.namingCurrentVersion(t, "data/sub", "data", "other", ""); len(naming) != 4 {
				t.Fatalf("figures that name the current version = %v, want every one", naming)
			}
			record.sameAsFreshListing(t, "data/sub", "data", "other", "")
		})
	}
}

// refusingStore is the record's store that refuses every publication of a
// version as one prepared against a version since replaced.
type refusingStore struct {
	*sqlite.Store
	publishes atomic.Int32
}

func (store *refusingStore) PublishInventoryVersion(context.Context, extid.StorageID, storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.publishes.Add(1)
	return storage.PathRefreshResult{}, storage.ErrInventoryVersionChanged
}

// TestFolderRefreshGivesUpAfterItsAttempts: a refresh whose version keeps
// losing walks and prepares three times, then is UNAVAILABLE; it leaves
// the inventory as it was, and the three versions swath wrote unremoved.
func TestFolderRefreshGivesUpAfterItsAttempts(t *testing.T) {
	record := newVersionedRecord(t)
	record.write(t, "data/more.txt", 3)
	before, files := record.handle(t), record.files(t)
	backend := record.lister.backend

	refusing := &refusingStore{Store: record.lister.store}
	reads := listingread.New(record.lister.store, listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	refresher := storage.NewRefresher(refusing, reads.Resolver("test"), backend.Service, nil)

	_, err := refresher.RefreshPath(t.Context(), record.id, "data", storage.PathRefreshRequest{})
	if !swathtest.HasCode(err, apierr.CodeUnavailable) || !errors.Is(err, storage.ErrInventoryVersionChanged) {
		t.Fatalf("refresh = %v, want UNAVAILABLE for a version that kept changing", err)
	}
	if publishes := refusing.publishes.Load(); publishes != 3 {
		t.Fatalf("versions prepared and offered = %d, want 3", publishes)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s", after.ManifestSHA256)
	}
	if _, manifests := swathtest.Added(files, record.files(t)); manifests != 3 {
		t.Fatalf("new manifests = %d, want the three versions, none removed", manifests)
	}
}

// registeringStore is the record's store that, before the first
// publication of a version, registers a path above the folder refreshed.
type registeringStore struct {
	*sqlite.Store
	register  func()
	once      sync.Once
	publishes atomic.Int32
}

func (store *registeringStore) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.publishes.Add(1)
	store.once.Do(store.register)
	return store.Store.PublishInventoryVersion(ctx, id, update)
}

// TestFolderRefreshReadsAgainForAPathRegisteredAboveIt: a path registered
// above the folder after the refresh prepared its version has no figure in
// that version, so the refresh drops it, walks again and settles the new
// path too.
func TestFolderRefreshReadsAgainForAPathRegisteredAboveIt(t *testing.T) {
	record := newVersionedRecord(t)
	record.write(t, "other/deep/d.txt", 11)
	record.register(t, "other/deep", false)
	backend := record.lister.backend

	files := record.files(t)
	registering := &registeringStore{Store: record.lister.store, register: func() { record.register(t, "other", false) }}
	reads := listingread.New(record.lister.store, listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	refresher := storage.NewRefresher(registering, reads.Resolver("test"), backend.Service, nil)

	if _, err := refresher.RefreshPath(t.Context(), record.id, "other/deep", storage.PathRefreshRequest{}); err != nil {
		t.Fatal(err)
	}
	if publishes := registering.publishes.Load(); publishes != 2 {
		t.Fatalf("versions offered = %d, want a refused one and a second", publishes)
	}
	if _, manifests := swathtest.Added(files, record.files(t)); manifests != 2 {
		t.Fatalf("new manifests = %d, want both walks', none removed", manifests)
	}
	record.sameAsFreshListing(t, "other/deep", "other", "")
}

// TestFolderRefreshLeavesAnImportedInventoryAlone: a Filesystem whose
// inventory in use was imported, its files not Varve's own, is refreshed
// as before: the folder's figures from a live read, and nothing written
// into the listing's folder. That holds for a listing a Varve home wrote,
// imported with the lock file beside its folder.
func TestFolderRefreshLeavesAnImportedInventoryAlone(t *testing.T) {
	wired, inventory, root := inventoryInUseRecord(t, "dir")
	if status, answer := wired.PatchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	_, described := wired.Call(t, http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := wired.store.GetInventoryHandle(t.Context(), id)
	if err != nil || before.Managed {
		t.Fatalf("handle = %+v, %v, want an imported one", before, err)
	}
	if err := os.WriteFile(before.Location+".owner", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	files := swathtest.FolderFiles(t, before.Location)
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := wired.backend.Refresher.RefreshPath(t.Context(), id, "dir", storage.PathRefreshRequest{Source: new(storage.EntrySourceLive)})
	if err != nil {
		t.Fatal(err)
	}
	row, err := wired.backend.Store.GetRegisteredPath(t.Context(), id.Owner(), "dir")
	if err != nil || row.Observation == nil {
		t.Fatalf("dir = (%+v, %v)", row, err)
	}
	if result.Source != storage.EntrySourceLive || row.Observation.Source != storage.ObservationSourceLive {
		t.Errorf("the refresh answered %s and saved a figure from %s, want a live read's", result.Source, row.Observation.Source)
	}
	after, _, err := wired.store.GetInventoryHandle(t.Context(), id)
	if err != nil || after.ManifestSHA256 != before.ManifestSHA256 {
		t.Errorf("handle = %s, %v, want it left at %s", after.ManifestSHA256, err, before.ManifestSHA256)
	}
	if written, _ := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); len(written) != 0 {
		t.Errorf("written into the imported listing's folder: %v", written)
	}
}

// TestFolderRefreshKeepsItsFigureLive: a refreshed folder's figure is a
// live measurement that records the version it was written into, and the
// wire names that inventory as the one it is in, with source live; the
// registered path above it is from the inventory at that version. A
// refresh written into no version records none, so the inventory in use
// does not have it.
func TestFolderRefreshKeepsItsFigureLive(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)
	record.write(t, "data/sub/new.txt", 9)
	record.refresh(t, "data/sub", storage.PathRefreshRequest{})
	handle := record.handle(t)
	current := storage.InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}

	store := record.lister.backend.Store
	folder, err := store.GetRegisteredPath(t.Context(), record.id.Owner(), "data/sub")
	if err != nil || folder.Observation == nil {
		t.Fatalf("data/sub = (%+v, %v)", folder, err)
	}
	if observation := folder.Observation; observation.Source != storage.ObservationSourceLive || observation.InventoryID != nil || observation.WrittenInto == nil || *observation.WrittenInto != current || !observation.OfInventory(handle.InventoryID) {
		t.Fatalf("data/sub = %+v written into %v, want a live figure written into %+v", observation, observation.WrittenInto, current)
	}
	if observation := folder.Observation; observation.ObservedAt.After(handle.PublishedAt) {
		t.Fatalf("data/sub observed %v, after its version was published %v", observation.ObservedAt, handle.PublishedAt)
	}
	parent, err := store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
	if err != nil || parent.Observation == nil || parent.Observation.Source != storage.ObservationSourceInventory || parent.Observation.WrittenInto != nil || !parent.Observation.OfInventory(handle.InventoryID) || parent.Observation.Run != current.ManifestSHA256 {
		t.Fatalf("data = (%+v, %v), want from the inventory at the version written", parent.Observation, err)
	}

	inventory := extid.NewInventoryID(*handle.InventoryID).String()
	status, answer := record.lister.serve(http.MethodGet, "/api/v1/storage/work/path?path=data%2Fsub", "")
	if observation := swathtest.At(answer, "observation"); status != http.StatusOK || swathtest.At(observation, "source") != "live" || swathtest.At(observation, "inventory_id") != inventory {
		t.Fatalf("getPath data/sub = %d %v, want source live in inventory %s", status, answer, inventory)
	}

	one := int64(1)
	record.refresh(t, "data/sub", storage.PathRefreshRequest{MaxEntries: &one})
	outside, err := store.GetRegisteredPath(t.Context(), record.id.Owner(), "data/sub")
	if err != nil || outside.Observation == nil || outside.Observation.WrittenInto != nil || outside.Observation.OfInventory(handle.InventoryID) {
		t.Fatalf("data/sub refreshed outside the inventory = (%+v, %v), want a figure the inventory does not have", outside.Observation, err)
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

// listed reports whether the inventory in use lists an entry at path.
func (record versionedRecord) listed(t *testing.T, path string) bool {
	t.Helper()
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, filepath.ToSlash(filepath.Dir(path)), 10) {
		if string(entry.Key) == path {
			return true
		}
	}
	return false
}

// TestFolderRefreshOfAFolderThatBecameAFile: a folder of the inventory that
// is now a file is written in by walking the folder that holds it, which
// replaces that folder's other entries too. With a registered path beside
// it, whose figure would then differ from its row, the refresh writes no
// version and the inventory keeps that path's row; with none, the version
// is written.
func TestFolderRefreshOfAFolderThatBecameAFile(t *testing.T) {
	becomeFile := func(t *testing.T, record versionedRecord) {
		t.Helper()
		record.register(t, "data/sub", false)
		if err := os.RemoveAll(filepath.Join(record.work, "data", "sub")); err != nil {
			t.Fatal(err)
		}
		record.write(t, "data/sub", 3)
		swathtest.AppendByte(t, filepath.Join(record.work, "data", "a.txt"))
	}
	inventorySize := func(t *testing.T, record versionedRecord, key string) string {
		t.Helper()
		for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "data", 10) {
			if entryKey(entry) == key && entry.Exact != nil {
				return swathtest.Known(entry.Exact.SizeBytes)
			}
		}
		return "absent"
	}

	t.Run("a registered path beside it", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.register(t, "data/a.txt", true)
		becomeFile(t, record)
		before := record.handle(t)

		record.refresh(t, "data/sub", storage.PathRefreshRequest{})
		row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		saved := "never observed"
		if row.Observation != nil && row.Observation.Exact != nil {
			saved = swathtest.Known(row.Observation.Exact.SizeBytes)
		}
		if listed := inventorySize(t, record, "data/a.txt"); saved != listed {
			t.Errorf("data/a.txt saved with %s bytes and listed in the inventory in use with %s", saved, listed)
		}
		if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
			t.Errorf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
		}
	})

	t.Run("nothing registered beside it", func(t *testing.T) {
		record := newVersionedRecord(t)
		becomeFile(t, record)
		before := record.handle(t)

		record.refresh(t, "data/sub", storage.PathRefreshRequest{})
		if after := record.handle(t); after.ManifestSHA256 == before.ManifestSHA256 {
			t.Fatalf("the inventory stayed at %s, want a new version", before.ManifestSHA256)
		}
		if listed := inventorySize(t, record, "data/sub"); listed != "3" {
			t.Errorf("data/sub listed with %s bytes, want the file's 3", listed)
		}
		record.sameAsFreshListing(t, "data/sub", "data", "")
	})
}

// inventoryCoverage is the coverage the record holds for the inventory in
// use, as its handle names it now.
func (record versionedRecord) inventoryCoverage(t *testing.T) string {
	t.Helper()
	inUse := extid.NewInventoryID(*record.handle(t).InventoryID).String()
	coverage, _ := swathtest.At(record.lister.Inventory(t, inUse), "result.coverage").(string)
	return coverage
}
