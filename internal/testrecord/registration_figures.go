// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// taken is the own totals of n of the 4 objects of a/b/c/, own(4), that a
// path registered under it takes: n objects of 10 bytes each, of the
// class GLACIER, the newest modified at minute 3, before a/b/c/'s newest.
func taken(n int64) usage.OwnFigures {
	return ownOf(n, "GLACIER", 3)
}

// left is what a/b/c/, own(4), keeps when a path under it takes n of its
// objects: the rest, and its newest time, which none of them has.
func left(n int64) usage.OwnFigures {
	return ownOf(4-n, "GLACIER", 4)
}

// registrationFigures are the figures of a/b/c/d/, registered under a/b/c/
// after a publication, as a read of the inventory in use at manifest n
// counts them: it takes n objects of a/b/c/'s, and its profile is
// profile(9), its patterns and rules a JSON object each.
func (f figuresRecord) registrationFigures(objects int64, n int) storage.RegistrationFigures {
	source := f.source()
	return storage.RegistrationFigures{
		Path:           "a/b/c/d/",
		InventoryID:    f.listed.ID,
		ManifestSHA256: manifest(n),
		Coverage:       source.Coverage,
		Own:            map[string]usage.OwnFigures{"a/b/c/d/": taken(objects)},
		Profile:        profile(9),
		Patterns:       []byte(`{"patterns":"a/b/c/d/"}`),
		Rules:          []byte(`{"rules":"a/b/c/d/"}`),
		RulesFormat:    1,
	}
}

// testRegistrationFigures registers a/b/c/d/ under a/b/c/ after a
// publication with the figures read for it (storage.RegistrationWrite's
// Figures), or with none and then gives it them in a write of their own
// (PublishRegistrationFigures), as storage.RegistrationFigures states:
// figures that agree with the record give the path its own totals,
// profile, patterns and rules, take its objects from a/b/c/ and keep the
// figures complete; figures read from another manifest register the path
// with none, uncounted, every other path keeping its own; figures that
// take more objects than a/b/c/ holds disagree with the record, and the
// figures are no longer complete, so that no stored profile is read as
// current. Figures given to a path that has own totals already change
// nothing.
func testRegistrationFigures(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// later gives the figures by PublishRegistrationFigures after a
		// registration with none.
		later bool
		// objects and n are the objects the figures take and the
		// manifest they were read at.
		objects int64
		n       int
		// own are the own totals a/b/c/ and a/b/c/d/ then have, nil when
		// the figures are not complete.
		own map[string]usage.OwnFigures
	}{
		{name: "Exact", objects: 2, n: 1, own: map[string]usage.OwnFigures{"a/b/c/": left(2), "a/b/c/d/": taken(2)}},
		{name: "ExactLater", later: true, objects: 2, n: 1, own: map[string]usage.OwnFigures{"a/b/c/": left(2), "a/b/c/d/": taken(2)}},
		{name: "OtherManifest", objects: 2, n: 2, own: map[string]usage.OwnFigures{"a/b/c/": own(4)}},
		{name: "OtherManifestLater", later: true, objects: 2, n: 2, own: map[string]usage.OwnFigures{"a/b/c/": own(4)}},
		{name: "MoreThanHeld", objects: 5, n: 1},
		{name: "MoreThanHeldLater", later: true, objects: 5, n: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFiguresRecord(t, s)
			f.publish()
			figures := f.registrationFigures(test.objects, test.n)
			write := storage.RegistrationWrite{Path: figures.Path, Figures: &figures}
			if test.later {
				write.Figures = nil
			}
			if _, err := f.store.ApplyRegistrationsAtomically(f.ctx(), f.lake, []storage.RegistrationWrite{write}, at(6)); err != nil {
				t.Fatalf("ApplyRegistrationsAtomically = %v", err)
			}
			if test.later {
				if err := f.store.PublishRegistrationFigures(f.ctx(), f.lake, figures); err != nil {
					t.Fatalf("PublishRegistrationFigures = %v", err)
				}
			}

			stored := f.stored("a/b/c/", false)
			if source := f.source(); stored.Complete != (test.own != nil) || source.Complete != stored.Complete {
				t.Fatalf("complete = %t, and %t by FiguresSource, want %t", stored.Complete, source.Complete, test.own != nil)
			}
			if test.own == nil {
				level, err := f.store.LevelFigures(f.ctx(), f.lake, "a/b/", nil)
				if err != nil || level.Profile != nil {
					t.Errorf("LevelFigures(a/b/) of figures not complete = (%s, %v), want no profile", format(level), err)
				}
				if patterns, err := f.store.StoredPatterns(f.ctx(), f.lake, "a/b/"); err != nil || patterns.Complete {
					t.Errorf("StoredPatterns(a/b/) of figures not complete = (%s, %v), want them not complete", format(patterns), err)
				}
				if patterns, err := f.store.StoredPatterns(f.ctx(), f.lake, "a/b/c/d/"); err != nil || patterns.Complete || patterns.Summary != nil {
					t.Errorf("StoredPatterns(a/b/c/d/) = (%s, %v), want not complete and no summary", format(patterns), err)
				}
				profiles := f.stored("a/b/c/d/", false).Profiles
				if _, wrote := profiles["a/b/c/d/"]; wrote {
					t.Errorf("StoredFigures(a/b/c/d/) wrote a profile: %s", format(profiles["a/b/c/d/"]))
				}
				if got := profiles["a/b/c/"]; !same(got, profile(4)) {
					t.Errorf("StoredFigures(a/b/c/d/) holder profile = %s, want profile(4)", format(got))
				}
				if rules, err := f.store.PatternRules(f.ctx(), f.lake); err != nil || len(rules) != 0 {
					t.Errorf("PatternRules = (%s, %v), want none", format(rules), err)
				}
				return
			}
			wantSame(t, "own totals", stored.Own, test.own)
			wantUncounted := map[string]bool{}
			if _, counted := test.own["a/b/c/d/"]; !counted {
				wantUncounted["a/b/c/d/"] = true
			}
			wantSame(t, "FiguresSource uncounted", f.source().Uncounted, wantUncounted)
			if len(wantUncounted) != 0 {
				return
			}
			if got := f.stored("a/b/c/d/", false).Profiles["a/b/c/d/"]; !same(got, profile(9)) {
				t.Errorf("profile of a/b/c/d/ = %s, want profile(9)", format(got))
			}
			patterns, err := f.store.StoredPatterns(f.ctx(), f.lake, "a/b/c/d/")
			if err != nil || string(patterns.Summary) != string(figures.Patterns) {
				t.Errorf("StoredPatterns(a/b/c/d/) = (%s, %v), want its patterns", format(patterns), err)
			}
			rules, err := f.store.PatternRules(f.ctx(), f.lake)
			if err != nil || string(rules["a/b/c/d/"].Rules) != string(figures.Rules) || rules["a/b/c/d/"].Format != 1 {
				t.Errorf("PatternRules = (%s, %v), want a/b/c/d/'s rules in format 1", format(rules), err)
			}

			if err := f.store.PublishRegistrationFigures(f.ctx(), f.lake, f.registrationFigures(1, 1)); err != nil {
				t.Fatalf("PublishRegistrationFigures again = %v", err)
			}
			wantSame(t, "own totals after figures given again", f.stored("a/b/c/", false).Own, test.own)
		})
	}
}

// testHolderFigures reads the nearest registered path above a path that
// has own totals (HolderFigures): its path, its own totals and the
// objects the stored totals count at or under it, passing over a
// registered path that has none; none before any is published.
func testHolderFigures(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	if _, _, _, found, err := f.store.HolderFigures(f.ctx(), f.lake, "a/b/c/d/"); found || err != nil {
		t.Errorf("HolderFigures before a publication = (%t, %v), want none", found, err)
	}
	f.publish()
	f.register(f.lake, "a/b/z/", storage.RegisterPathInput{}, at(6))
	for _, test := range []struct {
		path, holder string
		own          usage.OwnFigures
		files        int64
	}{
		{"a/b/c/d/", "a/b/c/", own(4), 4},
		{"a/b/z/y/", "a/b/", own(3), 3 + 4},
		{"n/x/", "", own(1), 1 + 2 + 3 + 4 + 5 + 6},
		{"n/m/w", "n/m/", own(5), 5},
	} {
		holder, held, files, found, err := f.store.HolderFigures(f.ctx(), f.lake, test.path)
		if err != nil || !found || holder != test.holder || files != test.files {
			t.Errorf("HolderFigures(%s) = (%q, %d objects, %t, %v), want %q with %d", test.path, holder, files, found, err, test.holder, test.files)
		}
		wantSame(t, "HolderFigures("+test.path+") own totals", held, test.own)
	}
}

// testLevelFigures reads what sizes the children of a level of a Bucket
// (LevelFigures): the registrations of the children asked for that are
// registered, in no stated order, and the level's own profile where the
// figures are complete and the level is the root or a registered path,
// nil otherwise, with the version of the inventory in use it was counted
// from. What Version holds with no profile is not stated.
func testLevelFigures(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	version := storage.InventoryVersion{InventoryID: f.listed.ID, ManifestSHA256: manifest(1)}
	registration := func(path string) storage.PathRecord {
		return storage.PathRecord{StorageID: f.lake.Owner(), Path: path, RegisteredAt: at(1), UpdatedAt: at(1), RegistrationMethod: storage.RegisteredManually}
	}
	level := func(path string, children []string, want storage.LevelFigures) {
		t.Helper()
		got, err := f.store.LevelFigures(f.ctx(), f.lake, path, children)
		if err != nil {
			t.Fatalf("LevelFigures(%q) = %v", path, err)
		}
		wantSameSet(t, "LevelFigures("+path+") registrations", got.Registrations, want.Registrations, func(record storage.PathRecord) string { return record.Path })
		wantSame(t, "LevelFigures("+path+") profile", got.Profile, want.Profile)
		if want.Profile != nil {
			wantSame(t, "LevelFigures("+path+") version", got.Version, want.Version)
		}
	}

	level("", []string{"a/", "x/"}, storage.LevelFigures{Registrations: []storage.PathRecord{registration("a/"), registration("x/")}})
	f.publish()
	read := readOfA()
	read.ObservedAt, read.Source, read.InventoryID, read.Run = at(4), storage.ObservationSourceInventory, &f.listed.ID, manifest(1)
	a := registration("a/")
	a.Observation = &read
	for _, test := range []struct {
		path     string
		children []string
		want     storage.LevelFigures
	}{
		{"", []string{"a/", "q/", "x/"}, storage.LevelFigures{Registrations: []storage.PathRecord{a, registration("x/")}, Profile: new(profile(1)), Version: version}},
		{"a/b/", []string{"a/b/c/"}, storage.LevelFigures{Registrations: []storage.PathRecord{registration("a/b/c/")}, Profile: new(profile(3)), Version: version}},
		{"n/", []string{"n/m/", "n/o/"}, storage.LevelFigures{Registrations: []storage.PathRecord{registration("n/m/")}}},
	} {
		level(test.path, test.children, test.want)
	}
}

// testStoredPatterns publishes patterns and rules with a count
// (FiguresPublication.Patterns and Rules) and reads them
// (StoredPatternsReader): a path reads the summary stored beside its
// profile, with the inventory in use, its manifest and whether the figures
// are complete, and none where it has none; the rules read by path, in
// their format. A refused count writes neither; a registration, even under
// a path that has a summary, keeps the summaries, still complete;
// unregistering a path removes its rules alone; another inventory put in
// use leaves no summary of the one before and keeps the rules; and a count
// published again replaces every rule set.
func testStoredPatterns(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	source := f.source()
	publication := f.publication(source, source.Paths)
	summary, rules := []byte(`{"patterns":"a/"}`), []byte(`{"rules":"a/"}`)
	publication.Patterns = map[string][]byte{"a/": summary}
	publication.Rules, publication.RulesFormat = map[string][]byte{"a/": rules, "x/": rules}, 2
	if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
		t.Fatalf("PublishFigures = %v", err)
	}
	ofA := storage.StoredPatterns{InventoryID: &f.listed.ID, ManifestSHA256: manifest(1), Complete: true, Summary: summary}

	wantSame(t, "StoredPatterns(a/)", f.patterns("a/"), ofA)
	wantSame(t, "StoredPatterns(x/)", f.patterns("x/"), storage.StoredPatterns{InventoryID: &f.listed.ID, ManifestSHA256: manifest(1), Complete: true})
	wantSame(t, "PatternRules", f.ruleSets(), map[string]storage.PatternRules{"a/": {Format: 2, Rules: rules}, "x/": {Format: 2, Rules: rules}})

	source = f.source()
	f.register(f.lake, "a/y/", storage.RegisterPathInput{}, at(3))
	wantSame(t, "StoredPatterns(a/) after a registration", f.patterns("a/"), ofA)
	held := f.everything()
	refused := f.publication(source, source.Paths)
	refused.Patterns = map[string][]byte{"a/b/": summary}
	refused.Rules, refused.RulesFormat = map[string][]byte{"a/b/": rules}, 2
	var changed *storage.FiguresChangedError
	if _, err := f.store.PublishFigures(f.ctx(), refused); !errors.As(err, &changed) {
		t.Fatalf("PublishFigures of a count from before a registration = %v, want the registrations changed", err)
	}
	wantSame(t, "StoredPatterns(a/) after a refused count and a registration", f.patterns("a/"), ofA)
	wantSame(t, "StoredPatterns(a/b/) after a refused count", f.patterns("a/b/").Summary, []byte(nil))
	wantSame(t, "PatternRules after a refused count", f.ruleSets(), map[string]storage.PatternRules{"a/": {Format: 2, Rules: rules}, "x/": {Format: 2, Rules: rules}})
	wantHeld(t, "after the refusal", f.everything(), held)

	f.unregister(f.lake, "x/")
	wantSame(t, "PatternRules after unregistering x/", f.ruleSets(), map[string]storage.PatternRules{"a/": {Format: 2, Rules: rules}})

	other, _ := f.external(f.lake, "gs://inventories/lake", 2, 6)
	f.use(f.lake, other, 7)
	wantSame(t, "StoredPatterns(a/) after another inventory was put in use", f.patterns("a/"), storage.StoredPatterns{InventoryID: &other.ID, ManifestSHA256: manifest(2)})
	wantSame(t, "PatternRules after another inventory was put in use", f.ruleSets(), map[string]storage.PatternRules{"a/": {Format: 2, Rules: rules}})

	f.publish()
	wantSame(t, "PatternRules after a count with none", f.ruleSets(), map[string]storage.PatternRules{})
}

// automatically is a count of lake as source read it that registers
// register by object count, at minute 5, and unregisters unregister.
func (f figuresRecord) automatically(source storage.FiguresSource, register, unregister []string) storage.FiguresPublication {
	publication := f.publication(source, append(without(source.Paths, unregister...), register...))
	publication.Register = map[string]storage.RegistrationMethod{}
	for _, path := range register {
		publication.Register[path] = storage.RegisteredByObjectCount
	}
	publication.Unregister = unregister
	return publication
}

// testAutomaticRegistrationMoved publishes a count that changes the method
// of an automatic registration (FiguresPublication.Remethod): a count made
// before it that removes the registration is refused as a change of the
// registrations, and the registration keeps its new method.
func testAutomaticRegistrationMoved(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	if _, err := f.store.PublishFigures(f.ctx(), f.automatically(f.source(), []string{"y/"}, nil)); err != nil {
		t.Fatalf("PublishFigures registering y/ = %v", err)
	}
	source := f.source()
	removal := f.automatically(source, nil, []string{"y/"})
	move := f.automatically(source, nil, nil)
	move.Remethod = map[string]storage.RegistrationMethod{"y/": storage.RegisteredAsParent}
	if _, err := f.store.PublishFigures(f.ctx(), move); err != nil {
		t.Fatalf("PublishFigures moving y/ = %v", err)
	}
	wantSame(t, "FiguresSource automatic", f.source().Automatic, map[string]storage.RegistrationMethod{"y/": storage.RegisteredAsParent})
	held := f.everything()

	var changed *storage.FiguresChangedError
	if _, err := f.store.PublishFigures(f.ctx(), removal); !errors.As(err, &changed) || changed.Change != storage.FiguresRegistrationsChanged {
		t.Errorf("PublishFigures removing y/ after it moved = %v, want the registrations changed", err)
	}
	wantSame(t, "FiguresSource automatic", f.source().Automatic, map[string]storage.RegistrationMethod{"y/": storage.RegisteredAsParent})
	wantHeld(t, "after the refusal", f.everything(), held)
}

// testRegisterAnAutomaticRegistration registers a path a count registered
// automatically (ApplyRegistrations): the write creates the registration,
// manual, registered and updated at its time, with no observation; the
// same write again changes nothing.
func testRegisterAnAutomaticRegistration(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	if _, err := f.store.PublishFigures(f.ctx(), f.automatically(f.source(), []string{"y/"}, nil)); err != nil {
		t.Fatalf("PublishFigures registering y/ = %v", err)
	}

	results, err := f.store.ApplyRegistrations(f.ctx(), f.lake, []storage.RegistrationWrite{{Path: "y/"}}, at(8))
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatalf("ApplyRegistrations(y/) = (%s, %v)", format(results), err)
	}
	registration := results[0].State.Registration
	if !results[0].Created || registration.RegistrationMethod != storage.RegisteredManually || !registration.RegisteredAt.Equal(at(8)) || !registration.UpdatedAt.Equal(at(8)) || registration.Observation != nil {
		t.Errorf("ApplyRegistrations(y/) = %s, want it created, manual, registered and updated at %v, unobserved", format(results[0]), at(8))
	}
	again, err := f.store.ApplyRegistrations(f.ctx(), f.lake, []storage.RegistrationWrite{{Path: "y/"}}, at(9))
	if err != nil || len(again) != 1 || again[0].Created || again[0].MetadataChanged {
		t.Errorf("ApplyRegistrations(y/) again = (%s, %v), want nothing changed", format(again), err)
	}
}

// testProfileChildNotUTF8 publishes a profile with a child whose name is
// not valid UTF-8 (usage.ProfileChild.NameBytes): the stored profile reads
// the name back from its bytes.
func testProfileChildNotUTF8(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	source := f.source()
	publication := f.publication(source, source.Paths)
	const name = "\xffb/"
	root := publication.Figures.Paths[""]
	root.Profile.Children.Top = []usage.ProfileChild{{Name: name, NameBytes: []byte(name), ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}}}
	root.Profile.Children.Folders = 1
	publication.Figures.Paths[""] = root
	if _, err := f.store.PublishFigures(f.ctx(), publication); err != nil {
		t.Fatalf("PublishFigures = %v", err)
	}

	children := f.stored("", false).Profiles[""].Children.Top
	if len(children) != 1 || children[0].Key() != name || children[0].Name == name {
		t.Errorf("stored children = %s, want the name %q back from its bytes, beside a valid text", format(children), name)
	}
}
