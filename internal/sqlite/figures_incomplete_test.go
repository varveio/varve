// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// atAnotherMinimum is publication with the own object of path counted at a
// minimum of 128 bytes, which no other path's class has, as after a change
// of the Bucket's price list.
func atAnotherMinimum(publication storage.FiguresPublication, path string) storage.FiguresPublication {
	figures := publication.Figures.Paths[path]
	class := figures.Own.Classes[0]
	class.Billable, class.AtMinimum, class.Minimum = 128, 1, 128
	figures.Own.Classes = []usage.OwnClass{class}
	publication.Figures.Paths[path] = figures
	return publication
}

// ownTotals is the own objects, bytes and objects at the newest time of
// each path that has own totals, complete or not.
func (record figuresRecord) ownTotals(t *testing.T) []string {
	t.Helper()
	return queryLines(t, record.store.db, "SELECT path || ' ' || own_file_count || ' ' || own_size_bytes || ' ' || own_newest_files FROM paths WHERE own_coverage IS NOT NULL ORDER BY path")
}

func (record figuresRecord) registered(t *testing.T) []string {
	t.Helper()
	return queryLines(t, record.store.db, "SELECT path FROM paths ORDER BY path")
}

func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

// wantUnanswered checks that readers take the stored totals as absent: not
// complete, with no own totals, no holder to register a path under, and no
// source to keep them exact against.
func wantUnanswered(t *testing.T, record figuresRecord) {
	t.Helper()
	figures, err := record.store.StoredFigures(t.Context(), record.id, "", false)
	if err != nil || figures.Complete || figures.Own != nil {
		t.Errorf("StoredFigures = complete %t, own %v, %v; want them not complete, with none", figures.Complete, figures.Own, err)
	}
	if holder, _, _, found, err := record.store.HolderFigures(t.Context(), record.id, "a/b/z/"); err != nil || found {
		t.Errorf("HolderFigures = (%q, %t, %v), want none", holder, found, err)
	}
	if record.source(t).Complete {
		t.Error("FiguresSource is complete, want it not")
	}
}

// Unregistering a path whose storage class the path above counted at
// another minimum removes it with its own totals, which no path takes: the
// path above keeps its own as they were, and the storage's figures are no
// longer complete, until a count.
func TestUnregisteringAPathCountedAtAnotherMinimumLeavesFiguresIncomplete(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), atAnotherMinimum(record.publication(record.source(t)), "x/")); err != nil {
		t.Fatal(err)
	}
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)

	state, err := record.store.UnregisterPath(t.Context(), storage.NamedStorage{ID: record.id}, "x/", false, func(storage.MetadataState) error { return nil })
	if err != nil || state.Registration == nil || state.Registration.Path != "x/" {
		t.Fatalf("UnregisterPath(x/) = (%+v, %v), want the state it had", state.Registration, err)
	}
	kept := []string{"", "a/", "a/b/", "a/b/c/"}
	wantLines(t, "registered paths", record.registered(t), kept)
	wantStored(t, record, kept, kept, kept, false)
	wantLines(t, "own totals", record.ownTotals(t), []string{" 1 10 1", "a/ 1 10 1", "a/b/ 1 10 1", "a/b/c/ 1 10 1"})
	wantUnanswered(t, record)

	record.publish(t)
	wantStored(t, record, kept, kept, kept, true)
}

// Unregistering a path while the figures are not complete, after an
// unregistration that could not keep them or a version that cleared those
// of a folder, removes the path and gives its own totals to no path: every
// other path keeps what it has, and the figures stay not complete.
func TestUnregisteringWhileFiguresAreIncompleteGivesNothingAbove(t *testing.T) {
	for _, test := range []struct {
		name       string
		incomplete func(t *testing.T, record figuresRecord)
		path       string
		registered []string
		own        []string
	}{
		{
			name: "after an unregistration that could not keep them",
			incomplete: func(t *testing.T, record figuresRecord) {
				if _, err := record.store.PublishFigures(t.Context(), atAnotherMinimum(record.publication(record.source(t)), "x/")); err != nil {
					t.Fatal(err)
				}
				unregister(t, record, "x/")
			},
			path:       "a/b/c/",
			registered: []string{"", "a/", "a/b/"},
			own:        []string{" 1 10 1", "a/ 1 10 1", "a/b/ 1 10 1"},
		},
		{
			name: "after a version that cleared a folder's",
			incomplete: func(t *testing.T, record figuresRecord) {
				record.register(t, "x/y/")
				record.publish(t)
				if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, record.version(firstManifest, secondManifest, true)); err != nil {
					t.Fatal(err)
				}
			},
			path:       "x/y/",
			registered: []string{"", "a/", "a/b/", "a/b/c/", "x/"},
			own:        []string{"x/ 1 10 1"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newFiguresRecord(t)
			test.incomplete(t, record)
			wantUnanswered(t, record)

			unregister(t, record, test.path)
			wantLines(t, "registered paths", record.registered(t), test.registered)
			wantLines(t, "own totals", record.ownTotals(t), test.own)
			wantUnanswered(t, record)

			record.publish(t)
			wantStored(t, record, test.registered, test.registered, test.registered, true)
		})
	}
}

// relinkX moves x/ and x/y/ to b/ and b/y/ and checks the answer: both
// registered by hand at their targets, with no observation.
func (record figuresRecord) relinkX(t *testing.T) {
	t.Helper()
	moves := []storage.RelinkMove{{From: "x/", To: "b/"}, {From: "x/y/", To: "b/y/"}}
	moved, err := record.store.RelinkPath(t.Context(), storage.NamedStorage{ID: record.id}, moves, record.listed, func([]storage.RelinkSource) error { return nil })
	if err != nil || len(moved) != len(moves) {
		t.Fatalf("RelinkPath = (%+v, %v), want both paths moved", moved, err)
	}
	for index, move := range moves {
		registration := moved[index].State.Registration
		if moved[index].From != move.From || registration == nil || registration.Path != move.To || registration.RegistrationMethod != storage.RegisteredManually || registration.Observation != nil {
			t.Errorf("move %d = %+v, registration %+v; want %s registered by hand at %s, unobserved", index, moved[index], registration, move.From, move.To)
		}
	}
}

// A relink one of whose paths was counted at another minimum than the path
// above moves every path and leaves the figures not complete: the root
// keeps the object of b/c/, an automatic registration dropped before, and
// takes neither that of x/, which cannot be added to its own, nor that of
// x/y/, moved after it.
func TestRelinkingAPathCountedAtAnotherMinimumLeavesFiguresIncomplete(t *testing.T) {
	record := newFiguresRecord(t)
	record.register(t, "x/y/")
	if _, err := record.store.PublishFigures(t.Context(), atAnotherMinimum(record.automaticPublication(t, []string{"b/c/"}, nil), "x/")); err != nil {
		t.Fatal(err)
	}

	record.relinkX(t)
	registered := []string{"", "a/", "a/b/", "a/b/c/", "b/", "b/y/"}
	wantLines(t, "registered paths", record.registered(t), registered)
	wantLines(t, "own totals", record.ownTotals(t), []string{" 2 20 2", "a/ 1 10 1", "a/b/ 1 10 1", "a/b/c/ 1 10 1"})
	wantUnanswered(t, record)

	record.publish(t)
	wantStored(t, record, registered, registered, registered, true)
}

// A relink while the figures are not complete moves its paths and gives
// their own totals to no path: every other path keeps what it has.
func TestRelinkingWhileFiguresAreIncompleteGivesNothingAbove(t *testing.T) {
	record := newFiguresRecord(t)
	record.register(t, "x/y/")
	record.register(t, "w/")
	if _, err := record.store.PublishFigures(t.Context(), atAnotherMinimum(record.automaticPublication(t, []string{"b/c/"}, nil), "w/")); err != nil {
		t.Fatal(err)
	}
	unregister(t, record, "w/")
	wantUnanswered(t, record)

	record.relinkX(t)
	registered := []string{"", "a/", "a/b/", "a/b/c/", "b/", "b/y/"}
	wantLines(t, "registered paths", record.registered(t), registered)
	wantLines(t, "own totals", record.ownTotals(t), []string{" 1 10 1", "a/ 1 10 1", "a/b/ 1 10 1", "a/b/c/ 1 10 1"})
	wantUnanswered(t, record)

	record.publish(t)
	wantStored(t, record, registered, registered, registered, true)
}

// A relink refused for a path registered by hand under its target keeps
// the automatic registrations under the path and under the target, which
// it had dropped, with their own totals, and the figures complete.
func TestARelinkOntoARegisteredPathKeepsTheAutomaticRegistrations(t *testing.T) {
	record := newFiguresRecord(t)
	record.register(t, "b/m/")
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"b/c/", "x/in/"}, nil)); err != nil {
		t.Fatal(err)
	}
	rows := versionRecord{store: record.store}
	before, own, source := rows.state(t), record.ownTotals(t), record.source(t)

	moved, err := record.store.RelinkPath(t.Context(), storage.NamedStorage{ID: record.id}, []storage.RelinkMove{{From: "x/", To: "b/"}}, record.listed, func([]storage.RelinkSource) error { return nil })
	var registered *storage.PathAlreadyRegisteredError
	if moved != nil || !errors.As(err, &registered) || registered.Path != "b/m/" || registered.ToPath != "b/" {
		t.Fatalf("RelinkPath = (%+v, %v), want b/m/ registered under b/", moved, err)
	}
	if after := rows.state(t); after != before {
		t.Errorf("record after a refused relink:\n%s\nwant as before:\n%s", after, before)
	}
	paths := []string{"", "a/", "a/b/", "a/b/c/", "b/c/", "b/m/", "x/", "x/in/"}
	wantStored(t, record, paths, paths, paths, true)
	wantLines(t, "own totals", record.ownTotals(t), own)
	if after := record.source(t); !reflect.DeepEqual(after, source) || len(after.Automatic) != 2 {
		t.Errorf("source after a refused relink = %+v, want as before, %+v", after, source)
	}
}
