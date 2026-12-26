// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// prefixOf is a full observation of a key prefix of count objects of 10
// bytes.
func prefixOf(count int64) storage.ObservationRecord {
	size := count * 10
	return storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: count, Bytes: size, SizeBytes: &size}}
}

// observing is publication with the read of its listing, which ended at
// listed, finding a prefix of one object at each of its paths.
func (record figuresRecord) observing(publication storage.FiguresPublication) storage.FiguresPublication {
	publication.Read = storage.PathRead{
		StorageID: record.id, Source: storage.ObservationSourceInventory, InventoryID: &publication.InventoryID, Run: publication.ManifestSHA256,
		BeganAt: record.listed, EndedAt: record.listed,
		Captured: map[string]bool{}, Found: map[string]storage.ObservationRecord{},
	}
	for path := range publication.Figures.Paths {
		publication.Read.Captured[path] = true
		publication.Read.Found[path] = prefixOf(1)
	}
	return publication
}

// A version that replaced the folder of an automatic registration, read as
// a folder that is not registered, leaves the registration's observation as
// it was, naming the version replaced, and counts it nowhere in its answer.
// The registration stays automatic. The path under it takes the live read,
// the root the new version, and x/ is carried to it. The stored totals of
// the folder are the new version's where the version counted them, and are
// cleared where it did not.
func TestAVersionOfAnAutomaticRegistrationsFolderKeepsItsObservation(t *testing.T) {
	for _, counted := range []bool{true, false} {
		name := "stored totals cleared"
		if counted {
			name = "stored totals counted"
		}
		t.Run(name, func(t *testing.T) {
			record := newFiguresRecord(t)
			record.register(t, "y/m/")
			publication := record.observing(record.automaticPublication(t, []string{"y/"}, nil))
			if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
				t.Fatal(err)
			}
			paths := []string{"", "a/", "x/", "y/", "y/m/"}
			before := figureVersions(t, record.store, record.id, paths...)

			update := record.version(firstManifest, secondManifest, true)
			update.Read.Path, update.Read.UnregisteredTarget = "y/", true
			update.Read.Captured = map[string]bool{"y/m/": true}
			update.Read.Found = map[string]storage.ObservationRecord{"y/": prefixOf(5), "y/m/": prefixOf(3)}
			update.Ancestors = []storage.AncestorObservation{{Path: "", Record: prefixOf(9)}}
			update.Subtree = prefixOf(5).Stats
			if counted {
				old := publication.Figures.Paths["y/"].Own
				grown := func(objects int64) usage.OwnFigures {
					figures := old
					figures.Measure = usage.Measure{Objects: objects, Bytes: 10 * objects}
					class := old.Classes[0]
					class.Measure, class.Billable = figures.Measure, figures.Bytes
					figures.Classes = []usage.OwnClass{class}
					return figures
				}
				update.Figures = &storage.VersionFigures{
					Prefix: "y/", InventoryID: record.inventory, ManifestSHA256: secondManifest, Coverage: storage.InventoryCoverageFull,
					Old: map[string]usage.OwnFigures{"y/": old, "y/m/": old},
					Own: map[string]usage.OwnFigures{"y/": grown(2), "y/m/": grown(3)},
				}
			}
			result, err := record.store.PublishInventoryVersion(t.Context(), record.id, update)
			if err != nil {
				t.Fatal(err)
			}
			if result.UpdatedCount != 1 || result.UnchangedCount != 0 || len(result.Unchanged) != 0 || !reflect.DeepEqual(result.Subtree, update.Subtree) {
				t.Errorf("result = %+v, want y/m/ alone updated and the folder's figures", result)
			}

			want := map[string]string{
				"":     "inventory 2 files=9 at 09:00:00",
				"a/":   "inventory 2 files=1 at 08:00:00",
				"x/":   "inventory 2 files=1 at 08:00:00",
				"y/":   "inventory 1 files=1 at 08:00:00",
				"y/m/": "live 2 files=3 at 09:00:00",
			}
			if got := figureVersions(t, record.store, record.id, paths...); !maps.Equal(got, want) || got["y/"] != before["y/"] {
				t.Errorf("observations = %q, want %q (before: %q)", got, want, before)
			}
			row, err := record.store.GetRegisteredPath(t.Context(), record.id.Owner(), "y/")
			if err != nil || row.RegistrationMethod != storage.RegisteredByObjectCount {
				t.Errorf("y/ = (%+v, %v), want it registered automatically still", row, err)
			}

			own := []string{"a/ 1 10 1", "a/b/ 1 10 1", "a/b/c/ 1 10 1", "x/ 1 10 1"}
			if counted {
				own = append([]string{" 1 10 1"}, append(own, "y/ 2 20 1", "y/m/ 3 30 1")...)
			}
			wantLines(t, "own totals", record.ownTotals(t), own)
			if source := record.source(t); source.Complete != counted {
				t.Errorf("figures complete %t, want %t", source.Complete, counted)
			}
		})
	}
}

// A path registered in the folder holding the path refreshed, after a
// version that replaced that folder's keys was prepared, does not refuse
// the version: the path keeps the observation it has, naming the version
// replaced, or none, and is not in the answer, while a path outside the
// folder is carried to the new version.
func TestAVersionOfTheFolderHoldingItsPathKeepsAPathRegisteredBesideIt(t *testing.T) {
	record := newVersionRecord(t)
	seedFigure(t, record.store, record.id, "x", observation.KindDirectory, 5, record.inventory, firstManifest, false, record.listed)
	update := record.update(firstManifest, secondManifest, 3)
	size := int64(7)
	update.ReplacedHolder = true
	update.Read.Found = map[string]storage.ObservationRecord{"a/b": {Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: size, SizeBytes: &size, AllocatedBytes: &size}}}

	seedFigure(t, record.store, record.id, "a/beside", observation.KindDirectory, 6, record.inventory, firstManifest, false, record.listed)
	registerTestPath(t, record.store, record.id, "a/new", storage.RegisterPathInput{}, record.listed)

	result, err := record.store.PublishInventoryVersion(t.Context(), record.id, update)
	if err != nil {
		t.Fatal(err)
	}
	if result.UpdatedCount != 2 || result.UnchangedCount != 0 {
		t.Errorf("result = %+v, want a/b and a/b/c updated and no other path named", result)
	}
	want := map[string]string{
		"":         "inventory 2 files=13 at 09:00:00",
		"a":        "inventory 2 files=4 at 09:00:00",
		"a/b":      "live 2 files=0 at 09:00:00",
		"a/b/c":    "live 2 files=0 at 09:00:00",
		"a/beside": "inventory 1 files=6 at 08:00:00",
		"x":        "inventory 2 files=5 at 08:00:00",
	}
	if got := figureVersions(t, record.store, record.id, "", "a", "a/b", "a/b/c", "a/beside", "x"); !maps.Equal(got, want) {
		t.Errorf("observations = %q, want %q", got, want)
	}
	if row, err := record.store.GetRegisteredPath(t.Context(), record.id.Owner(), "a/new"); err != nil || row.Observation != nil {
		t.Errorf("a/new = (%+v, %v), want it unobserved", row.Observation, err)
	}
}

// A refresh settles the automatic registrations under its path as it does
// any other and counts them nowhere in its answer: one it found gets the
// observation, and one it did not reach, or whose observation ended later,
// keeps what it has.
func TestARefreshWritesOrKeepsAutomaticRegistrationsUncounted(t *testing.T) {
	record := newFiguresRecord(t)
	automatic := []string{"a/found/", "a/later/", "a/unreached/"}
	if _, err := record.store.PublishFigures(t.Context(), record.observing(record.automaticPublication(t, automatic, nil))); err != nil {
		t.Fatal(err)
	}
	walked := record.listed.Add(time.Hour)
	later := prefixOf(7)
	later.ObservedAt, later.Source = walked.Add(time.Hour), storage.ObservationSourceLive
	// Directly targeting an automatic registration as a registered path is
	// refused with ErrPathRecordNotFound.
	if _, err := record.store.PublishPathRefresh(t.Context(), record.id, observationRead(record.id, "a/later/", later)); !errors.Is(err, storage.ErrPathRecordNotFound) {
		t.Fatalf("PublishPathRefresh targeting automatic path = %v, want ErrPathRecordNotFound", err)
	}
	// Seed the later observation on a/later/ through a refresh of its manual
	// parent a/ that speaks only for a/later/.
	seedLater := storage.PathRead{
		StorageID: record.id, Path: "a/", Source: storage.ObservationSourceLive, BeganAt: later.ObservedAt, EndedAt: later.ObservedAt, LeftOut: true,
		Captured: map[string]bool{"a/": true, "a/later/": true},
		Found:    map[string]storage.ObservationRecord{"a/later/": later},
	}
	if _, err := record.store.PublishPathRefresh(t.Context(), record.id, seedLater); err != nil {
		t.Fatal(err)
	}

	result, err := record.store.PublishPathRefresh(t.Context(), record.id, storage.PathRead{
		StorageID: record.id, Path: "a/", Source: storage.ObservationSourceLive, BeganAt: walked, EndedAt: walked, LeftOut: true,
		Captured: map[string]bool{"a/": true, "a/b/": true, "a/b/c/": true, "a/found/": true, "a/later/": true, "a/unreached/": true},
		Found:    map[string]storage.ObservationRecord{"a/": prefixOf(4), "a/found/": prefixOf(2), "a/later/": prefixOf(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	kept := []storage.UnchangedPath{{Path: "a/b/", Reason: storage.UnchangedNotReached}, {Path: "a/b/c/", Reason: storage.UnchangedNotReached}}
	if result.UpdatedCount != 1 || result.UnchangedCount != 2 || !reflect.DeepEqual(result.Unchanged, kept) {
		t.Errorf("result = %+v, want a/ updated and %+v unchanged, no automatic registration among them", result, kept)
	}
	want := map[string]string{
		"a/":           "live no version files=4 at 09:00:00",
		"a/b/":         "inventory 1 files=1 at 08:00:00",
		"a/found/":     "live no version files=2 at 09:00:00",
		"a/later/":     "live no version files=7 at 10:00:00",
		"a/unreached/": "inventory 1 files=1 at 08:00:00",
	}
	if got := figureVersions(t, record.store, record.id, "a/", "a/b/", "a/found/", "a/later/", "a/unreached/"); !maps.Equal(got, want) {
		t.Errorf("observations = %q, want %q", got, want)
	}
}
