// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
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
	return figureOf(row.Observation)
}

// figureOf is an observation's figure as text, but for when it was
// observed and where it came from.
func figureOf(observation *storage.ObservationRecord) string {
	if observation == nil {
		return "never observed"
	}

	figure := fmt.Sprintf("%s %s links=%d", observation.Kind, observation.Coverage, observation.SymlinkCount)
	if stats := observation.Stats; stats != nil {
		figure += fmt.Sprintf(" files=%d size=%s allocated=%s newest=%s", stats.Count, known(stats.SizeBytes), known(stats.AllocatedBytes), knownTime(stats.ModifiedAt))
	}
	if exact := observation.Exact; exact != nil {
		figure += fmt.Sprintf(" entry size=%s allocated=%s modified=%s", known(exact.SizeBytes), known(exact.AllocatedBytes), knownTime(exact.ModifiedAt))
	}
	return figure
}

// unreadOf is what an observation counts as left out, as text.
func unreadOf(observation *storage.ObservationRecord) string {
	return fmt.Sprintf("refused=%d mounts=%d budget=%d io=%d", observation.PermissionDeniedCount, observation.NestedMountCount, observation.BudgetCount, observation.IOErrorCount)
}

func known(value *int64) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprint(*value)
}

func knownTime(value *time.Time) string {
	if value == nil {
		return "unknown"
	}
	return value.UTC().Format(time.RFC3339Nano)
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
	return folderFiles(t, record.handle(t).Location)
}

// added are the files of after that before does not hold, and how many of
// them are manifests.
func added(before, after map[string]bool) (files []string, manifests int) {
	for file := range after {
		if !before[file] {
			files = append(files, file)
			if filepath.Ext(file) == ".json" {
				manifests++
			}
		}
	}
	return files, manifests
}

// drive is driveVersion of the folder at path.
func (record versionedRecord) drive(t *testing.T, path string) (*storage.InventoryVersionUpdate, *versionObserver) {
	t.Helper()
	return driveVersion(t, record.lister, record.id, path, nil, nil)
}

// driveVersion is one refresh of path in the storage id taken apart, as
// the refresher runs it up to the publication: the capture is armed
// against the inventory in use, armed, when it is not nil, sees the
// observer so armed, the path is read, edit, when it is not nil, changes
// the read as it ended, and the version is prepared. It answers the
// version, nil when the read was written into none, and the observer,
// whose declined says why.
func driveVersion(t *testing.T, lister *listerRecord, id extid.StorageID, path string, armed func(*versionObserver), edit func(*storage.PathRead)) (*storage.InventoryVersionUpdate, *versionObserver) {
	t.Helper()
	return driveCapture(t, lister, id, path, storage.CaptureWhole, armed, edit)
}

// driveCapture is driveVersion with the capture in mode. In a mode other
// than storage.CaptureWhole the path is a folder that is not registered,
// which the read looks up before the registered paths under it and does
// not settle.
func driveCapture(t *testing.T, lister *listerRecord, id extid.StorageID, path string, mode storage.CaptureMode, armed func(*versionObserver), edit func(*storage.PathRead)) (*storage.InventoryVersionUpdate, *versionObserver) {
	t.Helper()
	ctx := t.Context()
	store := lister.backend.Store

	binding, err := store.InventoryListingBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(store)
	t.Cleanup(func() { _ = browser.Close() })
	source, err := newRefreshObserverResolver("test", browser).Resolve(ctx, id, binding)
	if err != nil {
		t.Fatal(err)
	}
	observer := source.(*versionObserver)
	t.Cleanup(func() { _ = observer.Close() })

	inUse, ok, err := store.InventoryInUse(ctx, id)
	if err != nil || !ok {
		t.Fatalf("inventory in use = %v, %v", ok, err)
	}
	if captured, err := observer.CaptureRange(ctx, id, path, inUse, mode); err != nil || !captured {
		t.Fatalf("CaptureRange = %v, %v (declined: %v)", captured, err, observer.declined)
	}
	if armed != nil {
		armed(observer)
	}

	rows, err := store.RegisteredPathsUnder(ctx, id, path)
	if err != nil {
		t.Fatal(err)
	}
	read := storage.PathRead{StorageID: id, Path: path, Source: storage.ObservationSourceLive, Captured: map[string]bool{}, Found: map[string]storage.ObservationRecord{}}
	paths := make([]string, 0, len(rows)+1)
	if mode != storage.CaptureWhole {
		paths = append(paths, path)
		read.UnregisteredTarget = true
	}
	for _, row := range rows {
		paths = append(paths, row.Path)
		read.Captured[row.Path] = true
	}
	results, err := observer.ObserveMany(ctx, reconcile.Target{Path: path}, paths, reconcile.Limits{})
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

	prepared, err := observer.PrepareVersion(ctx, read, ancestors)
	if err != nil {
		t.Fatal(err)
	}
	return prepared, observer
}

// settledFromSaved is, for each path above the read that update prepared,
// whether its figure was settled from its saved one (true) or measured
// again (false).
func settledFromSaved(update storage.InventoryVersionUpdate) map[string]bool {
	settled := make(map[string]bool, len(update.Ancestors))
	for _, ancestor := range update.Ancestors {
		settled[ancestor.Path] = ancestor.FromSaved
	}
	return settled
}

func (record versionedRecord) publish(t *testing.T, prepared *storage.InventoryVersionUpdate) {
	t.Helper()
	if _, err := record.lister.backend.Store.PublishInventoryVersion(t.Context(), record.id, *prepared); err != nil {
		t.Fatal(err)
	}
}

// TestFolderRefreshSettlesParentsFromTheirSavedFigures: with every guard
// holding, the registered parent and the root, whose space on disk the
// listing records, are settled from their saved figures and the folder's
// old and new rows, and are what a fresh listing gives them; the
// inventory's space on disk is the root's.
func TestFolderRefreshSettlesParentsFromTheirSavedFigures(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)
	record.write(t, "data/sub/new.txt", 9)
	if err := os.Remove(filepath.Join(record.work, "data", "sub", "b.bin")); err != nil {
		t.Fatal(err)
	}
	before := record.handle(t)

	prepared, observer := record.drive(t, "data/sub")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); !settled["data"] || !settled[""] || len(settled) != 2 {
		t.Fatalf("settled from their saved figures = %v, want data and the root", settled)
	}
	if root := record.savedFigure(t, ""); prepared.Totals.AllocatedBytes == nil || prepared.Totals.UnmeasuredEntries != 0 || root == "never observed" {
		t.Fatalf("the root = %s with totals %+v, want an observed root and the inventory's space on disk, its own blocks included", root, prepared.Totals)
	}
	record.publish(t, prepared)
	root, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "")
	if err != nil {
		t.Fatal(err)
	}
	if root.Observation == nil || root.Observation.Stats == nil || root.Observation.Stats.AllocatedBytes == nil || *root.Observation.Stats.AllocatedBytes != *prepared.Totals.AllocatedBytes {
		t.Fatalf("the root = %s, want the inventory's %d bytes on disk", figureOf(root.Observation), *prepared.Totals.AllocatedBytes)
	}

	after := record.handle(t)
	if after.ManifestSHA256 == before.ManifestSHA256 || after.ManifestSHA256 != prepared.ManifestSHA256 || !after.PublishedAt.Equal(prepared.PublishedAt) {
		t.Fatalf("handle = %s published %v, want the new version %s published %v", after.ManifestSHA256, after.PublishedAt, prepared.ManifestSHA256, prepared.PublishedAt)
	}
	if reads := record.reads(t); len(reads.entries) == 0 || reads.data.Files != 2 {
		t.Fatalf("reads of the new version = %+v, want data's two files", reads)
	}
	if files := prepared.Totals.ObjectCount; files == nil || *files != 4 {
		t.Fatalf("the inventory's files = %v, want 4", files)
	}
	record.sameAsFreshListing(t, "data/sub", "data", "")
}

// TestFolderRefreshMeasuresParentsAgainWhenAGuardFails: a parent whose
// saved figure is of no version of the inventory, and every parent of a
// folder that holds a hard-linked file, is measured again from the new
// version, and is what a fresh listing gives it.
func TestFolderRefreshMeasuresParentsAgainWhenAGuardFails(t *testing.T) {
	t.Run("a parent whose figure names no version", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.write(t, "other/deep/d.txt", 11)
		record.register(t, "other", false)
		record.register(t, "other/deep", false)

		// A refresh under a limit publishes its figures alone: other has a
		// live figure that no version of the inventory holds.
		limit := int64(1000)
		record.refresh(t, "other", storage.PathRefreshRequest{MaxEntries: &limit})
		record.write(t, "other/deep/e.txt", 5)

		prepared, observer := record.drive(t, "other/deep")
		if prepared == nil {
			t.Fatalf("the read was written into no version: %v", observer.declined)
		}
		if settled := settledFromSaved(*prepared); settled["other"] || !settled[""] || len(settled) != 2 {
			t.Fatalf("settled from their saved figures = %v, want the root alone", settled)
		}
		record.publish(t, prepared)
		record.sameAsFreshListing(t, "other/deep", "other", "data", "")
	})

	t.Run("a hard-linked file", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.register(t, "data/sub", false)
		if err := os.Link(filepath.Join(record.work, "data", "a.txt"), filepath.Join(record.work, "data", "sub", "a-again.txt")); err != nil {
			t.Skipf("no hard links here: %v", err)
		}

		prepared, observer := record.drive(t, "data/sub")
		if prepared == nil {
			t.Fatalf("the read was written into no version: %v", observer.declined)
		}
		if settled := settledFromSaved(*prepared); settled["data"] || settled[""] || len(settled) != 2 {
			t.Fatalf("settled from their saved figures = %v, want neither data nor the root", settled)
		}
		record.publish(t, prepared)

		// The file's other name, data/a.txt, is a row of the older listing,
		// which has it with one link, so a reader of the new version counts
		// the file under both names until the Filesystem is listed again.
		// The saved figure is that reader's.
		summary, err := record.lister.backend.Service.Summarize(t.Context(), record.id, "data", storage.UsageQuery{Depth: 1})
		if err != nil {
			t.Fatal(err)
		}
		row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
		if err != nil || row.Observation == nil || row.Observation.Stats == nil {
			t.Fatalf("data = (%+v, %v)", row, err)
		}
		if stats := row.Observation.Stats; stats.Count != summary.Subtree.Files || stats.Count != 3 || known(stats.SizeBytes) != fmt.Sprint(summary.Subtree.SizeBytes) {
			t.Fatalf("data saved as %d files of %s bytes, and the inventory reads %d of %d; want both 3 files", stats.Count, known(stats.SizeBytes), summary.Subtree.Files, summary.Subtree.SizeBytes)
		}
	})

	t.Run("the newest file deleted", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.register(t, "data/sub", false)
		newest := time.Now().Add(time.Hour)
		if err := os.Chtimes(filepath.Join(record.work, "data", "sub", "b.bin"), newest, newest); err != nil {
			t.Fatal(err)
		}
		record.refresh(t, "data/sub", storage.PathRefreshRequest{})
		if err := os.Remove(filepath.Join(record.work, "data", "sub", "b.bin")); err != nil {
			t.Fatal(err)
		}

		prepared, observer := record.drive(t, "data/sub")
		if prepared == nil {
			t.Fatalf("the read was written into no version: %v", observer.declined)
		}
		if settled := settledFromSaved(*prepared); settled["data"] || settled[""] {
			t.Fatalf("settled from their saved figures = %v, want both measured again", settled)
		}
		record.publish(t, prepared)
		record.sameAsFreshListing(t, "data/sub", "data", "")
	})
}

// measuredFromInventory is the figure a refresh from the inventory in use
// gives path, measured from the current version's rows and written
// nowhere.
func (record versionedRecord) measuredFromInventory(t *testing.T, path string) storage.ObservationRecord {
	t.Helper()
	ctx := t.Context()
	store := record.lister.backend.Store
	binding, err := store.InventoryListingBinding(ctx, record.id)
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(store)
	defer func() { _ = browser.Close() }()

	observer, err := newRefreshObserverResolver("test", browser).ResolveInventory(ctx, record.id, binding, record.handle(t))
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
		saved, read := figureOf(row.Observation)+" "+unreadOf(row.Observation), figureOf(&measured)+" "+unreadOf(&measured)
		if saved != read {
			t.Errorf("%q names the current version with the figure\n  %s\nand a read of that version gives\n  %s", path, saved, read)
		}
	}
	return naming
}

// TestFolderRefreshCarriesUnaffectedFiguresToItsVersion: a refresh of one
// folder leaves the figure of a registered folder beside it, and of what
// is registered under that, naming the new version, each still what a
// read of that version gives. The next refresh under the folder beside it
// then settles it from its saved figure, and the record is what a fresh
// listing gives.
func TestFolderRefreshCarriesUnaffectedFiguresToItsVersion(t *testing.T) {
	record := newVersionedRecord(t)
	record.write(t, "other/deep/d.txt", 11)
	record.register(t, "other", false)
	record.register(t, "other/deep", false)
	record.refresh(t, "other", storage.PathRefreshRequest{})

	// A refresh of data moves the inventory on. other and other/deep hold
	// none of the keys it replaced, so their figures are the new version's.
	record.write(t, "data/more.txt", 3)
	record.refresh(t, "data", storage.PathRefreshRequest{})
	if naming := record.namingCurrentVersion(t, "other", "other/deep", "data", ""); len(naming) != 4 {
		t.Fatalf("figures that name the current version = %v, want other, other/deep, data and the root", naming)
	}

	record.write(t, "other/deep/e.txt", 5)
	prepared, observer := record.drive(t, "other/deep")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); !settled["other"] || !settled[""] || len(settled) != 2 {
		t.Fatalf("settled from their saved figures = %v, want other and the root", settled)
	}
	record.publish(t, prepared)
	if naming := record.namingCurrentVersion(t, "other", "other/deep", "data", ""); len(naming) != 4 {
		t.Fatalf("figures that name the current version = %v, want other, other/deep, data and the root", naming)
	}
	record.sameAsFreshListing(t, "other/deep", "other", "data", "")
}

// TestFolderRefreshThatFallsBackKeepsTheVersionsFigures: a refresh that
// publishes its figures alone leaves the inventory at its version, and the
// folder above it with the figure of that version, which does not hold
// what the refresh found; the folder's own figure then names no version.
// A refresh of a folder beside them carries the figure above to its
// version and leaves the one that names none. The next refresh of the
// folder is written into a version and settles the folder above it from
// that saved figure.
func TestFolderRefreshThatFallsBackKeepsTheVersionsFigures(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)
	record.register(t, "other", false)
	record.refresh(t, "data/sub", storage.PathRefreshRequest{})

	record.write(t, "data/sub/more.txt", 4)
	limit := int64(1000)
	record.refresh(t, "data/sub", storage.PathRefreshRequest{MaxEntries: &limit})
	record.write(t, "other/two.txt", 2)
	record.refresh(t, "other", storage.PathRefreshRequest{})
	if naming := record.namingCurrentVersion(t, "data/sub", "data", "other", ""); naming["data/sub"] || !naming["data"] || !naming["other"] || !naming[""] {
		t.Fatalf("figures that name the current version = %v, want data, other and the root, and not data/sub", naming)
	}

	prepared, observer := record.drive(t, "data/sub")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); !settled["data"] || !settled[""] || len(settled) != 2 {
		t.Fatalf("settled from their saved figures = %v, want data and the root", settled)
	}
	record.publish(t, prepared)
	record.sameAsFreshListing(t, "data/sub", "data", "other", "")
}

// TestFolderRefreshRecordsHowItWasSettled: the debug record of a version
// tells a refresh that settled the paths above it and the inventory's
// totals from what was saved from one that measured them again, and names
// no path.
func TestFolderRefreshRecordsHowItWasSettled(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)
	var log strings.Builder
	logged := func(observer *versionObserver) {
		observer.inventories.setLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}

	record.write(t, "data/sub/new.txt", 9)
	prepared, observer := driveVersion(t, record.lister, record.id, "data/sub", logged, nil)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if want := `msg="Inventory version" outcome=prepared parents_settled=2 parents_measured=0 totals=settled carries_others=true`; !strings.Contains(log.String(), want) {
		t.Fatalf("the record of a settled version = %q, want %s", log.String(), want)
	}
	record.publish(t, prepared)

	if err := os.Link(filepath.Join(record.work, "data", "a.txt"), filepath.Join(record.work, "data", "sub", "a-again.txt")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	log.Reset()
	if prepared, observer = driveVersion(t, record.lister, record.id, "data/sub", logged, nil); prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if want := `outcome=prepared parents_settled=0 parents_measured=2 totals=summed carries_others=true`; !strings.Contains(log.String(), want) || strings.Contains(log.String(), "data") {
		t.Fatalf("the record of a version measured again = %q, want %s and no path", log.String(), want)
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
			if written, _ := added(files, record.files(t)); len(written) != 0 {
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

// TestFolderRefreshDeclinesWhatSwathCannotPatch: a folder the walk cannot
// read whole declines the version by swath's own error, even for a read
// that says it left nothing out, and leaves nothing in the inventory's
// folder.
func TestFolderRefreshDeclinesWhatSwathCannotPatch(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	record := newVersionedRecord(t)
	closed := filepath.Join(record.work, "data", "sub")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	files := record.files(t)

	prepared, observer := driveVersion(t, record.lister, record.id, "data", nil, func(read *storage.PathRead) { read.LeftOut = false })
	if prepared != nil || !errors.Is(observer.declined, refresh.ErrIncompleteWalk) {
		t.Fatalf("drive = (%v, declined %v), want it declined for %v", prepared, observer.declined, refresh.ErrIncompleteWalk)
	}
	if written, _ := added(files, record.files(t)); len(written) != 0 {
		t.Fatalf("written into the inventory's folder: %v", written)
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
		t.Fatalf("data = %s, want the full figure of its 3 files of 5009 bytes", figureOf(observation))
	}
	if observation.Source != storage.ObservationSourceLive || observation.WrittenInto != nil {
		t.Fatalf("data = %+v, want a live figure written into no version", observation)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if written, _ := added(files, record.files(t)); len(written) != 0 {
		t.Fatalf("written into the inventory's folder: %v", written)
	}
}

// TestReplacedInReadsSwathsRanges: the key ranges swath names for a
// version of data/sub/ are that folder's subtree and, alone, the keys of a
// file named data/sub and of data stated again above it, as a file's and
// as a directory's.
func TestReplacedInReadsSwathsRanges(t *testing.T) {
	record := newVersionedRecord(t)
	handle := record.handle(t)
	version := writeInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/sub/")

	keys, err := replacedIn(version.Replaced, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"data", "data/", "data/sub"}; keys.scope != "data/sub/" || !slices.Equal(keys.exact, want) {
		t.Fatalf("replacedIn = %+v, want data/sub/ and %q alone", keys, want)
	}
}

// TestFolderRefreshStoppedBeforeItsTransaction: a refresh whose version
// swath wrote and that stopped before the record's transaction leaves the
// old version in use, read as before; what swath wrote stays, named by
// nothing, and the next refresh publishes a version of its own.
func TestFolderRefreshStoppedBeforeItsTransaction(t *testing.T) {
	record := newVersionedRecord(t)
	before, reads := record.handle(t), record.reads(t)
	record.write(t, "data/sub/new.txt", 9)

	prepared, observer := record.drive(t, "data")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	manifest := versionFile(t, before.Location, prepared.ManifestSHA256)

	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the record names %s, want the old version %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if again := record.reads(t); fmt.Sprint(again) != fmt.Sprint(reads) {
		t.Fatalf("reads = %+v, want the old version's %+v", again, reads)
	}

	record.refresh(t, "data", storage.PathRefreshRequest{})
	if after := record.handle(t); after.ManifestSHA256 == before.ManifestSHA256 || after.ManifestSHA256 == prepared.ManifestSHA256 {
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

			held := &holdingStore{Store: backend.Store, reached: make(chan struct{}), release: make(chan struct{})}
			browser := newInventoryBrowser(backend.Store)
			t.Cleanup(func() { _ = browser.Close() })
			loser := storage.NewRefresher(held, newRefreshObserverResolver("test", browser), backend.Service, nil)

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
			if _, manifests := added(earlier, record.files(t)); manifests != 3 {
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

	refusing := &refusingStore{Store: backend.Store}
	browser := newInventoryBrowser(backend.Store)
	t.Cleanup(func() { _ = browser.Close() })
	refresher := storage.NewRefresher(refusing, newRefreshObserverResolver("test", browser), backend.Service, nil)

	_, err := refresher.RefreshPath(t.Context(), record.id, "data", storage.PathRefreshRequest{})
	if !hasCode(err, apierr.CodeUnavailable) || !errors.Is(err, storage.ErrInventoryVersionChanged) {
		t.Fatalf("refresh = %v, want UNAVAILABLE for a version that kept changing", err)
	}
	if publishes := refusing.publishes.Load(); publishes != 3 {
		t.Fatalf("versions prepared and offered = %d, want 3", publishes)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s", after.ManifestSHA256)
	}
	if _, manifests := added(files, record.files(t)); manifests != 3 {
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
	registering := &registeringStore{Store: backend.Store, register: func() { record.register(t, "other", false) }}
	browser := newInventoryBrowser(backend.Store)
	t.Cleanup(func() { _ = browser.Close() })
	refresher := storage.NewRefresher(registering, newRefreshObserverResolver("test", browser), backend.Service, nil)

	if _, err := refresher.RefreshPath(t.Context(), record.id, "other/deep", storage.PathRefreshRequest{}); err != nil {
		t.Fatal(err)
	}
	if publishes := registering.publishes.Load(); publishes != 2 {
		t.Fatalf("versions offered = %d, want a refused one and a second", publishes)
	}
	if _, manifests := added(files, record.files(t)); manifests != 2 {
		t.Fatalf("new manifests = %d, want both walks', none removed", manifests)
	}
	record.sameAsFreshListing(t, "other/deep", "other", "")
}

// TestFolderRefreshLeavesAnImportedInventoryAlone: a Filesystem whose
// inventory in use was imported, its files not Varve's own, is refreshed
// as before: the folder's figures from a live read, and nothing written
// into the listing's folder.
func TestFolderRefreshLeavesAnImportedInventoryAlone(t *testing.T) {
	wired, inventory, root := inventoryInUseRecord(t, "dir")
	if status, answer := wired.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	_, described := wired.call(t, http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := wired.backend.Store.GetInventoryHandle(t.Context(), id)
	if err != nil || before.Managed {
		t.Fatalf("handle = %+v, %v, want an imported one", before, err)
	}
	files := folderFiles(t, before.Location)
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
	after, _, err := wired.backend.Store.GetInventoryHandle(t.Context(), id)
	if err != nil || after.ManifestSHA256 != before.ManifestSHA256 {
		t.Errorf("handle = %s, %v, want it left at %s", after.ManifestSHA256, err, before.ManifestSHA256)
	}
	if written, _ := added(files, folderFiles(t, before.Location)); len(written) != 0 {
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
	if observation := at(answer, "observation"); status != http.StatusOK || at(observation, "source") != "live" || at(observation, "inventory_id") != inventory {
		t.Fatalf("getPath data/sub = %d %v, want source live in inventory %s", status, answer, inventory)
	}

	one := int64(1)
	record.refresh(t, "data/sub", storage.PathRefreshRequest{MaxEntries: &one})
	outside, err := store.GetRegisteredPath(t.Context(), record.id.Owner(), "data/sub")
	if err != nil || outside.Observation == nil || outside.Observation.WrittenInto != nil || outside.Observation.OfInventory(handle.InventoryID) {
		t.Fatalf("data/sub refreshed outside the inventory = (%+v, %v), want a figure the inventory does not have", outside.Observation, err)
	}
}

// TestFolderRefreshTwiceSettlesFromTheFirst: a folder refreshed into the
// inventory, whose figure stays live, is settled from that figure as the
// parent of the next folder refreshed, and the root, settled by the first,
// too: the fast path recognizes both by the version they record.
func TestFolderRefreshTwiceSettlesFromTheFirst(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/sub", false)
	record.write(t, "data/one.txt", 1)
	record.refresh(t, "data", storage.PathRefreshRequest{})
	row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
	if err != nil || row.Observation == nil || row.Observation.Source != storage.ObservationSourceLive || row.Observation.WrittenInto == nil {
		t.Fatalf("data = (%+v, %v), want a live figure written into the inventory", row.Observation, err)
	}

	record.write(t, "data/sub/two.txt", 2)
	prepared, observer := record.drive(t, "data/sub")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); !settled["data"] || !settled[""] {
		t.Fatalf("settled from their saved figures = %v, want data and the root", settled)
	}
	record.publish(t, prepared)
	record.sameAsFreshListing(t, "data/sub", "data", "")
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

// TestFolderRefreshOfAnInventoryWithUnreadEntries: in an inventory whose
// listing could not read an entry and records where it is, outside data, a
// parent whose saved figure is a full live one written into the version
// replaced is measured again, not settled as full, and reads as full, as
// a fresh listing gives it.
func TestFolderRefreshOfAnInventoryWithUnreadEntries(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "other/locked")
	record.current = record.list(t)
	record.register(t, "data/sub", false)
	record.refresh(t, "data", storage.PathRefreshRequest{})
	if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory full ") {
		t.Fatalf("data after its live refresh = %s, want a full directory", figure)
	}

	record.write(t, "data/sub/newest.txt", 4)
	prepared, observer := record.drive(t, "data/sub")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); settled["data"] {
		t.Fatalf("settled from their saved figures = %v, want data measured again", settled)
	}
	record.publish(t, prepared)
	if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory full ") {
		t.Fatalf("data after the refresh of data/sub = %s, want a full directory", figure)
	}
	record.sameAsFreshListing(t, "data", "")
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
	limit := maxLinkedFiles
	maxLinkedFiles = 3
	t.Cleanup(func() { maxLinkedFiles = limit })

	record.lockFolder(t, "data/locked")
	record.current = record.list(t)
	record.register(t, "data/sub", false)
	if figure := record.savedFigure(t, "data"); !strings.HasPrefix(figure, "directory truncated ") || record.unread(t, "data") != 1 {
		t.Fatalf("data read from the inventory = %s with %d unread, want a directory truncated by the one unread entry", figure, record.unread(t, "data"))
	}

	record.write(t, "data/sub/newest.txt", 4)
	var log strings.Builder
	prepared, observer := driveVersion(t, record.lister, record.id, "data/sub", func(observer *versionObserver) {
		observer.inventories.setLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}, nil)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if want := `parents_settled=2 parents_measured=0 totals=settled carries_others=true`; !strings.Contains(log.String(), want) {
		t.Fatalf("the record of the version = %q, want %s", log.String(), want)
	}
	if files := prepared.Totals.ObjectCount; prepared.Coverage != storage.InventoryCoverageTruncated || files == nil || *files != 5 {
		t.Fatalf("the inventory = %v files, %s; want its 5 files, truncated still", files, prepared.Coverage)
	}
	record.publish(t, prepared)
	if files, coverage := at(record.lister.inventory(t, record.current), "result.file_count"), record.inventoryCoverage(t); files != 5.0 || coverage != "truncated" {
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

// TestFolderRefreshMeasuresAParentAgainWithItsUnreadEntries: in an
// inventory truncated by one entry its listing could not read, and by
// nothing else, a parent read from the inventory says so with the count
// (unread_entries_only). A refresh of a folder that holds a hard-linked
// file measures that parent again from the new version, and the figure it
// saves says the same, as a read of the inventory in use does.
func TestFolderRefreshMeasuresAParentAgainWithItsUnreadEntries(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "data/locked")
	if err := os.Link(filepath.Join(record.work, "data", "sub", "b.bin"), filepath.Join(record.work, "data", "sub", "b-again.bin")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	record.current = record.list(t)
	record.register(t, "data/sub", false)
	unreadOnly := func() int64 {
		t.Helper()
		row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), "data")
		if err != nil || row.Observation == nil {
			t.Fatalf("data = (%+v, %v)", row, err)
		}
		if row.Observation.UnreadEntriesOnly == nil {
			return 0
		}
		return *row.Observation.UnreadEntriesOnly
	}
	if unread := unreadOnly(); unread != 1 {
		t.Fatalf("data read from the inventory says %d unread entries alone truncate it, want 1", unread)
	}

	record.write(t, "data/sub/newest.txt", 4)
	prepared, observer := record.drive(t, "data/sub")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); settled["data"] {
		t.Fatalf("settled from their saved figures = %v, want data measured again", settled)
	}
	record.publish(t, prepared)
	if unread := unreadOnly(); unread != 1 {
		t.Fatalf("data measured again says %d unread entries alone truncate it, want 1", unread)
	}
	record.sameAsFreshListing(t, "data")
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

	limit := maxLinkedFiles
	maxLinkedFiles = 1
	t.Cleanup(func() { maxLinkedFiles = limit })

	record.current = record.list(t)
	record.register(t, "data/sub", false)
	record.register(t, "other", false)
	fromInventory := storage.EntrySourceInventory
	record.refresh(t, "other", storage.PathRefreshRequest{Source: &fromInventory})
	handle := record.handle(t)
	if handle.UnreadEntriesOnly != nil || record.unread(t, "") != 1 {
		t.Fatalf("inventory unread-only count = %v and root unread count = %d, want no unread-only count and one unread entry", handle.UnreadEntriesOnly, record.unread(t, ""))
	}
	files, ok := at(record.lister.inventory(t, record.current), "result.file_count").(float64)
	if !ok || files >= 4 {
		t.Fatalf("inventory tally counted %v files, want fewer than four after the hard-link limit", files)
	}
	before := handle.ManifestSHA256

	record.write(t, "data/sub/newest.txt", 4)
	var log strings.Builder
	prepared, observer := driveVersion(t, record.lister, record.id, "data/sub", func(observer *versionObserver) {
		observer.inventories.setLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}, nil)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if want := `parents_settled=0 parents_measured=2 totals=summed carries_others=false`; !strings.Contains(log.String(), want) {
		t.Fatalf("the record of the version = %q, want %s", log.String(), want)
	}
	record.publish(t, prepared)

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
		t.Fatalf("root after its bounded recount = %s (%s), want at most %d files, one I/O error and no unread-only qualifier", figureOf(got), unreadOf(got), full.Stats.Count)
	}
}

// TestFolderRefreshOverAnEntryTheListingCouldNotRead: the entry a listing
// could not read, whose place it records, lies in the folder refreshed,
// which the refresh reads whole. The new version then records no unread
// entry: the root is measured again, not settled from its saved figure,
// and the inventory and the root are full.
func TestFolderRefreshOverAnEntryTheListingCouldNotRead(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "other/locked")
	record.current = record.list(t)
	record.register(t, "other", false)
	if err := os.Chmod(filepath.Join(record.work, "other", "locked"), 0o755); err != nil {
		t.Fatal(err)
	}

	prepared, observer := record.drive(t, "other")
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if settled := settledFromSaved(*prepared); settled[""] {
		t.Fatalf("settled from their saved figures = %v, want the root measured again", settled)
	}
	record.publish(t, prepared)

	if figure := record.savedFigure(t, ""); !strings.HasPrefix(figure, "directory full ") || record.unread(t, "") != 0 {
		t.Fatalf("the root = %s with %d unread, want it full", figure, record.unread(t, ""))
	}
	if coverage := record.inventoryCoverage(t); coverage != "full" {
		t.Fatalf("the inventory = %s, want full", coverage)
	}
	record.sameAsFreshListing(t, "")
}

// TestFolderRefreshDeclinesAnEntryThatChangedBeforeTheWalk: a registered
// file that grows after the refresh looked it up and before its walk
// reached it would have one size in the version and another in its
// figure, so the read is written into no version, and publishes as a
// live read does.
func TestFolderRefreshDeclinesAnEntryThatChangedBeforeTheWalk(t *testing.T) {
	record := newVersionedRecord(t)
	record.register(t, "data/a.txt", false)

	grow := func(observer *versionObserver) {
		capture := observer.armed.captured.(*localfs.FolderCapture)
		walk := capture.Walk
		capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			appendByte(t, filepath.Join(record.work, "data", "a.txt"))
			return walk(ctx, live, request, emit)
		}
	}
	prepared, observer := driveVersion(t, record.lister, record.id, "data", grow, nil)
	if prepared != nil {
		file := prepared.Read.Found["data/a.txt"]
		t.Fatalf("the read was written into a version, with data/a.txt of %s bytes", known(file.Exact.SizeBytes))
	}
	if !errors.Is(observer.declined, errEntryChanged) {
		t.Fatalf("declined = %v, want errEntryChanged", observer.declined)
	}
}

// TestFolderRefreshDeclinesAFolderThatBecameAFileBeforeTheWalk: a
// registered folder replaced by a file after the refresh looked it up and
// before its walk reached it would be published as a folder beside a row
// of a file, so the read is written into no version.
func TestFolderRefreshDeclinesAFolderThatBecameAFileBeforeTheWalk(t *testing.T) {
	record := newVersionedRecord(t)
	record.write(t, "data/sub/inner.txt", 4)
	record.register(t, "data/sub", false)

	replace := func(observer *versionObserver) {
		capture := observer.armed.captured.(*localfs.FolderCapture)
		walk := capture.Walk
		capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			folder := filepath.Join(record.work, "data", "sub")
			if err := os.RemoveAll(folder); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(folder, []byte("now a file"), 0o644); err != nil {
				t.Fatal(err)
			}
			return walk(ctx, live, request, emit)
		}
	}
	prepared, observer := driveVersion(t, record.lister, record.id, "data", replace, nil)
	if prepared != nil {
		t.Fatalf("the read was written into a version, with data/sub a %s", prepared.Read.Found["data/sub"].Kind)
	}
	if !errors.Is(observer.declined, errEntryChanged) {
		t.Fatalf("declined = %v, want errEntryChanged", observer.declined)
	}
}

// TestFolderRefreshDeclinesAnEntryCreatedBeforeTheWalk: a registered path
// at which the refresh's lookup found nothing, created after that lookup
// and before the walk reached it, would be published absent, stamped with
// a version whose rows list it, so the read is written into no version.
// That holds for each kind of entry the walk meets, and for a registered
// path under a folder that did not exist when it was looked up.
func TestFolderRefreshDeclinesAnEntryCreatedBeforeTheWalk(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		create func(t *testing.T, record versionedRecord)
	}{
		{"a file", "data/new", func(t *testing.T, record versionedRecord) {
			record.write(t, "data/new", 3)
		}},
		{"a folder", "data/new", func(t *testing.T, record versionedRecord) {
			if err := os.Mkdir(filepath.Join(record.work, "data", "new"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"a symbolic link", "data/new", func(t *testing.T, record versionedRecord) {
			if err := os.Symlink("a.txt", filepath.Join(record.work, "data", "new")); err != nil {
				t.Fatal(err)
			}
		}},
		{"another entry", "data/new", func(t *testing.T, record versionedRecord) {
			if err := syscall.Mkfifo(filepath.Join(record.work, "data", "new"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file in a new folder", "data/new/inner.txt", func(t *testing.T, record versionedRecord) {
			record.write(t, "data/new/inner.txt", 3)
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionedRecord(t)
			record.register(t, test.path, false)

			// The walk's hook runs once every lookup of the read has
			// ended and before the walk starts.
			createBeforeWalk := func(observer *versionObserver) {
				capture := observer.armed.captured.(*localfs.FolderCapture)
				walk := capture.Walk
				capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
					test.create(t, record)
					return walk(ctx, live, request, emit)
				}
			}
			prepared, observer := driveVersion(t, record.lister, record.id, "data", createBeforeWalk, nil)
			if prepared != nil {
				record.publish(t, prepared)
				row, err := record.lister.backend.Store.GetRegisteredPath(t.Context(), record.id.Owner(), test.path)
				if err != nil {
					t.Fatal(err)
				}
				written := storage.InventoryVersion{InventoryID: prepared.Expected.InventoryID, ManifestSHA256: prepared.ManifestSHA256}
				if saved := row.Observation; saved != nil && saved.Kind == reconcile.KindAbsent &&
					saved.WrittenInto != nil && *saved.WrittenInto == written && record.listed(t, test.path) {
					t.Fatalf("%s was published absent, written into the version %s that lists it", test.path, written.ManifestSHA256)
				}
				t.Fatalf("the read was written into a version, with %s created before the walk", test.path)
			}
			if !errors.Is(observer.declined, errEntryChanged) {
				t.Fatalf("declined = %v, want errEntryChanged", observer.declined)
			}
		})
	}
}

// TestFolderRefreshKeepsAPartialReadWithAnEntryCreatedBeforeTheWalk: a read
// that left entries out, here those of a folder it could not list, settles
// no registered path absent, so an entry created at one after its lookup
// and before the walk reached it does not decline the version, which
// records what the read left out.
func TestFolderRefreshKeepsAPartialReadWithAnEntryCreatedBeforeTheWalk(t *testing.T) {
	record := newVersionedRecord(t)
	record.lockFolder(t, "other/locked")
	record.register(t, "other/new", false)

	createBeforeWalk := func(observer *versionObserver) {
		capture := observer.armed.captured.(*localfs.FolderCapture)
		walk := capture.Walk
		capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			record.write(t, "other/new", 3)
			return walk(ctx, live, request, emit)
		}
	}
	prepared, observer := driveCapture(t, record.lister, record.id, "other", storage.CaptureFolderWithGaps, createBeforeWalk, nil)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
	if !prepared.Read.LeftOut {
		t.Fatal("the read left nothing out, want a partial one")
	}
	if _, found := prepared.Read.Found["other/new"]; found {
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

	createBeforeWalk := func(observer *versionObserver) {
		capture := observer.armed.captured.(*localfs.FolderCapture)
		walk := capture.Walk
		capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			record.write(t, "data/new", 3)
			return walk(ctx, live, request, emit)
		}
	}
	notReached := func(read *storage.PathRead) {
		if _, found := read.Found["data/new"]; found {
			t.Fatal("the read found data/new, want it looked up before it was created")
		}
		read.Blocked = map[string]bool{"data/new": true}
	}
	prepared, observer := driveVersion(t, record.lister, record.id, "data", createBeforeWalk, notReached)
	if prepared == nil {
		t.Fatalf("the read was written into no version: %v", observer.declined)
	}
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
		appendByte(t, filepath.Join(record.work, "data", "a.txt"))
	}
	inventorySize := func(t *testing.T, record versionedRecord, key string) string {
		t.Helper()
		for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "data", 10) {
			if entryKey(entry) == key && entry.Exact != nil {
				return known(entry.Exact.SizeBytes)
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
			saved = known(row.Observation.Exact.SizeBytes)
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
// use.
func (record versionedRecord) inventoryCoverage(t *testing.T) string {
	t.Helper()
	coverage, _ := at(record.lister.inventory(t, record.current), "result.coverage").(string)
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
		version := writeInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		publishInventoryVersion(t, record.lister.backend.Store, record.id, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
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
			return at(record.lister.inventory(t, record.current), "result.unread_entries_only")
		}
		if unread := unreadOnly(); unread != 1.0 {
			t.Fatalf("unread entries alone, as listed = %v, want 1", unread)
		}

		handle := record.handle(t)
		version := writeInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/")
		files, bytes := int64(4), int64(5117)
		totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
		publishInventoryVersion(t, record.lister.backend.Store, record.id, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", handle.PublishedAt.Add(-time.Second), version.PublishedAt)
		if unread := unreadOnly(); unread != nil {
			t.Fatalf("unread entries alone, after a version that states none = %v, want none", unread)
		}

		limit := maxLinkedFiles
		maxLinkedFiles = 3
		t.Cleanup(func() { maxLinkedFiles = limit })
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
	watch := func(observer *versionObserver) {
		observer.armed.version.base = strings.Repeat("0", 64)
		capture := observer.armed.captured.(*localfs.FolderCapture)
		walk := capture.Walk
		capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			return walk(ctx, live, request, func(batch listing.WalkBatch) error {
				free = append(free, lockable(t, owner))
				return emit(batch)
			})
		}
	}
	prepared, observer := driveVersion(t, record.lister, record.id, "data", watch, nil)
	if prepared != nil || observer.declined == nil {
		t.Fatalf("prepared = %v, declined %v, want swath's refusal", prepared, observer.declined)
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
	limit := maxLinkedFiles
	maxLinkedFiles = 1
	t.Cleanup(func() { maxLinkedFiles = limit })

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
	limit := maxLinkedFiles
	maxLinkedFiles = 1
	t.Cleanup(func() { maxLinkedFiles = limit })

	record.current = record.list(t)
	record.refresh(t, "other", storage.PathRefreshRequest{})
	if !recordsPlaces(record.metadata(t)) {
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
	binding, err := record.lister.backend.Store.InventoryAttachmentBinding(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := reopenSwathListing(t.Context(), record.handle(t), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listing.Close() }()
	return listing.Metadata()
}
