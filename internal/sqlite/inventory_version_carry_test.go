// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

var olderManifest = strings.Repeat("0", 64)

// seedFigure registers path in id and gives it a figure of count files,
// observed at observedAt, that names inventory at manifest: read from the
// inventory, or, when written, a live figure a refresh wrote into it. An
// empty manifest gives a live figure that names no version.
func seedFigure(t *testing.T, store *Store, id extid.StorageID, path string, kind reconcile.Kind, count int64, inventory extid.Payload, manifest string, written bool, observedAt time.Time) {
	t.Helper()
	ctx := t.Context()
	registerTestPath(t, store, id, path, storage.RegisterPathInput{}, observedAt.Add(-time.Hour))

	size := count * 10
	observation := storage.ObservationRecord{Kind: kind, Coverage: reconcile.CoverageFull, ObservedAt: observedAt, Source: storage.ObservationSourceLive}
	if kind == reconcile.KindObject || kind == reconcile.KindFile {
		observation.Exact = &storage.ExactRecord{SizeBytes: &size}
	} else {
		observation.Stats = &storage.StatsRecord{Count: count, Bytes: size, SizeBytes: &size}
	}
	read := observationRead(id, path, observation)
	switch {
	case manifest == "":
	case written:
		read.WrittenInto = &storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: manifest}
	default:
		read.Source, read.InventoryID, read.Run = storage.ObservationSourceInventory, &inventory, manifest
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := writePathRefresh(ctx, sqlcgen.New(tx), id, read); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// figureVersions is, for each registered path of id, the manifest its
// figure names and how, with its files and when it was observed.
func figureVersions(t *testing.T, store *Store, id extid.StorageID, paths ...string) map[string]string {
	t.Helper()
	versions := make(map[string]string, len(paths))
	for _, path := range paths {
		row, err := store.GetRegisteredPath(t.Context(), id.Owner(), path)
		if err != nil || row.Observation == nil {
			t.Fatalf("%q = (%+v, %v)", path, row, err)
		}
		observation := row.Observation

		named := "no version"
		if version, ok := observation.FromVersion(); ok {
			named = version.ManifestSHA256[:1]
		}
		var files int64
		if observation.Stats != nil {
			files = observation.Stats.Count
		}
		versions[path] = fmt.Sprintf("%s %s files=%d at %s", observation.Source, named, files, observation.ObservedAt.UTC().Format(time.TimeOnly))
	}
	return versions
}

// TestPublishInventoryVersionCarriesUnaffectedFiguresForward: a version
// that replaced a/b names itself on the figures of the replaced version
// that hold none of its keys, read from the inventory or written into it,
// and changes nothing else of them. A path under a/b or above it that the
// publication left as it was keeps the version it named, as does a figure
// of another version or of none.
func TestPublishInventoryVersionCarriesUnaffectedFiguresForward(t *testing.T) {
	record := newVersionRecord(t)
	store, id, inventory := record.store, record.id, record.inventory
	seen, later := record.listed, record.walked.Add(time.Hour)

	seedFigure(t, store, id, "x", reconcile.KindDirectory, 5, inventory, firstManifest, false, seen)
	seedFigure(t, store, id, "x/y", reconcile.KindDirectory, 2, inventory, firstManifest, true, seen)
	seedFigure(t, store, id, "a/bb", reconcile.KindDirectory, 6, inventory, firstManifest, false, seen)
	seedFigure(t, store, id, "a/b.txt", reconcile.KindFile, 0, inventory, firstManifest, false, seen)
	seedFigure(t, store, id, "old", reconcile.KindDirectory, 7, inventory, olderManifest, false, seen)
	seedFigure(t, store, id, "live", reconcile.KindDirectory, 8, inventory, "", false, seen)
	seedFigure(t, store, id, "other", reconcile.KindDirectory, 9, extid.Payload{0xee}, firstManifest, false, seen)
	// Under the replaced path, registered at the read's beginning so it is
	// kept (registered_later), and above it, prepared as unchanged so the
	// publication leaves it as it is even under rule 2.
	seedFigure(t, store, id, "a/b/kept", reconcile.KindDirectory, 1, inventory, firstManifest, true, later)
	seedFigure(t, store, id, "a", reconcile.KindDirectory, 4, inventory, firstManifest, false, later)

	paths := []string{"x", "x/y", "a/bb", "a/b.txt", "old", "live", "other", "a/b/kept", "a", "a/b", ""}
	before := figureVersions(t, store, id, paths[:9]...)
	update := record.update(firstManifest, secondManifest, 3)
	update.Read.Captured["a/b/kept"] = true
	update.Ancestors[0].Unchanged = true
	if _, err := store.PublishInventoryVersion(t.Context(), id, update); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"x":        "inventory 2 files=5 at 08:00:00",
		"x/y":      "live 2 files=2 at 08:00:00",
		"a/bb":     "inventory 2 files=6 at 08:00:00",
		"a/b.txt":  "inventory 2 files=0 at 08:00:00",
		"old":      before["old"],
		"live":     before["live"],
		"other":    before["other"],
		"a/b/kept": before["a/b/kept"],
		"a":        before["a"],
		"a/b":      "live 2 files=3 at 09:00:00",
		"":         "inventory 2 files=13 at 09:00:00",
	}
	for path, got := range figureVersions(t, store, id, paths...) {
		if got != want[path] {
			t.Errorf("%q = %s, want %s (before: %s)", path, got, want[path], before[path])
		}
	}
	for _, path := range []string{"old", "live", "other", "a/b/kept", "a"} {
		if strings.Contains(want[path], " 2 files") {
			t.Fatalf("%q was seeded at the new version: %s", path, want[path])
		}
	}
}

// TestPublishInventoryVersionCarriesNothingToAVersionThatReadsOtherwise:
// a version that does not read other paths as the replaced one did leaves
// every figure outside its range naming the version it named.
func TestPublishInventoryVersionCarriesNothingToAVersionThatReadsOtherwise(t *testing.T) {
	record := newVersionRecord(t)
	seedFigure(t, record.store, record.id, "x", reconcile.KindDirectory, 5, record.inventory, firstManifest, false, record.listed)
	before := figureVersions(t, record.store, record.id, "x")

	update := record.update(firstManifest, secondManifest, 3)
	update.KeepsOthers = false
	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, update); err != nil {
		t.Fatal(err)
	}
	if after := figureVersions(t, record.store, record.id, "x"); after["x"] != before["x"] {
		t.Fatalf("x = %s, want it left as %s", after["x"], before["x"])
	}
}

// TestPublishInventoryVersionCarryFollowsABucketsKeys: a version that
// replaced the keys under p/ is named on the object p, on the prefixes
// pp/ and p-old/ and on q/, which hold none of them, and not on p/, on
// what is under it, or on the root above it, both on the first carrying
// hop (lineage == replaced) and on a later carrying hop (lineage != replaced).
func TestPublishInventoryVersionCarryFollowsABucketsKeys(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	seen := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	id := createProvenanceBucket(t, store, seen)
	inventory := extid.Payload{0xa1}
	putExternalInUse(t, store, id, inventory, firstManifest, seen)

	kinds := map[string]reconcile.Kind{
		"":       reconcile.KindPrefix,
		"p":      reconcile.KindObject,
		"p/":     reconcile.KindPrefix,
		"p/q/":   reconcile.KindPrefix,
		"p/q/o":  reconcile.KindObject,
		"pp/":    reconcile.KindPrefix,
		"p-old/": reconcile.KindPrefix,
		"q/":     reconcile.KindPrefix,
	}
	var paths []string
	for path, kind := range kinds {
		paths = append(paths, path)
		if path == "" {
			publishObservation(t, store, id, "", storage.ObservationRecord{Kind: kind, Coverage: reconcile.CoverageFull, Stats: &storage.StatsRecord{Count: 3, SizeBytes: new(int64(30))}, ObservedAt: seen, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: firstManifest})
			continue
		}
		seedFigure(t, store, id, path, kind, 3, inventory, firstManifest, path == "q/", seen)
	}

	walked := seen.Add(time.Hour)
	// Hop 1: replace p/, leaving p/q/ and p/q/o and "" un-updated so their
	// figures must stay at firstManifest while p, pp/, p-old/, q/ carry to
	// secondManifest.
	hop1 := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: firstManifest},
		ManifestSHA256: secondManifest,
		PublishedAt:    walked,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(10)), TotalBytes: new(int64(100))},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: id,
			Path:      "p/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked,
			EndedAt:   walked,
			LeftOut:   true,
			Captured:  map[string]bool{"p/": true, "p/q/": true, "p/q/o": true},
			Found:     map[string]storage.ObservationRecord{},
		},
		Ancestors:   []storage.AncestorObservation{{Path: "", Unchanged: true}},
		KeepsOthers: true,
	}
	if _, err := store.PublishInventoryVersion(ctx, id, hop1); err != nil {
		t.Fatal(err)
	}

	carried := map[string]bool{"p": true, "pp/": true, "p-old/": true, "q/": true}
	for path, got := range figureVersions(t, store, id, paths...) {
		manifest := "1"
		if carried[path] {
			manifest = "2"
		}
		if !strings.Contains(got, " "+manifest+" files=") {
			t.Errorf("hop 1 %q = %s, want it to name manifest %s", path, got, manifest)
		}
	}

	// Hop 2: replace pp/ completely so lineage stays at secondManifest while
	// manifest advances to thirdManifest, then Hop 3 replaces p/ leaving p/q/
	// un-updated on a lineage != replaced hop.
	walked2 := walked.Add(time.Hour)
	hop2 := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: secondManifest},
		ManifestSHA256: thirdManifest,
		PublishedAt:    walked2,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(10)), TotalBytes: new(int64(100))},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: id,
			Path:      "p/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked2,
			EndedAt:   walked2,
			Captured:  map[string]bool{"p/": true, "p/q/": true, "p/q/o": true},
			Found: map[string]storage.ObservationRecord{
				"p/":    prefixOf(4),
				"p/q/":  prefixOf(2),
				"p/q/o": {Kind: reconcile.KindObject, Coverage: reconcile.CoverageFull, Exact: &storage.ExactRecord{Bytes: 10, SizeBytes: new(int64(10))}},
			},
		},
		Ancestors:   []storage.AncestorObservation{{Path: "", Record: prefixOf(10)}},
		KeepsOthers: true,
	}
	if _, err := store.PublishInventoryVersion(ctx, id, hop2); err != nil {
		t.Fatal(err)
	}

	fourthManifest := strings.Repeat("4", 64)
	walked3 := walked2.Add(time.Hour)
	hop3 := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: thirdManifest},
		ManifestSHA256: fourthManifest,
		PublishedAt:    walked3,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(10)), TotalBytes: new(int64(100))},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: id,
			Path:      "p/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked3,
			EndedAt:   walked3,
			LeftOut:   true,
			Captured:  map[string]bool{"p/": true, "p/q/": true, "p/q/o": true},
			Found:     map[string]storage.ObservationRecord{},
		},
		Ancestors:   []storage.AncestorObservation{{Path: "", Unchanged: true}},
		KeepsOthers: true,
	}
	if _, err := store.PublishInventoryVersion(ctx, id, hop3); err != nil {
		t.Fatal(err)
	}

	for path, got := range figureVersions(t, store, id, paths...) {
		manifest := "3"
		if carried[path] {
			manifest = "4"
		}
		if !strings.Contains(got, " "+manifest+" files=") {
			t.Errorf("hop 3 %q = %s, want it to name manifest %s", path, got, manifest)
		}
	}
	// Verify untouched outside rows still hold secondManifest (the lineage) on disk.
	for _, outside := range []string{"p", "pp/", "p-old/", "q/"} {
		var raw sql.NullString
		col := "observation_run"
		if outside == "q/" {
			col = "version_manifest_sha256"
		}
		if err := store.db.QueryRowContext(ctx, "SELECT "+col+" FROM paths WHERE path = ?", outside).Scan(&raw); err != nil {
			t.Fatalf("SELECT %s for %q: %v", col, outside, err)
		}
		if !raw.Valid || raw.String != secondManifest {
			t.Errorf("raw %s for %q = %+v, want lineage %s (untouched on disk)", col, outside, raw, secondManifest)
		}
	}
}
