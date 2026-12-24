// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// figuresFoldRules are the rules of giving an unregistered path's own
// totals to the nearest counted path above, where storage classes were
// counted at different minimums. analyzeInventory in the HTTP contract
// states them (*When stored totals are cleared*).
var figuresFoldRules = []rule{
	{"Unregister", testUnregisterAcrossMinimums, core},
	{"Relink", testRelinkAcrossMinimums, core},
}

// atMinimum is own(n) with its objects, of 10 bytes, counted at a class
// minimum of 128 bytes: each is billed at it.
func atMinimum(n int) usage.OwnFigures {
	figures := own(n)
	class := &figures.Classes[0]
	class.Minimum, class.Billable, class.AtMinimum = 128, int64(128*n), int64(n)
	return figures
}

// countAtMinimum gives each of paths in publication its own totals at a
// class minimum of 128 bytes (atMinimum).
func countAtMinimum(publication storage.FiguresPublication, paths []string) {
	for _, path := range paths {
		figures := publication.Figures.Paths[path]
		figures.Own = atMinimum(int(figures.Own.Objects))
		publication.Figures.Paths[path] = figures
	}
}

// wantNoTotals fails the test unless lake's figures are not complete, for
// every read of them: no own totals are read, and no path is a holder.
func (f figuresRecord) wantNoTotals(when string) {
	f.t.Helper()
	stored, source := f.stored("", false), f.source()
	if stored.Complete || len(stored.Own) != 0 || source.Complete {
		f.t.Errorf("%s: StoredFigures = %s, FiguresSource complete %t; want not complete, with no own totals", when, format(stored), source.Complete)
	}
	if holder, _, _, found, err := f.store.HolderFigures(f.ctx(), f.lake, "a/b/d/"); found || err != nil {
		f.t.Errorf("%s: HolderFigures = (%q, %t, %v), want none", when, holder, found, err)
	}
}

// wantNotComplete fails the test unless lake's figures are not complete,
// for every read of them, and stay so when a path is registered. The root
// keeps its profile, and a count of the paths registered completes them.
func (f figuresRecord) wantNotComplete() {
	f.t.Helper()
	check := func(when string) {
		f.t.Helper()
		f.wantNoTotals(when)
		wantSame(f.t, when+": profiles of the root", f.stored("", false).Profiles, map[string]usage.Profile{"": profile(1)})
	}
	check("after the fold")
	f.register(f.lake, "y/", storage.RegisterPathInput{}, at(8))
	check("after a registration")
	f.publish()
	if !f.source().Complete {
		f.t.Errorf("FiguresSource after a count is not complete")
	}
}

// testUnregisterAcrossMinimums unregisters a path with a class counted at
// another minimum than the rest. Where the nearest counted path above
// counted that class, the figures are no longer complete. Where only a
// farther one did, the nearest takes the class as it was counted.
func testUnregisterAcrossMinimums(t *testing.T, s *suite) {
	for _, test := range []struct {
		name, path string
		// own is what the storage's paths then own, nil for figures not
		// complete.
		own map[string]usage.OwnFigures
	}{
		{name: "NearestCountsTheClass", path: "n/m/"},
		{name: "FartherCountsTheClass", path: "a/b/c/", own: map[string]usage.OwnFigures{
			"":     own(1),
			"a/":   own(2),
			"a/b/": {Measure: usage.Measure{Objects: 7, Bytes: 70}, Newest: new(at(4)), NewestFiles: 1, Classes: []usage.OwnClass{atMinimum(4).Classes[0], own(3).Classes[0]}},
			"n/m/": own(5),
			"x/":   own(6),
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFiguresRecord(t, s)
			source := f.source()
			publication := f.publication(source, source.Paths)
			countAtMinimum(publication, []string{test.path})
			if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
				t.Fatalf("PublishFigures = %v", err)
			}

			f.unregister(f.lake, test.path)
			if got := f.registered(f.lake, test.path); len(got) != 0 {
				t.Errorf("registered after UnregisterPath = %q, want it gone", got)
			}
			if test.own == nil {
				f.wantNotComplete()
				return
			}
			stored := f.stored("", false)
			if !stored.Complete {
				t.Errorf("StoredFigures after the unregistration is not complete")
			}
			wantSame(t, "own totals", stored.Own, test.own)
		})
	}
}

// testRelinkAcrossMinimums relinks x/, with registrations nested in it, to
// a/z/, which holds an automatic one. Every registration the relink
// removes gives its own totals to the nearest counted path above that
// stays: a/ takes a/z/q/'s, and the root the rest. The figures stay
// complete unless a class meets itself at another minimum there.
func testRelinkAcrossMinimums(t *testing.T, s *suite) {
	automatic := []string{"a/z/q/", "x/in/", "x/m/k/"}
	for _, test := range []struct {
		name string
		// minimum are the paths counted at a class minimum of 128 bytes.
		minimum  []string
		complete bool
	}{
		{name: "OneMinimumAtEachHolder", minimum: []string{"x/", "x/m/k/"}, complete: true},
		{name: "MovedAgainstTheHolder", minimum: []string{"x/m/"}},
		{name: "DroppedAgainstTheHolder", minimum: []string{"x/in/"}},
		{name: "DroppedAgainstTheMoved", minimum: []string{"x/m/k/"}},
		{name: "DroppedUnderTheTarget", minimum: []string{"a/z/q/"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFiguresRecord(t, s)
			f.register(f.lake, "x/m/", storage.RegisterPathInput{}, at(3))
			// own(1) to own(10) are those of "", a/, a/b/, a/b/c/, n/m/, x/,
			// x/m/, a/z/q/, x/in/ and x/m/k/.
			publication := f.automatically(f.source(), automatic, nil)
			countAtMinimum(publication, test.minimum)
			if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
				t.Fatalf("PublishFigures = %v", err)
			}

			moves := []storage.RelinkMove{{From: "x/", To: "a/z/"}, {From: "x/m/", To: "a/z/m/"}}
			if _, err := f.store.RelinkPath(f.ctx(), storage.NamedStorage{ID: f.lake}, moves, at(7), func([]storage.RelinkSource) error { return nil }); err != nil {
				t.Fatalf("RelinkPath = %v", err)
			}
			if got := f.registered(f.lake, "a/z/", "a/z/m/", "a/z/q/", "x/", "x/in/", "x/m/", "x/m/k/"); !same(got, []string{"a/z/", "a/z/m/"}) {
				t.Errorf("registered after RelinkPath = %q, want the targets alone", got)
			}
			if !test.complete {
				f.wantNotComplete()
				return
			}

			// The root has 1+6+7+9+10 objects: 1+7+9 STANDARD, and 6+10
			// GLACIER at the minimum. a/ has 2+8, all GLACIER.
			ofA := own(10)
			ofA.Newest = new(at(8))
			stored := f.stored("", false)
			if !stored.Complete {
				t.Errorf("StoredFigures after the relink is not complete")
			}
			// The order of a path's classes is no part of this rule.
			slices.SortFunc(stored.Own[""].Classes, func(left, right usage.OwnClass) int { return strings.Compare(left.Label, right.Label) })
			wantSame(t, "own totals", stored.Own, map[string]usage.OwnFigures{
				"":       {Measure: usage.Measure{Objects: 33, Bytes: 330}, Newest: new(at(10)), NewestFiles: 1, Classes: []usage.OwnClass{atMinimum(16).Classes[0], own(17).Classes[0]}},
				"a/":     ofA,
				"a/b/":   own(3),
				"a/b/c/": own(4),
				"n/m/":   own(5),
			})
			wantSame(t, "FiguresSource uncounted", f.source().Uncounted, map[string]bool{"a/z/": true, "a/z/m/": true})
			wantSame(t, "profiles at a/z/", f.stored("a/z/", false).Profiles, map[string]usage.Profile{"": profile(1), "a/": profile(2)})
		})
	}
}
