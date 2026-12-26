// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// figuresRules are the rules of a Bucket's stored totals: what a build
// counts from, what its publication writes and refuses, the automatic
// registrations it makes, the figures a registration publishes, and the
// reads of what it stored (storage.FiguresRepository).
var figuresRules = []rule{
	{"Publish", testPublishFigures, core},
	{"Refused", testPublishFiguresRefused, core},
	{"Registrations", testFiguresAcrossRegistrations, core},
	{"Automatic", testAutomaticRegistrations, core},
	{"RegistrationFigures", testRegistrationFigures, core},
	{"Holder", testHolderFigures, core},
	{"Level", testLevelFigures, core},
	{"Patterns", testStoredPatterns, core},
	{"AutomaticMoved", testAutomaticRegistrationMoved, core},
	{"RegisterAutomatic", testRegisterAnAutomaticRegistration, core},
	{"ChildNameNotUTF8", testProfileChildNotUTF8, core},
}

// figuresPaths are the paths of figuresRecord's Bucket registered before
// its inventory is put in use, in byte order: n/m/ is registered and n/
// is not.
var figuresPaths = []string{"a/", "a/b/", "a/b/c/", "n/m/", "x/"}

// figuresRecord is a Bucket, lake, with figuresPaths registered and an
// external inventory, listed, in use.
type figuresRecord struct {
	*record
	lake   extid.StorageID
	listed storage.InventoryRecord
}

func newFiguresRecord(t *testing.T, s *suite) figuresRecord {
	t.Helper()
	r := newRecord(t, s)
	f := figuresRecord{record: r, lake: r.addBucket(r.gcsBucket("lake", "lake"))}
	for _, path := range figuresPaths {
		r.register(f.lake, path, storage.RegisterPathInput{}, at(1))
	}
	f.listed, _ = r.external(f.lake, "gs://inventories/lake", 1, 0)
	r.use(f.lake, f.listed, 2)
	return f
}

// source reads what a build of lake's figures counts from.
func (f figuresRecord) source() storage.FiguresSource {
	f.t.Helper()
	source, err := f.store.FiguresSource(f.ctx(), f.lake)
	if err != nil {
		f.t.Fatalf("FiguresSource = %v", err)
	}
	return source
}

// own is the own totals of the path a build counts as the nth, from 1:
// n objects of 10 bytes each, the newest modified at minute n, of the
// class STANDARD for an odd n and GLACIER for an even one. Each path's
// differ, so that totals given to the wrong path, or added wrongly, are
// seen.
func own(n int) usage.OwnFigures {
	label := "STANDARD"
	if n%2 == 0 {
		label = "GLACIER"
	}
	return ownOf(int64(n), label, n)
}

// ownOf is the own totals of n objects of 10 bytes each, of the storage
// class label, of which one, the newest, was modified at minute newest.
func ownOf(n int64, label string, newest int) usage.OwnFigures {
	measure := usage.Measure{Objects: n, Bytes: 10 * n}
	class := usage.OwnClass{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: label, Measure: measure}, Billable: measure.Bytes}}
	return usage.OwnFigures{Measure: measure, Newest: new(at(newest)), NewestFiles: 1, Classes: []usage.OwnClass{class}}
}

// profile is the profile of the path a build counts as the nth, from 1:
// n files of 100 bytes each.
func profile(n int) usage.Profile {
	return usage.Profile{Reference: at(0), Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: int64(n), Bytes: int64(100 * n)}}}
}

// readOfA is what the read of every build observes: lake's a/, a key
// prefix of 2 objects, from the inventory in use, before the read ends.
func readOfA() storage.ObservationRecord {
	return unstamped(subtree(observation.KindPrefix, 0, 2, 30, nil, 1))
}

// publication is a count of lake as source read it, of paths, every
// registered path the publication leaves, in byte order: the nth path's
// own totals and profile are own(n) and profile(n). Its read, from the
// inventory in use, observes a/, as readOfA, ended at minute 4, and keeps
// every other path as it is.
func (f figuresRecord) publication(source storage.FiguresSource, paths []string) storage.FiguresPublication {
	figures := usage.Figures{Paths: map[string]usage.PathFigures{}}
	for index, path := range paths {
		figures.Paths[path] = usage.PathFigures{Own: own(index + 1), Profile: profile(index + 1)}
		figures.Objects += int64(index + 1)
	}
	return storage.FiguresPublication{
		StorageID:      f.lake,
		InventoryID:    *source.Handle.InventoryID,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Generation:     source.Generation,
		Coverage:       source.Coverage,
		Figures:        figures,
		Read: storage.PathRead{
			StorageID:      f.lake,
			Source:         storage.ObservationSourceInventory,
			InventoryID:    source.Handle.InventoryID,
			Run:            source.Handle.ManifestSHA256,
			BeganAt:        at(4),
			EndedAt:        at(4),
			Captured:       map[string]bool{"a/": true},
			Found:          map[string]storage.ObservationRecord{"a/": readOfA()},
			KeepUncaptured: true,
		},
		Planned:      source.Automatic,
		RegisteredAt: at(5),
	}
}

// publish publishes the count of lake's paths as they are now, and
// returns how many automatic registrations the storage then has.
func (f figuresRecord) publish() int {
	f.t.Helper()
	source := f.source()
	automatic, err := f.store.PublishFigures(f.ctx(), f.publication(source, source.Paths))
	if err != nil {
		f.t.Fatalf("PublishFigures = %v", err)
	}
	return automatic
}

// stored reads what lake stores for path, with every registration when
// every is set, its registrations sorted by path, as their order is not
// stated.
func (f figuresRecord) stored(path string, every bool) storage.StoredFigures {
	f.t.Helper()
	stored, err := f.store.StoredFigures(f.ctx(), f.lake, path, every)
	if err != nil {
		f.t.Fatalf("StoredFigures(%q) = %v", path, err)
	}
	slices.SortFunc(stored.Registrations, func(left, right storage.Registration) int { return strings.Compare(left.Path, right.Path) })
	return stored
}

// patterns reads the patterns lake stores for path.
func (f figuresRecord) patterns(path string) storage.StoredPatterns {
	f.t.Helper()
	patterns, err := f.store.StoredPatterns(f.ctx(), f.lake, path)
	if err != nil {
		f.t.Fatalf("StoredPatterns(%q) = %v", path, err)
	}
	return patterns
}

// ruleSets reads every rule set lake stores, by path.
func (f figuresRecord) ruleSets() map[string]storage.PatternRules {
	f.t.Helper()
	rules, err := f.store.PatternRules(f.ctx(), f.lake)
	if err != nil {
		f.t.Fatalf("PatternRules = %v", err)
	}
	return rules
}

// registrations is a usage report's registrations of paths, with nothing
// written on them.
func registrations(paths ...string) []storage.Registration {
	var registered []storage.Registration
	for _, path := range paths {
		registered = append(registered, storage.Registration{Path: path})
	}
	return registered
}

// without is paths but left, in their order.
func without(paths []string, left ...string) []string {
	return slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return slices.Contains(left, path) })
}

// testPublishFigures reads what a build of a Bucket's figures counts from
// before any is published (FiguresSource): the inventory in use by its
// handle, every registered path, the root included, in byte order, none
// of them automatic, and figures not complete. It publishes a count of
// every registered path (PublishFigures) and reads what it stored
// (StoredFigures): the figures are complete for the inventory in use at
// its manifest; a path reads the profiles of itself and of the registered
// paths above it, the own totals of every registered path at or under it,
// and the registrations a usage report reads, every one or those at or
// under it; a path that is not registered reads that it is not; the
// inventory keeps the count of files it had; and the publication's read
// is written as a refresh's. A count published again replaces every
// path's own totals and profile.
func testPublishFigures(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	source := f.source()
	if !same(source.Handle.InventoryID, &f.listed.ID) || source.Handle.ManifestSHA256 != manifest(1) {
		t.Errorf("FiguresSource handle = %s, want the inventory in use at manifest 1", format(source.Handle))
	}
	wantSame(t, "FiguresSource paths", source.Paths, append([]string{""}, figuresPaths...))
	if len(source.Automatic) != 0 || source.Complete {
		t.Errorf("FiguresSource = automatic %s, complete %t; want none and not complete", format(source.Automatic), source.Complete)
	}

	if automatic := f.publish(); automatic != 0 {
		t.Errorf("PublishFigures = %d automatic registrations, want 0", automatic)
	}
	if !f.source().Complete {
		t.Errorf("FiguresSource after a publication is not complete")
	}
	read := inWindow(readOfA(), 4, 4)
	read.Source, read.InventoryID, read.Run = storage.ObservationSourceInventory, &f.listed.ID, manifest(1)
	wantSame(t, "a/ after a publication", f.observation(f.lake, "a/"), &read)

	// The paths in byte order are "", a/, a/b/, a/b/c/, n/m/ and x/:
	// own(1) to own(6).
	wantSame(t, "StoredFigures(a/b/)", f.stored("a/b/", false), storage.StoredFigures{
		InventoryID:    &f.listed.ID,
		ManifestSHA256: manifest(1),
		Registrations:  registrations("a/b/", "a/b/c/"),
		Complete:       true,
		Registered:     true,
		Profiles:       map[string]usage.Profile{"": profile(1), "a/": profile(2), "a/b/": profile(3)},
		Own:            map[string]usage.OwnFigures{"a/b/": own(3), "a/b/c/": own(4)},
		InventoryFiles: new(int64(3)),
	})
	wantSame(t, "StoredFigures(q/) registrations", f.stored("q/", true).Registrations, registrations("", "a/", "a/b/", "a/b/c/", "n/m/", "x/"))
	if stored := f.stored("n/", false); stored.Registered || !stored.Complete || !same(stored.Own, map[string]usage.OwnFigures{"n/m/": own(5)}) {
		t.Errorf("StoredFigures of n/, not registered = %s, want complete, not registered, with the own totals of n/m/ under it", format(stored))
	}

	source = f.source()
	republished := f.publication(source, source.Paths)
	for index, path := range slices.Backward(source.Paths) {
		republished.Figures.Paths[path] = usage.PathFigures{Own: own(len(source.Paths) - index), Profile: profile(len(source.Paths) - index)}
	}
	if _, err := f.store.PublishFigures(f.ctx(), republished); err != nil {
		t.Fatalf("PublishFigures again = %v", err)
	}
	stored := f.stored("a/b/c/", false)
	wantSame(t, "own totals after a second publication", f.stored("", false).Own, map[string]usage.OwnFigures{
		"": own(6), "a/": own(5), "a/b/": own(4), "a/b/c/": own(3), "n/m/": own(2), "x/": own(1),
	})
	wantSame(t, "profiles after a second publication", stored.Profiles, map[string]usage.Profile{"": profile(6), "a/": profile(5), "a/b/": profile(4), "a/b/c/": profile(3)})
}

// testPublishFiguresRefused publishes counts the record has moved past or
// that do not cover it, after a first publication, each writing nothing:
// a path registered or unregistered since the count, or another inventory
// put in use, is a *storage.FiguresChangedError that names the change and
// the inventory in use, and a count without a registered path is refused.
// The record holds the first publication's totals as the change left them,
// and its observation of a/.
func testPublishFiguresRefused(t *testing.T, s *suite) {
	counted := map[string]usage.OwnFigures{"": own(1), "a/": own(2), "a/b/": own(3), "a/b/c/": own(4), "n/m/": own(5), "x/": own(6)}
	for _, test := range []struct {
		name   string
		change func(f figuresRecord) *extid.Payload
		// leave is a registered path the count leaves out.
		leave string
		want  storage.FiguresChange
		// own are the own totals the record holds, nil for figures not
		// complete, uncounted the registered paths without any, and n the
		// manifest of the inventory in use.
		own       map[string]usage.OwnFigures
		uncounted []string
		n         int
	}{
		{name: "Registered", change: func(f figuresRecord) *extid.Payload {
			f.register(f.lake, "y/", storage.RegisterPathInput{}, at(3))
			return &f.listed.ID
		}, want: storage.FiguresRegistrationsChanged, own: counted, uncounted: []string{"y/"}, n: 1},
		{name: "Unregistered", change: func(f figuresRecord) *extid.Payload {
			f.unregister(f.lake, "x/")
			return &f.listed.ID
		}, want: storage.FiguresRegistrationsChanged, own: map[string]usage.OwnFigures{
			// The root adds own(6), x/'s, to own(1).
			"":   {Measure: usage.Measure{Objects: 7, Bytes: 70}, Newest: new(at(6)), NewestFiles: 1, Classes: []usage.OwnClass{own(6).Classes[0], own(1).Classes[0]}},
			"a/": own(2), "a/b/": own(3), "a/b/c/": own(4), "n/m/": own(5),
		}, n: 1},
		{name: "OtherInventory", change: func(f figuresRecord) *extid.Payload {
			other, _ := f.external(f.lake, "gs://inventories/lake", 2, 3)
			f.use(f.lake, other, 4)
			return &other.ID
		}, want: storage.FiguresInventoryChanged, n: 2},
		{name: "PathLeftOut", leave: "a/b/", own: counted, n: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFiguresRecord(t, s)
			f.publish()
			source := f.source()
			publication := f.publication(source, without(source.Paths, test.leave))
			publication.Read.EndedAt = at(6)
			for path, figures := range publication.Figures.Paths {
				figures.Own.Objects++
				publication.Figures.Paths[path] = figures
			}
			current := &f.listed.ID
			if test.change != nil {
				current = test.change(f)
			}
			held := f.everything()

			_, err := f.store.PublishFigures(f.ctx(), publication)
			var changed *storage.FiguresChangedError
			switch {
			case test.change == nil:
				if err == nil || errors.As(err, &changed) {
					t.Errorf("PublishFigures of a count without %s = %v, want a refusal that names no change", test.leave, err)
				}
			case !errors.As(err, &changed) || changed.Change != test.want || !same(changed.Current, current):
				t.Errorf("PublishFigures = %v, want a change of %s with %s in use", err, test.want, format(current))
			}
			if handle := f.source().Handle; !same(handle.InventoryID, current) || handle.ManifestSHA256 != manifest(test.n) {
				t.Errorf("FiguresSource handle after the refusal = %s, want inventory %s at manifest %d", format(handle), format(current), test.n)
			}
			if test.own == nil {
				f.wantNoTotals("after the refusal")
			} else {
				f.wantTotals(test.own, test.uncounted...)
			}
			read := fromInventory(subtree(observation.KindPrefix, 4, 2, 30, nil, 1), storage.InventoryVersion{InventoryID: f.listed.ID, ManifestSHA256: manifest(1)})
			wantSame(t, "a/ after the refusal", f.observation(f.lake, "a/"), &read)
			wantHeld(t, "after the refusal", f.everything(), held)
		})
	}
}

// testFiguresAcrossRegistrations changes what is registered and in use
// after a publication: registering a path keeps the figures complete, the
// new path owning none; unregistering one gives its own totals to the
// nearest registered path above it that has some, added together, passing
// over one that has none, as getUsage and analyzeInventory in the HTTP
// contract state; and putting another inventory in use leaves the figures
// incomplete with no own totals. A listing that is put in use by its own
// settlement (ListingSettlement.Use) does the same, in place of the one in
// use before.
func testFiguresAcrossRegistrations(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	f.publish()
	f.register(f.lake, "a/b/z/", storage.RegisterPathInput{}, at(3))
	f.register(f.lake, "n/", storage.RegisterPathInput{}, at(3))
	f.unregister(f.lake, "a/b/c/")
	f.unregister(f.lake, "n/m/")
	stored := f.stored("", false)
	if !stored.Complete {
		t.Errorf("StoredFigures after registrations and unregistrations is not complete")
	}
	// a/b/ adds own(4), a/b/c/'s, to own(3), and the root adds own(5),
	// n/m/'s, to own(1), passing over n/: each the newest of the two, and
	// their classes most bytes first.
	standard := func(objects int64) usage.OwnClass {
		return usage.OwnClass{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}}, Billable: 10 * objects}}
	}
	glacier := standard(4)
	glacier.Label = "GLACIER"
	wantSame(t, "own totals after registrations and unregistrations", stored.Own, map[string]usage.OwnFigures{
		"":     {Measure: usage.Measure{Objects: 6, Bytes: 60}, Newest: new(at(5)), NewestFiles: 1, Classes: []usage.OwnClass{standard(6)}},
		"a/":   own(2),
		"a/b/": {Measure: usage.Measure{Objects: 7, Bytes: 70}, Newest: new(at(4)), NewestFiles: 1, Classes: []usage.OwnClass{glacier, standard(3)}},
		"x/":   own(6),
	})

	other, _ := f.external(f.lake, "gs://inventories/lake", 2, 4)
	f.use(f.lake, other, 5)
	if stored := f.stored("", false); stored.Complete || len(stored.Own) != 0 || !same(stored.InventoryID, &other.ID) {
		t.Errorf("StoredFigures after another inventory was put in use = %s, want it incomplete with no own totals", format(stored))
	}

	t.Run("SettledWithItsUse", func(t *testing.T) {
		f := newFiguresRecord(t, s)
		f.publish()
		listing := f.running(f.lake, 3)
		listing.Result = listingResult(2, 4)
		use := useOf(f.lake, listing, 4)
		settled, read, err := f.settle(storage.ListingSettlement{ID: listing.ID, StorageID: f.lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(4), Result: listing.Result, Use: &use})
		if err != nil || !settled || !read.InUse {
			t.Fatalf("SettleListing = (%t, %v), reads %s; want it completed and in use", settled, err, format(read))
		}
		if previous := f.readInventory(f.listed.ID); previous.InUse {
			t.Errorf("the inventory in use before reads %s, want it not in use", format(previous))
		}
		stored := f.stored("", false)
		if stored.Complete || len(stored.Own) != 0 || !same(stored.InventoryID, &listing.ID) || stored.ManifestSHA256 != manifest(2) {
			t.Errorf("StoredFigures after the settlement = %s, want it incomplete with no own totals, of the listing settled", format(stored))
		}
		if source := f.source(); source.Complete || !same(source.Handle.InventoryID, &listing.ID) || source.Handle.ManifestSHA256 != manifest(2) {
			t.Errorf("FiguresSource after the settlement = %s, want it incomplete of the listing settled", format(source))
		}
	})
}

// testAutomaticRegistrations registers and unregisters folders by a
// publication (FiguresPublication.Register and Unregister): they are
// registered at its time by its method, the source lists them, the
// publication answers how many the storage has, and the reads of
// registered paths say so: RegisteredPathsUnder marks them, RegistrationPath
// names their method, and NearestRegisteredAncestor passes over them. A
// write of metadata makes one manual, so the source no longer lists it,
// and a later count that planned to remove it as automatic is refused as
// a change of the registrations, writing nothing; one still automatic is
// removed.
func testAutomaticRegistrations(t *testing.T, s *suite) {
	f := newFiguresRecord(t, s)
	source := f.source()
	paths := append(slices.Clone(source.Paths), "q/", "q/r/", "y/")
	publication := f.publication(source, paths)
	publication.Register = map[string]storage.RegistrationMethod{"q/": storage.RegisteredByObjectCount, "q/r/": storage.RegisteredAsParent, "y/": storage.RegisteredAsParent}
	if automatic, err := f.store.PublishFigures(f.ctx(), publication); err != nil || automatic != 3 {
		t.Fatalf("PublishFigures registering three = (%d, %v), want 3", automatic, err)
	}
	for path, method := range publication.Register {
		got, err := f.store.GetRegisteredPath(f.ctx(), f.lake.Owner(), path)
		if err != nil || got.RegistrationMethod != method || !got.RegisteredAt.Equal(at(5)) {
			t.Errorf("GetRegisteredPath(%s) = (%s, %v), want registered %s at %v", path, format(got), err, method, at(5))
		}
		state := f.state(f.lake, path)
		if named, how, err := f.store.RegistrationPath(f.ctx(), f.lake, state.RegistrationKey); err != nil || named != path || how != method {
			t.Errorf("RegistrationPath(%s) = (%q, %s, %v), want it, %s", path, named, how, err, method)
		}
	}
	under, err := f.store.RegisteredPathsUnder(f.ctx(), f.lake, "q/")
	wantSame(t, "RegisteredPathsUnder(q/) error", err, nil)
	wantSame(t, "RegisteredPathsUnder(q/)", under, []storage.RegisteredPathState{
		{Path: "q/", RegisteredAt: at(5), Automatic: true},
		{Path: "q/r/", RegisteredAt: at(5), Automatic: true},
	})
	if above, err := f.store.NearestRegisteredAncestor(f.ctx(), f.lake.Owner(), "q/r/s"); err != nil || above != "" {
		t.Errorf("NearestRegisteredAncestor(q/r/s) = (%q, %v), want the root, passing over q/r/ and q/", above, err)
	}
	// A refresh targeting an automatic registration as a registered path is
	// refused with ErrPathRecordNotFound and writes nothing.
	heldAuto := f.everything()
	autoRead := storage.PathRead{
		StorageID: f.lake,
		Path:      "q/",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(6),
		EndedAt:   at(6),
		Captured:  map[string]bool{"q/": true, "q/r/": true},
		Found:     map[string]storage.ObservationRecord{"q/": subtree(observation.KindPrefix, 6, 1, 10, nil, 1)},
	}
	_, err = f.store.PublishPathRefresh(f.ctx(), f.lake, autoRead)
	wantIs(t, "PublishPathRefresh targeting automatic registration q/", err, storage.ErrPathRecordNotFound)
	wantHeld(t, "after PublishPathRefresh targeting automatic registration q/", f.everything(), heldAuto)
	source = f.source()
	wantSame(t, "FiguresSource automatic", source.Automatic, publication.Register)
	if !source.Complete {
		t.Errorf("FiguresSource after registering automatically is not complete")
	}

	removal := f.publication(source, without(source.Paths, "q/", "q/r/", "y/"))
	removal.Unregister = []string{"q/", "q/r/", "y/"}
	f.register(f.lake, "y/", storage.RegisterPathInput{Tags: tags("team", "ops")}, at(6))
	if got := f.source().Automatic; !maps.Equal(got, map[string]storage.RegistrationMethod{"q/": storage.RegisteredByObjectCount, "q/r/": storage.RegisteredAsParent}) {
		t.Errorf("FiguresSource automatic after a tag write on y/ = %s, want q/ and q/r/", format(got))
	}
	held := f.everything()
	var changed *storage.FiguresChangedError
	if _, err := f.store.PublishFigures(f.ctx(), removal); !errors.As(err, &changed) || changed.Change != storage.FiguresRegistrationsChanged {
		t.Errorf("PublishFigures removing a promoted path = %v, want the registrations changed", err)
	}
	wantHeld(t, "after the refusal", f.everything(), held)

	source = f.source()
	removal = f.publication(source, without(source.Paths, "q/", "q/r/"))
	removal.Unregister = []string{"q/", "q/r/"}
	if automatic, err := f.store.PublishFigures(f.ctx(), removal); err != nil || automatic != 0 {
		t.Errorf("PublishFigures removing q/ and q/r/ = (%d, %v), want none left", automatic, err)
	}
	if got := f.registered(f.lake, "q/", "q/r/", "y/"); !same(got, []string{"y/"}) {
		t.Errorf("registered after the removal = %q, want y/ alone", got)
	}
	if got, err := f.store.GetRegisteredPath(f.ctx(), f.lake.Owner(), "y/"); err != nil || got.RegistrationMethod != storage.RegisteredManually {
		t.Errorf("GetRegisteredPath(y/) = (%s, %v), want it manual", format(got), err)
	}
}
