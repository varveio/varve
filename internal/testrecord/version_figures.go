// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"maps"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// versionFiguresRules are the rules of what a new version of a Bucket's
// inventory in use does to its stored totals and profiles
// (storage.InventoryVersionUpdate.Figures and FiguresAction).
// analyzeInventory in the HTTP contract states them too (*When stored
// totals are cleared*).
var versionFiguresRules = []rule{
	{"Kept", testVersionKeepsFigures, core},
	{"Holder", testVersionFiguresHolder, core},
	{"Cleared", testVersionClearsRange, core},
	{"OthersNotKept", testVersionClearsEveryFigure, core},
}

// newVersionFiguresRecord is a figuresRecord whose figures are published
// after a/bc/, beside a/b/ in byte order, and x/w/y/m/ are registered too.
func newVersionFiguresRecord(t *testing.T, s *suite) figuresRecord {
	t.Helper()
	f := newFiguresRecord(t, s)
	f.register(f.lake, "a/bc/", storage.RegisterPathInput{}, at(3))
	f.register(f.lake, "x/w/y/m/", storage.RegisterPathInput{}, at(3))
	f.publish()
	return f
}

// countedOwn is the own totals newVersionFiguresRecord publishes.
func countedOwn() map[string]usage.OwnFigures {
	return map[string]usage.OwnFigures{
		"": own(1), "a/": own(2), "a/b/": own(3), "a/b/c/": own(4), "a/bc/": own(5), "n/m/": own(6), "x/": own(7), "x/w/y/m/": own(8),
	}
}

// countedProfiles is the profiles newVersionFiguresRecord publishes, but
// for those of cleared.
func countedProfiles(cleared ...string) map[string]usage.Profile {
	profiles := map[string]usage.Profile{
		"": profile(1), "a/": profile(2), "a/b/": profile(3), "a/b/c/": profile(4), "a/bc/": profile(5), "n/m/": profile(6), "x/": profile(7), "x/w/y/m/": profile(8),
	}
	for _, path := range cleared {
		delete(profiles, path)
	}
	return profiles
}

// refresh is a version, manifest 2, that a refresh of path makes of lake's
// inventory in use, at manifest 1, keeping the other paths' figures. old
// and own are what it counted of the keys under path: the own totals of
// the registered paths there in each version. A path of own has the
// profile of as many files as it owns objects.
func (f figuresRecord) refresh(path string, old, own map[string]usage.OwnFigures) storage.InventoryVersionUpdate {
	v := versionRecord{record: f.record, lake: f.lake, first: storage.InventoryVersion{InventoryID: f.listed.ID, ManifestSHA256: manifest(1)}}
	update := v.update(v.first, manifest(2), 3, 10)
	update.Coverage = f.listed.Result.Coverage
	update.KeepsOthers = true
	seen := subtree(observation.KindPrefix, 10, 3, 30, nil, 1)

	update.Read.Path = path
	_, registered := own[path]
	update.Read.UnregisteredTarget = !registered
	update.Read.Captured = map[string]bool{}
	update.Read.Found = map[string]storage.ObservationRecord{path: seen}
	profiles := map[string]usage.Profile{}
	for path, figures := range own {
		update.Read.Captured[path], update.Read.Found[path] = true, seen
		profiles[path] = profile(int(figures.Objects))
	}
	update.Ancestors = nil
	for _, above := range storage.PathAndAbove(f.lake, path)[1:] {
		update.Ancestors = append(update.Ancestors, storage.AncestorObservation{Path: above, Record: seen})
	}

	update.Figures = &storage.VersionFigures{
		Prefix: path, InventoryID: f.listed.ID, ManifestSHA256: manifest(2), Coverage: f.listed.Result.Coverage,
		Old: old, Own: own, Profiles: profiles,
	}
	return update
}

// refreshOfAB is refresh of a/b/, which finds a/b/ and a/b/c/ with more
// objects, of another storage class each.
func (f figuresRecord) refreshOfAB() storage.InventoryVersionUpdate {
	return f.refresh("a/b/",
		map[string]usage.OwnFigures{"a/b/": own(3), "a/b/c/": own(4)},
		map[string]usage.OwnFigures{"a/b/": ownOf(11, "GLACIER", 9), "a/b/c/": ownOf(12, "STANDARD", 8)})
}

// version publishes update and fails the test unless the figures are then
// read with its manifest.
func (f figuresRecord) version(update storage.InventoryVersionUpdate) {
	f.t.Helper()
	if _, err := f.store.PublishInventoryVersion(f.ctx(), f.lake, update); err != nil {
		f.t.Fatalf("PublishInventoryVersion = %v", err)
	}
	wantSame(f.t, "StoredFigures manifest", f.stored("", false).ManifestSHA256, update.ManifestSHA256)
}

// profiles reads the profile of every registered path of lake that has one
// of the inventory in use at its manifest.
func (f figuresRecord) profiles() map[string]usage.Profile {
	f.t.Helper()
	profiles := map[string]usage.Profile{}
	for _, path := range f.source().Paths {
		maps.Copy(profiles, f.stored(path, false).Profiles)
	}
	return profiles
}

// wantTotals fails the test unless lake's figures are complete with own,
// uncounted being the registered paths that have none.
func (f figuresRecord) wantTotals(own map[string]usage.OwnFigures, uncounted ...string) {
	f.t.Helper()
	stored, source := f.stored("", false), f.source()
	if !stored.Complete || !source.Complete {
		f.t.Errorf("complete = %t, and %t by FiguresSource, want both", stored.Complete, source.Complete)
	}
	wantSame(f.t, "own totals", stored.Own, own)
	none := map[string]bool{}
	for _, path := range uncounted {
		none[path] = true
	}
	wantSame(f.t, "FiguresSource uncounted", source.Uncounted, none)
}

// testVersionKeepsFigures publishes a version of a/b/ that counted what it
// replaced (storage.VersionFigures). The figures are then complete for the
// new version. Each registered path at or under a/b/ has the update's own
// totals, profile, patterns and rules, as has a/b/d/, which had none. Every
// other path keeps its own totals. The paths above a/b/ have no profile
// and no patterns, and keep their rules; the others keep their profiles
// and patterns.
func testVersionKeepsFigures(t *testing.T, s *suite) {
	f := newVersionFiguresRecord(t, s)
	source := f.source()
	publication := f.publication(source, source.Paths)
	old, counted := []byte(`{"n":1}`), []byte(`{"n":2}`)
	publication.Patterns = map[string][]byte{"a/": old, "a/b/": old, "x/": old}
	publication.Rules, publication.RulesFormat = map[string][]byte{"a/": old, "a/b/": old, "x/": old}, 1
	if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
		t.Fatalf("PublishFigures = %v", err)
	}
	f.register(f.lake, "a/b/d/", storage.RegisterPathInput{}, at(6))

	update := f.refreshOfAB()
	owns := maps.Clone(update.Figures.Own)
	owns["a/b/d/"] = ownOf(13, "GLACIER", 7)
	update = f.refresh("a/b/", update.Figures.Old, owns)
	update.Figures.Patterns = map[string][]byte{"a/b/": counted, "a/b/c/": counted, "a/b/d/": counted}
	update.Figures.Rules, update.Figures.RulesFormat = update.Figures.Patterns, 2
	f.version(update)

	want := countedOwn()
	maps.Copy(want, owns)
	f.wantTotals(want)
	profiles := countedProfiles("", "a/")
	maps.Copy(profiles, update.Figures.Profiles)
	wantSame(t, "profiles", f.profiles(), profiles)

	for _, path := range slices.Sorted(maps.Keys(owns)) {
		wantSame(t, "StoredPatterns("+path+")", f.patterns(path), storage.StoredPatterns{InventoryID: &f.listed.ID, ManifestSHA256: manifest(2), Complete: true, Summary: counted})
	}
	wantSame(t, "StoredPatterns(x/)", f.patterns("x/"), storage.StoredPatterns{InventoryID: &f.listed.ID, ManifestSHA256: manifest(2), Complete: true, Summary: old})
	wantSame(t, "StoredPatterns(a/) summary", f.patterns("a/").Summary, []byte(nil))
	was, is := storage.PatternRules{Format: 1, Rules: old}, storage.PatternRules{Format: 2, Rules: counted}
	wantSame(t, "PatternRules", f.ruleSets(), map[string]storage.PatternRules{"a/": was, "a/b/": is, "a/b/c/": is, "a/b/d/": is, "x/": was})
}

// testVersionFiguresHolder publishes a version of x/w/y/, which is not
// registered. x/ holds the objects there that no registered path owns:
// x/w/, nearer, has no own totals. Before, x/ owned 7 objects, one of them,
// the newest, modified at minute 7, and 3 of the 7 were under x/w/y/. The
// version counted 2 in their place, and 5 of x/w/y/z/, which had no own
// totals.
//
// Told: x/ keeps a newest time it can tell, so x/w/y/z/ gets its totals.
// Withheld: x/ can tell it only with the objects of x/w/y/z/, which gets
// none; x/w/y/m/k/ gets its own all the same, being under x/w/y/m/, which
// had some. Untold: x/ cannot tell it even so, and no figure stays complete.
func testVersionFiguresHolder(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// replaced, rest and nested are the minutes at which the newest of
		// the 3, the 2 and the 5 objects were modified.
		replaced, rest, nested int
		// holder is what x/ then owns, nil for figures not complete.
		holder   *usage.OwnFigures
		withheld bool
	}{
		{name: "Told", replaced: 3, rest: 9, nested: 8, holder: new(ownOf(7-3+2, "STANDARD", 9))},
		{name: "Withheld", replaced: 7, rest: 5, nested: 8, holder: new(ownOf(7-3+2+5, "STANDARD", 8)), withheld: true},
		{name: "Untold", replaced: 7, rest: 5, nested: 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newVersionFiguresRecord(t, s)
			for _, path := range []string{"x/w/", "x/w/y/m/k/", "x/w/y/z/"} {
				f.register(f.lake, path, storage.RegisterPathInput{}, at(6))
			}
			owns := map[string]usage.OwnFigures{
				"x/w/y/m/": ownOf(6, "GLACIER", 9), "x/w/y/m/k/": ownOf(4, "STANDARD", 4), "x/w/y/z/": ownOf(5, "STANDARD", test.nested),
			}
			update := f.refresh("x/w/y/", map[string]usage.OwnFigures{"x/w/y/m/": own(8)}, owns)
			update.Figures.OldRest, update.Figures.Rest = ownOf(3, "STANDARD", test.replaced), ownOf(2, "STANDARD", test.rest)
			f.version(update)

			got, profiles := f.profiles(), countedProfiles("", "x/", "x/w/y/m/")
			if test.holder == nil {
				f.wantNoTotals("after the version")
				wantSame(t, "profiles", got, profiles)
				return
			}
			want := countedOwn()
			maps.Copy(want, owns)
			want["x/"] = *test.holder
			maps.Copy(profiles, update.Figures.Profiles)
			uncounted := []string{"x/w/"}
			if test.withheld {
				delete(want, "x/w/y/z/")
				uncounted = append(uncounted, "x/w/y/z/")
				// Whether a path with its totals withheld has a profile is
				// not stated.
				delete(profiles, "x/w/y/z/")
				delete(got, "x/w/y/z/")
			}
			f.wantTotals(want, uncounted...)
			wantSame(t, "profiles", got, profiles)

			holder, held, files, found, err := f.store.HolderFigures(f.ctx(), f.lake, "x/w/q/")
			if err != nil || !found || holder != "x/" || files != 7-3+2+5+6+4 {
				t.Errorf("HolderFigures(x/w/q/) = (%q, %d objects, %t, %v), want x/ with %d", holder, files, found, err, 7-3+2+5+6+4)
			}
			wantSame(t, "HolderFigures(x/w/q/) own totals", held, *test.holder)
		})
	}
}

// testVersionClearsRange publishes versions of a/b/ that cannot keep the
// figures complete (storage.VersionClearsReplacedRange), each for one
// reason. The update counted nothing, or not what it replaced. The figures
// were not complete before. The folder holding the path read was listed
// again. Or the count and the record disagree on the range.
//
// The figures are then not complete. The paths at, under and above a/b/
// have no profile, and every other profile is carried to the new version.
func testVersionClearsRange(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// change spoils update, or the record it is published to, and
		// unregistered is a path it unregisters, "" for none.
		change       func(f figuresRecord, update *storage.InventoryVersionUpdate)
		unregistered string
	}{
		{name: "NothingCounted", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) { update.Figures = nil }},
		{name: "OtherInventory", change: func(f figuresRecord, update *storage.InventoryVersionUpdate) {
			update.Figures.InventoryID = f.payload('i')
		}},
		{name: "OtherNewManifest", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) {
			update.Figures.ManifestSHA256 = manifest(3)
		}},
		{name: "OtherCoverage", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) {
			update.Figures.Coverage = storage.InventoryCoverageTruncated
		}},
		{name: "OtherRange", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) {
			update.Figures.Prefix = "a/b/c/"
			delete(update.Figures.Old, "a/b/")
			delete(update.Figures.Own, "a/b/")
		}},
		{name: "HolderListedAgain", change: func(f figuresRecord, update *storage.InventoryVersionUpdate) {
			figures := update.Figures
			*update = f.refresh("a/b/c/", nil, map[string]usage.OwnFigures{"a/b/c/": figures.Own["a/b/c/"]})
			update.ReplacedHolder, update.Figures = true, figures
		}},
		{name: "NotCompleteBefore", unregistered: "n/m/", change: func(f figuresRecord, _ *storage.InventoryVersionUpdate) {
			// The root counted STANDARD at no minimum, so it cannot take
			// n/m/'s objects of it.
			source := f.source()
			publication := f.publication(source, source.Paths)
			publication.Figures.Paths["n/m/"] = usage.PathFigures{Own: atMinimum(5), Profile: profile(6)}
			if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
				f.t.Fatalf("PublishFigures = %v", err)
			}
			f.unregister(f.lake, "n/m/")
			f.wantNoTotals("before the version")
		}},
		{name: "RegisteredSinceTheCount", change: func(f figuresRecord, update *storage.InventoryVersionUpdate) {
			f.register(f.lake, "a/b/z/", storage.RegisterPathInput{}, at(6))
			update.Read.KeepUncaptured = true
		}},
		{name: "OldTotalsDiffer", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) { update.Figures.Old["a/b/c/"] = own(5) }},
		{name: "OldTotalsLeftOut", change: func(_ figuresRecord, update *storage.InventoryVersionUpdate) { delete(update.Figures.Old, "a/b/c/") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newVersionFiguresRecord(t, s)
			update := f.refreshOfAB()
			test.change(f, &update)
			f.version(update)

			f.wantNoTotals("after the version")
			profiles := countedProfiles("", "a/", "a/b/", "a/b/c/")
			delete(profiles, test.unregistered)
			wantSame(t, "profiles", f.profiles(), profiles)
		})
	}
}

// testVersionClearsEveryFigure publishes a version that counted what it
// replaced and does not keep the other paths' figures (KeepsOthers). The
// figures are then not complete, and no path has a profile
// (storage.VersionClearsAllFigures).
func testVersionClearsEveryFigure(t *testing.T, s *suite) {
	f := newVersionFiguresRecord(t, s)
	update := f.refreshOfAB()
	update.KeepsOthers = false
	f.version(update)
	f.wantNoTotals("after the version")
	wantSame(t, "profiles", f.profiles(), map[string]usage.Profile{})
}
