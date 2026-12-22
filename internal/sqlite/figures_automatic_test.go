// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// automaticPublication is publication for the paths the registrations
// leave: source's, less unregister, with register, by object count.
func (record figuresRecord) automaticPublication(t *testing.T, register, unregister []string) storage.FiguresPublication {
	t.Helper()
	source := record.source(t)
	left := storage.FiguresSource{Handle: source.Handle, Generation: source.Generation, Coverage: source.Coverage}
	for _, path := range source.Paths {
		if !slices.Contains(unregister, path) {
			left.Paths = append(left.Paths, path)
		}
	}
	left.Paths = append(left.Paths, register...)
	publication := record.publication(left)
	publication.Register = map[string]storage.RegistrationMethod{}
	for _, path := range register {
		publication.Register[path] = storage.RegisteredByObjectCount
	}
	publication.Unregister, publication.Planned, publication.RegisteredAt = unregister, source.Automatic, record.listed
	return publication
}

// A publication registers the folders it adds and unregisters those it
// removes in the write of the figures, which are then complete at the
// generation those leave; the source lists the automatic ones.
func TestPublishFiguresRegistersAutomatically(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"a/b/c/d/", "y/"}, nil)); err != nil {
		t.Fatal(err)
	}
	paths := []string{"", "a/", "a/b/", "a/b/c/", "a/b/c/d/", "x/", "y/"}
	wantStored(t, record, paths, paths, paths, true)
	want := map[string]storage.RegistrationMethod{"a/b/c/d/": storage.RegisteredByObjectCount, "y/": storage.RegisteredByObjectCount}
	if source := record.source(t); !maps.Equal(source.Automatic, want) {
		t.Errorf("automatic = %q", source.Automatic)
	}

	// A registration kept by another rule moves to it, unless a write of
	// metadata made it manual since: that one stays manual.
	removal := record.automaticPublication(t, nil, []string{"y/"})
	removal.Remethod = map[string]storage.RegistrationMethod{"a/b/c/d/": storage.RegisteredAsParent, "x/": storage.RegisteredAsParent}
	if left, err := record.store.PublishFigures(t.Context(), removal); err != nil || left != 1 {
		t.Fatalf("publication = (%d, %v), want it to leave 1 automatic registration", left, err)
	}
	paths = []string{"", "a/", "a/b/", "a/b/c/", "a/b/c/d/", "x/"}
	wantStored(t, record, paths, paths, paths, true)
	want = map[string]storage.RegistrationMethod{"a/b/c/d/": storage.RegisteredAsParent}
	if source := record.source(t); !maps.Equal(source.Automatic, want) {
		t.Errorf("automatic = %q, want %q", source.Automatic, want)
	}
}

// A publication that would unregister a path a write of metadata made a
// manual registration while it counted writes nothing, and says the
// registrations changed; so does one counted before a registration.
func TestPublishFiguresRefusesARemovalOfAPromotedPath(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"y/"}, nil)); err != nil {
		t.Fatal(err)
	}
	removal := record.automaticPublication(t, []string{"z/"}, []string{"y/"})
	registerTestPath(t, record.store, record.id, "y/", storage.RegisterPathInput{Tags: map[string]string{"team": "keep"}}, record.listed)

	var changed *storage.FiguresChangedError
	if _, err := record.store.PublishFigures(t.Context(), removal); !errors.As(err, &changed) || changed.Change != storage.FiguresRegistrationsChanged {
		t.Fatalf("PublishFigures = %v, want the registrations changed", err)
	}
	paths := []string{"", "a/", "a/b/", "a/b/c/", "x/", "y/"}
	if got := queryLines(t, record.store.db, "SELECT path FROM paths ORDER BY path"); !slices.Equal(got, paths) {
		t.Errorf("paths = %q, want %q", got, paths)
	}
	if source := record.source(t); len(source.Automatic) != 0 {
		t.Errorf("automatic = %q, want none", source.Automatic)
	}

	stale := record.automaticPublication(t, []string{"z/"}, nil)
	record.register(t, "w/")
	if _, err := record.store.PublishFigures(t.Context(), stale); !errors.As(err, &changed) || changed.Change != storage.FiguresRegistrationsChanged {
		t.Fatalf("PublishFigures = %v, want the registrations changed", err)
	}
	if got := queryLines(t, record.store.db, "SELECT path FROM paths WHERE path = 'z/'"); len(got) != 0 {
		t.Errorf("z/ registered by a refused publication")
	}
}

// A description, a tag or an attribute written on an automatic
// registration, or a request that registers it, makes it a manual one;
// removing them does not undo it, and Varve's own keys do not count.
func TestMetadataPromotesAnAutomaticRegistration(t *testing.T) {
	record := newFiguresRecord(t)
	folders := []string{"d/", "t/", "at/", "r/", "v/", "rawd/", "rawt/", "rawa/"}
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, folders, nil)); err != nil {
		t.Fatal(err)
	}
	// Either method is promoted alike.
	execAll(t, record.store.db, "UPDATE paths SET registration_method = 'parent' WHERE path IN ('t/', 'r/', 'rawa/')")
	ctx, now := t.Context(), record.listed
	registerTestPath(t, record.store, record.id, "d/", storage.RegisterPathInput{Description: new("a run")}, now)
	registerTestPath(t, record.store, record.id, "d/", storage.RegisterPathInput{ClearDescription: true, OnlyIfRegistered: true}, now)
	registerTestPath(t, record.store, record.id, "at/", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"n": 1.0}}, now)
	registerTestPath(t, record.store, record.id, "t/", storage.RegisterPathInput{Tags: map[string]string{"team": "keep"}}, now)
	registerTestPath(t, record.store, record.id, "r/", storage.RegisterPathInput{}, now)
	execAll(t, record.store.db, "INSERT INTO path_tags (storage_pk, path, key, value) SELECT storage_pk, 'v/', 'varve.kind', 'x' FROM storage_resources")
	// Any writer, not only these, promotes: the record's triggers do it.
	execAll(t, record.store.db, "UPDATE paths SET description = 'raw' WHERE path = 'rawd/'")
	execAll(t, record.store.db, "INSERT INTO path_tags (storage_pk, path, key, value) SELECT storage_pk, 'rawt/', 'team', 'x' FROM storage_resources")
	execAll(t, record.store.db, "INSERT INTO path_attributes (storage_pk, path, key, value_json) SELECT storage_pk, 'rawa/', 'n', '1' FROM storage_resources")

	if got := queryLines(t, record.store.db, "SELECT path FROM paths WHERE registration_method <> 'manual' ORDER BY path"); !slices.Equal(got, []string{"v/"}) {
		t.Errorf("automatic = %q, want only v/", got)
	}
	registered, err := record.store.GetRegisteredPath(ctx, record.id.Owner(), "v/")
	if err != nil || registered.RegistrationMethod != storage.RegisteredByObjectCount {
		t.Errorf("v/ = %+v, %v; want registered by object count", registered, err)
	}

	// The record holds only the methods it knows.
	if _, err := record.store.db.ExecContext(ctx, "UPDATE paths SET registration_method = 'discovery' WHERE path = 'v/'"); err == nil {
		t.Error("the record took a method it does not know")
	}
}

// A relink drops the automatic registrations under its path and at or
// under its target, and moves the path itself as a manual registration.
// A relink does not take an automatic registration as its path: it is a
// folder that is not registered, and stays.
func TestRelinkDropsAutomaticRegistrations(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"x/in/", "b/", "b/c/"}, nil)); err != nil {
		t.Fatal(err)
	}
	named := storage.NamedStorage{ID: record.id}
	if _, err := record.store.RelinkSources(t.Context(), named, "b/"); !errors.Is(err, storage.ErrPathRecordNotFound) {
		t.Errorf("relink sources of the automatic b/: %v, want it not registered", err)
	}
	sources, err := record.store.RelinkSources(t.Context(), named, "x/")
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources = %+v, %v; want x/ alone", sources, err)
	}
	if _, err := record.store.RelinkPath(t.Context(), named, []storage.RelinkMove{{From: "x/", To: "b/"}}, record.listed, func([]storage.RelinkSource) error { return nil }); err != nil {
		t.Fatal(err)
	}
	paths := []string{"", "a/", "a/b/", "a/b/c/", "b/"}
	if got := queryLines(t, record.store.db, "SELECT path FROM paths ORDER BY path"); !slices.Equal(got, paths) {
		t.Errorf("paths = %q, want %q", got, paths)
	}
	if got := queryLines(t, record.store.db, "SELECT path FROM paths WHERE registration_method <> 'manual'"); len(got) != 0 {
		t.Errorf("automatic = %q", got)
	}

	// The figures stay complete: x/ and the registrations dropped give
	// their own objects to the root, and b/ has none.
	counted := []string{"", "a/", "a/b/", "a/b/c/"}
	wantStored(t, record, counted, counted, counted, true)
	if got := queryLines(t, record.store.db, "SELECT own_file_count FROM paths WHERE path = ''"); !slices.Equal(got, []string{"5"}) {
		t.Errorf("own files of the root = %q, want its own and those of x/, x/in/, b/ and b/c/", got)
	}
}

// Unregistering an automatic registration removes it as it removes a
// manual one with no metadata, without force: a folder registered as the
// parent of a manual registration goes, the manual one under it stays,
// and its own objects go to the registered path above it, so that the
// figures stay complete.
func TestUnregisterRemovesAnAutomaticRegistration(t *testing.T) {
	record := newFiguresRecord(t)
	record.register(t, "y/m/")
	publication := record.automaticPublication(t, []string{"y/"}, nil)
	publication.Register["y/"] = storage.RegisteredAsParent
	if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
		t.Fatal(err)
	}

	state, err := record.store.UnregisterPath(t.Context(), storage.NamedStorage{ID: record.id}, "y/", false, func(storage.MetadataState) error { return nil })
	if err != nil || state.Registration == nil || state.Registration.RegistrationMethod != storage.RegisteredAsParent {
		t.Fatalf("unregister the automatic y/ = %+v, %v; want it removed", state.Registration, err)
	}
	paths := []string{"", "a/", "a/b/", "a/b/c/", "x/", "y/m/"}
	if got := queryLines(t, record.store.db, "SELECT path FROM paths ORDER BY path"); !slices.Equal(got, paths) {
		t.Errorf("paths = %q, want %q", got, paths)
	}
	wantStored(t, record, paths, paths, paths, true)
	if got := queryLines(t, record.store.db, "SELECT own_file_count FROM paths WHERE path = ''"); !slices.Equal(got, []string{"2"}) {
		t.Errorf("own files of the root = %q, want its own and those of y/", got)
	}
}
