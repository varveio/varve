// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// observationOf is the observation the record holds for a registered path,
// or nil when it has none.
func observationOf(t *testing.T, selected *v1Record, id extid.StorageID, path string) *storage.ObservationRecord {
	t.Helper()

	record, err := selected.backend.Store.GetRegisteredPath(context.Background(), id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	return record.Observation
}

// publishedFigures is everything a refresh publishes for one registered
// path, as text, so two refreshes of one tree compare whole. With listed,
// it gives each modification time to the microsecond, as a live refresh's
// expectation of an inventory's: a swath listing records no finer time,
// and the contract pads a time a source gave with less precision with
// zeros (`Timestamp` in api/v1/openapi.yaml), so a live refresh keeps
// nanoseconds an inventory cannot.
func publishedFigures(t *testing.T, selected *v1Record, id extid.StorageID, path string, listed bool) string {
	t.Helper()

	observation := observationOf(t, selected, id, path)
	if observation == nil {
		return "null"
	}

	exact, stats := observation.Exact, observation.Stats
	if listed && exact != nil {
		copied := *exact
		copied.ModifiedAt = toListedPrecision(copied.ModifiedAt)
		exact = &copied
	}
	if listed {
		stats = statsToListedPrecision(stats)
	}
	return asJSON(t, map[string]any{
		"kind":       observation.Kind,
		"exact":      exact,
		"stats":      stats,
		"coverage":   observation.Coverage,
		"exclusions": exclusionsOf(observation),
	})
}

// toListedPrecision is a modification time to the microsecond, as a
// swath listing records it, or nil for none.
func toListedPrecision(modified *time.Time) *time.Time {
	if modified == nil {
		return nil
	}
	truncated := modified.Truncate(time.Microsecond)
	return &truncated
}

// statsToListedPrecision is a directory's stats with its newest time to the
// microsecond, as a swath listing records it, or nil for none.
func statsToListedPrecision(stats *storage.StatsRecord) *storage.StatsRecord {
	if stats == nil {
		return nil
	}
	copied := *stats
	copied.ModifiedAt = toListedPrecision(copied.ModifiedAt)
	return &copied
}

// observationSource is where a registered path's observation was read
// from and when that read ended, or nothing when it has none.
func observationSource(t *testing.T, selected *v1Record, id extid.StorageID, path string) (storage.ObservationSource, *time.Time) {
	t.Helper()

	observation := observationOf(t, selected, id, path)
	if observation == nil {
		return "", nil
	}
	return observation.Source, &observation.ObservedAt
}

// exclusions counts what a read left out of an observation, by reason.
type exclusions struct {
	PermissionDenied int64
	NestedMount      int64
	Symlink          int64
	Budget           int64
	IOError          int64
}

func exclusionsOf(observation *storage.ObservationRecord) exclusions {
	return exclusions{
		PermissionDenied: observation.PermissionDeniedCount,
		NestedMount:      observation.NestedMountCount,
		Symlink:          observation.SymlinkCount,
		Budget:           observation.BudgetCount,
		IOError:          observation.IOErrorCount,
	}
}

// refreshPaths refreshes each registered path of a Filesystem, with the
// registered paths under it, from source, and answers the refreshes in
// order. A refresh that fails fails the test.
func refreshPaths(ctx context.Context, t *testing.T, selected *v1Record, id extid.StorageID, request storage.PathRefreshRequest, paths ...string) []storage.PathRefreshResult {
	t.Helper()

	results := make([]storage.PathRefreshResult, 0, len(paths))
	for _, path := range paths {
		result, err := selected.backend.Refresher.RefreshPath(ctx, id, path, request)
		if err != nil {
			t.Fatalf("refresh %q = %v", path, err)
		}
		results = append(results, result)
	}
	return results
}

// from is a refresh request naming its source.
func from(source storage.EntrySource) storage.PathRefreshRequest {
	return storage.PathRefreshRequest{Source: &source}
}

// refreshableDatasetAt is a local fixture recorded as a listing of root
// kept to its filesystem, as varve's own listings are: the one kind of
// Filesystem listing a refresh reads.
func refreshableDatasetAt(t *testing.T, fixture, root string) string {
	t.Helper()
	directory := localDatasetAt(t, fixture, root)
	editManifest(t, directory, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	return directory
}

// TestFilesystemRefreshFromInventoryMatchesALiveRefresh is the parity a
// Filesystem refresh from an inventory rests on: over one unchanged tree
// with hard links inside one registered path and across two, a symbolic
// link, an empty directory and nested directories, a refresh of each
// top registered path from the built-in swath's listing publishes the
// kind, exact facts, stats, coverage and exclusion counts a live refresh
// published, for every registered path, the two the tree does not have
// absent.
func TestFilesystemRefreshFromInventoryMatchesALiveRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)

	for _, directory := range []string{"empty", "one/deep/deeper", "two/left", "two/right"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for file, size := range map[string]int{"a.txt": 2, "big.bin": 70_000, "one/x": 5_000, "one/hard": 9_000, "one/deep/y": 1, "one/deep/deeper/z": 20_000, "two/left/shared": 12_000} {
		if err := os.WriteFile(filepath.Join(root, file), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"one/deep/hard-again": "one/hard", "two/right/shared-too": "two/left/shared"} {
		if err := os.Link(filepath.Join(root, target), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{"a.txt", "empty", "link", "link/below", "missing", "one", "one/deep", "one/hard", "two", "two/left", "two/right"}
	tops := []string{"a.txt", "empty", "link", "missing", "one", "two"}
	registerUnobserved(t, selected, id, paths)

	if err := os.Symlink("a.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	refreshPaths(ctx, t, selected, id, from(storage.EntrySourceLive), tops...)
	live := map[string]string{}
	for _, path := range paths {
		live[path] = publishedFigures(t, selected, id, path, true)
	}

	listInUse(t, selected, id)

	var updated int64
	for _, refreshed := range refreshPaths(ctx, t, selected, id, from(storage.EntrySourceInventory), tops...) {
		updated += refreshed.UpdatedCount
	}
	if updated != int64(len(paths)) {
		t.Fatalf("refreshes from the inventory updated %d paths, want every one, %d", updated, len(paths))
	}

	for _, path := range paths {
		// Putting the complete listing in use already published the missing paths.
		if source, _ := observationSource(t, selected, id, path); source != storage.ObservationSourceInventory {
			t.Fatalf("%q observation source = %q, want the inventory", path, source)
		}
		if listed := publishedFigures(t, selected, id, path, false); listed != live[path] {
			t.Errorf("%q from the inventory = %s\n\tlive = %s", path, listed, live[path])
		}
	}
}

// TestFilesystemInventoryThatFeedsNoRefresh keeps for browsing a listing
// a refresh cannot measure from: one that crossed onto other devices, and
// one of names alone. A refresh that would read it is refused and
// publishes nothing. A listing that stopped before the end of its
// scope is never in use (inventory admission), and swath writes no listing
// of a root it could not open.
func TestFilesystemInventoryThatFeedsNoRefresh(t *testing.T) {
	for name, dataset := range map[string]func(t *testing.T, root string) string{
		"not kept to one filesystem": func(t *testing.T, root string) string {
			return localDatasetAt(t, localFixture, root)
		},
		"names alone": func(t *testing.T, root string) string {
			return refreshableDatasetAt(t, localNamesFixture, root)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			selected := openV1Record(t)
			id, root := selected.inventoryFilesystemID(t)
			// v1 puts neither listing in use (INVENTORY_NOT_USABLE), so the
			// store puts it in use, as a record that held it in use would.
			seedGroupInventory(t, selected.backend, id, dataset(t, root))

			registerUnobserved(t, selected, id, []string{"dir"})

			if _, err := selected.backend.Refresher.RefreshPath(ctx, id, "dir", from(storage.EntrySourceInventory)); err == nil {
				t.Fatalf("refresh from a listing %s = nil, want it refused", name)
			}
			if observation := observationOf(t, selected, id, "dir"); observation != nil {
				t.Fatalf("dir after the refused refresh = %+v, want no observation", observation)
			}

			page, err := selected.backend.Service.ListEntries(ctx, id, "", storage.EntriesRequest{Limit: 100})
			if err != nil || page.Source != storage.EntrySourceInventory || len(page.Items) == 0 {
				t.Fatalf("entries = (%+v, %v), want the listing still browsed", page, err)
			}
		})
	}
}

// TestFilesystemInventoryWithUnreadEntriesTruncatesEveryDirectory refreshes
// from a listing that counts two entries it could not read and does not say
// which: every registered directory publishes the figures the same listing
// gives without them, truncated, with the two added to its io_error count,
// while a file keeps its exact facts and is truncated too (rule 3).
func TestFilesystemInventoryWithUnreadEntriesTruncatesEveryDirectory(t *testing.T) {
	directories := []string{"dir", "dir/nested", "empty"}
	paths := append(slices.Clone(directories), "a.txt")
	refreshFrom := func(unreadable int) map[string]*storage.ObservationRecord {
		ctx := context.Background()
		selected := openV1Record(t)
		id, root := selected.inventoryFilesystemID(t)
		registerUnobserved(t, selected, id, paths)

		location := refreshableDatasetAt(t, localFixture, root)
		if unreadable > 0 {
			editManifest(t, location, func(manifest map[string]any) {
				coverage := swathExtension(manifest)["coverage"].(map[string]any)
				coverage["complete"], coverage["unreadable"] = false, unreadable
			})
		}
		if err := selected.importInUse(ctx, id.String(), location); err != nil {
			t.Fatal(err)
		}
		refreshPaths(ctx, t, selected, id, from(storage.EntrySourceInventory), "dir", "empty", "a.txt")
		return observationsOf(t, selected, id, paths)
	}

	whole := refreshFrom(0)
	unread := refreshFrom(2)

	for _, path := range directories {
		got, want := unread[path], whole[path]
		if got == nil || want == nil || got.Stats == nil || want.Stats == nil || asJSON(t, got.Stats) != asJSON(t, want.Stats) {
			t.Errorf("%q = %+v, want the whole listing's stats in %+v", path, got, want)
			continue
		}
		if got.Coverage != observation.CoverageTruncated {
			t.Errorf("%q coverage = %v, want truncated", path, got.Coverage)
		}
		wantExclusions := exclusionsOf(want)
		wantExclusions.IOError += 2
		if exclusionsOf(got) != wantExclusions {
			t.Errorf("%q exclusions = %+v, want %+v", path, exclusionsOf(got), wantExclusions)
		}
	}

	file, wholeFile := unread["a.txt"], whole["a.txt"]
	if file == nil || wholeFile == nil || file.Coverage != observation.CoverageTruncated || file.Exact == nil || asJSON(t, file.Exact) != asJSON(t, wholeFile.Exact) {
		t.Errorf("a.txt = %+v, want it truncated, as the listing does not say where its unread entries are, with the exact facts of %+v", file, wholeFile)
	}
}

// TestFilesystemInventoryOfAnUnreadableFolderGivesLowerBounds lists, with
// the built-in swath, a tree holding a folder the process cannot open, and
// refreshes from that listing after a live refresh of the same tree. Both
// truncate the path that holds the folder with the same lower bound, the live walk for a refused folder (permission_denied), the listing
// for the one entry it could not read (io_error). The folder itself is
// published truncated with its own blocks, never complete and empty; a
// path below it is reached by neither. A sibling path holding no unread
// place is complete from both: the listing records where its unread entry
// lies.
func TestFilesystemInventoryOfAnUnreadableFolderGivesLowerBounds(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)

	for _, directory := range []string{"one/locked/deep", "two"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for file, size := range map[string]int{"one/x": 5_000, "one/locked/g": 3_000, "one/locked/deep/big": 9_000, "two/y": 12_000} {
		if err := os.WriteFile(filepath.Join(root, file), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{"one", "one/locked", "one/locked/deep", "two"}
	registerUnobserved(t, selected, id, paths)
	locked := filepath.Join(root, "one", "locked")
	var lockedBytes int64
	if runtime.GOOS == "windows" {
		lockedBytes = spaceOnDisk(t, locked)
		testtemp.UnreadableTree(t, locked, filepath.Join(locked, "deep"))
	} else {
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		lockedBytes = spaceOnDisk(t, locked)
	}

	allowTruncated := storage.PathRefreshRequest{RequireFull: new(false)}
	live := allowTruncated
	live.Source = new(storage.EntrySourceLive)
	refreshPaths(ctx, t, selected, id, live, "one", "two")
	liveObservations := observationsOf(t, selected, id, paths)

	listInUse(t, selected, id)
	listed := allowTruncated
	listed.Source = new(storage.EntrySourceInventory)
	refreshPaths(ctx, t, selected, id, listed, "one", "two")
	listedObservations := observationsOf(t, selected, id, paths)

	unreadLive := exclusions{PermissionDenied: 1}
	unreadListed := exclusions{IOError: 1}
	for _, path := range []string{"one", "one/locked"} {
		assertObserved(t, "live "+path, liveObservations[path], observation.CoverageTruncated, unreadLive)
		assertObserved(t, "listed "+path, listedObservations[path], observation.CoverageTruncated, unreadListed)
		if asJSON(t, listedObservations[path].Stats) != asJSON(t, statsToListedPrecision(liveObservations[path].Stats)) {
			t.Errorf("%q stats from the listing = %+v, live = %+v", path, listedObservations[path].Stats, liveObservations[path].Stats)
		}
	}
	if stats := listedObservations["one/locked"].Stats; stats == nil || stats.Count != 0 || stats.Bytes != lockedBytes {
		t.Errorf("unreadable folder stats = %+v, want its own blocks alone", stats)
	}

	// The listing records where its unread entry lies, so the sibling read
	// from it is full, as the live read gives it.
	assertObserved(t, "live two", liveObservations["two"], observation.CoverageFull, exclusions{})
	assertObserved(t, "listed two", listedObservations["two"], observation.CoverageFull, exclusions{})
	if asJSON(t, listedObservations["two"].Stats) != asJSON(t, statsToListedPrecision(liveObservations["two"].Stats)) {
		t.Errorf("sibling stats from the listing = %+v, live = %+v", listedObservations["two"].Stats, liveObservations["two"].Stats)
	}

	for name, observation := range map[string]*storage.ObservationRecord{"live": liveObservations["one/locked/deep"], "listed": listedObservations["one/locked/deep"]} {
		if observation != nil {
			t.Errorf("%s path below the unreadable folder = %+v, want it not reached", name, observation)
		}
	}
}

// registerUnobserved registers paths on a Filesystem without a first
// observation, so that none gets figures on registration.
func registerUnobserved(t *testing.T, selected *v1Record, id extid.StorageID, paths []string) {
	t.Helper()

	for _, path := range paths {
		if _, err := selected.register(context.Background(), id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
}

// listInUse lists a Filesystem with the built-in swath as a new inventory
// and fails unless the listing completed and was put in use.
func listInUse(t *testing.T, selected *v1Record, id extid.StorageID) {
	t.Helper()

	if settled := selected.listInventory(t, id.String()); settled.Status != apiv1.InventoryStatusCompleted || !settled.InUse {
		t.Fatalf("settled inventory = %+v, want it completed and in use", settled)
	}
}

// observationsOf is observationOf for each of paths.
func observationsOf(t *testing.T, selected *v1Record, id extid.StorageID, paths []string) map[string]*storage.ObservationRecord {
	t.Helper()

	observations := map[string]*storage.ObservationRecord{}
	for _, path := range paths {
		observations[path] = observationOf(t, selected, id, path)
	}
	return observations
}

// assertObserved checks that a directory was observed with stats, coverage
// and exclusion counts.
func assertObserved(t *testing.T, name string, observation *storage.ObservationRecord, coverage observation.Coverage, want exclusions) {
	t.Helper()

	if observation == nil || observation.Stats == nil || observation.Coverage != coverage {
		t.Errorf("%s = %+v, want stats and %s", name, observation, coverage)
		return
	}
	if got := exclusionsOf(observation); got != want {
		t.Errorf("%s exclusions = %+v, want %+v", name, got, want)
	}
}

// asJSON is a published value as text, so two values with unexported or
// map fields compare whole.
func asJSON(t *testing.T, value any) string {
	t.Helper()

	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// TestFilesystemInventoryRefreshReportsNothingAbsent leaves a registered
// path the listing does not hold as it was: a file a live refresh observed
// keeps that observation, though the listing is newer, and the refresh
// counts it not reached.
func TestFilesystemInventoryRefreshReportsNothingAbsent(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	if err := os.WriteFile(filepath.Join(root, "only-in-the-tree"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	registerUnobserved(t, selected, id, []string{"only-in-the-tree"})
	refreshPaths(ctx, t, selected, id, from(storage.EntrySourceLive), "only-in-the-tree")

	location := refreshableDatasetAt(t, localFixture, root)
	finished := time.Now().Add(time.Minute).UTC()
	setSwathPublishedAt(t, location, finished)
	editManifest(t, location, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["listing_finished_at"] = finished.Format(time.RFC3339Nano)
	})
	if err := selected.importInUse(ctx, id.String(), location); err != nil {
		t.Fatal(err)
	}
	if source, _ := observationSource(t, selected, id, ""); source != storage.ObservationSourceInventory {
		t.Fatalf("root observation source = %q, want the newer inventory", source)
	}

	refreshed := refreshPaths(ctx, t, selected, id, from(storage.EntrySourceInventory), "only-in-the-tree")[0]
	if len(refreshed.Unchanged) != 1 || refreshed.Unchanged[0].Path != "only-in-the-tree" || refreshed.Unchanged[0].Reason != storage.UnchangedNotReached {
		t.Fatalf("refresh = %+v, want the path the listing lacks not reached", refreshed)
	}
	kept := observationOf(t, selected, id, "only-in-the-tree")
	if kept == nil || kept.Kind != observation.KindFile || kept.Source != storage.ObservationSourceLive {
		t.Fatalf("path the listing lacks = %+v, want its live observation of a file kept", kept)
	}
}

// TestOtherMachineFilesystemRefreshesFromItsInventory gives a Filesystem
// whose tree is on another machine figures from the inventory listed
// there: its preference is always the inventory, an import refreshes its
// registered paths, a registration gets figures, a plain refresh reads the
// inventory, and nothing reads the tree.
func TestOtherMachineFilesystemRefreshesFromItsInventory(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	db, err := sql.Open("sqlite", selected.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, id.Payload, "laptop")

	for _, request := range []storage.PathRefreshRequest{{}, from(storage.EntrySourceLive)} {
		if _, err := selected.backend.Refresher.RefreshPath(ctx, id, "", request); !hasCode(err, apierr.CodeOnOtherMachine) {
			t.Fatalf("refresh without an inventory = %v", err)
		}
	}
	imported, err := selected.importInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: refreshableDatasetAt(t, localFixture, root)})
	if err != nil || !imported.Inventory.InUse || imported.Inventory.Result == nil {
		t.Fatalf("import = (%+v, %v)", imported, err)
	}
	read, err := selected.getStorage(ctx, id.String())
	if err != nil || read.InventoryID == nil || *read.InventoryID != imported.Inventory.ID {
		t.Fatalf("inventory in use = (%v, %v), want %s", read.InventoryID, err, imported.Inventory.ID)
	}
	finished := imported.Inventory.Result.ListingFinishedAt.Time
	if source, observedAt := observationSource(t, selected, id, ""); source != storage.ObservationSourceInventory || observedAt == nil || !observedAt.Equal(finished) {
		t.Fatalf("root after the import = (%q, %v), want the inventory's figures", source, observedAt)
	}

	if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: "dir"}); err != nil {
		t.Fatal(err)
	}
	registered := observationOf(t, selected, id, "dir")
	if registered == nil || registered.Stats == nil || registered.Stats.Count != 2 || registered.Stats.Bytes != 2*4096 {
		t.Fatalf("registered path = %+v, want the two files the inventory lists under it", registered)
	}

	refreshed := refreshPaths(ctx, t, selected, id, storage.PathRefreshRequest{}, "dir")[0]
	if refreshed.Source != storage.EntrySourceInventory {
		t.Fatalf("plain refresh = %+v, want it read from the inventory", refreshed)
	}
	if plain := observationOf(t, selected, id, "dir"); plain == nil || plain.Stats == nil || plain.Stats.Count != 2 {
		t.Fatalf("dir after a plain refresh = %+v", plain)
	}
	if _, err := selected.backend.Refresher.RefreshPath(ctx, id, "dir", from(storage.EntrySourceLive)); !hasCode(err, apierr.CodeOnOtherMachine) {
		t.Fatalf("live refresh on another machine = %v", err)
	}
	if set, err := selected.updateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: wire.Of(imported.Inventory.ID)}); err != nil || set.InventoryID == nil || *set.InventoryID != imported.Inventory.ID {
		t.Fatalf("inventory on another machine = (%+v, %v)", set, err)
	}
}

// TestFilesystemInventoryRefreshKeepsNewerLiveFigures checks first observations
// from a seeded inventory and a live walk followed by an inventory refresh.
func TestFilesystemInventoryRefreshKeepsNewerLiveFigures(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	seedGroupInventory(t, selected.backend, id, refreshableDatasetAt(t, localFixture, root))
	read, err := selected.getStorage(ctx, id.String())
	if err != nil || read.InventoryID == nil {
		t.Fatalf("inventory in use = (%v, %v)", read.InventoryID, err)
	}
	if source, observedAt := observationSource(t, selected, id, ""); source != "" || observedAt != nil {
		t.Fatalf("root after seeding = (%q, %v), want no observation", source, observedAt)
	}
	if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: "empty"}); err != nil {
		t.Fatal(err)
	}
	if source, _ := observationSource(t, selected, id, "empty"); source != storage.ObservationSourceInventory {
		t.Fatalf("path registered with a seeded inventory has source %q, want the inventory's figures", source)
	}

	if _, err := selected.updateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: wire.Of(*read.InventoryID)}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"dir", "newer-than-the-listing"} {
		if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: path}); err != nil {
			t.Fatal(err)
		}
	}
	if registered := observationOf(t, selected, id, "dir"); registered == nil || registered.Stats == nil || registered.Stats.Count != 2 || registered.Source != storage.ObservationSourceInventory {
		t.Fatalf("path registered with an inventory in use = %+v", registered)
	}
	newer := observationOf(t, selected, id, "newer-than-the-listing")
	if newer == nil || newer.Source != storage.ObservationSourceLive || newer.Kind != observation.KindAbsent {
		t.Fatalf("path the listing lacks = %+v, want it read live and absent", newer)
	}

	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "only-in-the-tree"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	walked := refreshPaths(ctx, t, selected, id, storage.PathRefreshRequest{}, "dir")[0]
	if walked.Source != storage.EntrySourceLive {
		t.Fatalf("plain refresh = %+v, want a live walk of the tree", walked)
	}

	refreshPaths(ctx, t, selected, id, from(storage.EntrySourceInventory), "dir", "newer-than-the-listing")
	kept := observationOf(t, selected, id, "dir")
	if kept == nil || kept.Source != storage.ObservationSourceLive || kept.Stats == nil || kept.Stats.Count != 1 {
		t.Fatalf("dir after the inventory refresh = %+v, want the newer live observation kept", kept)
	}
	if source, _ := observationSource(t, selected, id, "newer-than-the-listing"); source != storage.ObservationSourceLive {
		t.Fatalf("path the listing lacks has source %q, want its live observation kept", source)
	}
}
