// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

func (record bucketRecord) refreshInto(t *testing.T, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	return refreshInto(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, path, options)
}

func (record bucketRecord) metadata(t *testing.T) reader.Metadata {
	t.Helper()
	handle := record.Handle(t)
	return swathtest.OpenSnapshot(t, handle.Location, handle.ManifestSHA256).Metadata()
}

func storedObservation(t *testing.T, store storage.RefreshRepository, id extid.StorageID, path string) storage.ObservationRecord {
	t.Helper()
	row, err := store.GetRegisteredPath(t.Context(), id.Owner(), path)
	if err != nil {
		t.Fatalf("GetRegisteredPath(%q): %v", path, err)
	}
	if row.Observation == nil {
		t.Fatalf("path %q has no stored observation", path)
	}
	return *row.Observation
}

func findPreparedAncestor(t *testing.T, update *storage.InventoryVersionUpdate, path string) storage.AncestorObservation {
	t.Helper()
	if update == nil {
		t.Fatalf("expected prepared version update, got nil")
	}
	for _, ancestor := range update.Ancestors {
		if ancestor.Path == path {
			return ancestor
		}
	}
	t.Fatalf("prepared version update has no ancestor %q (have %+v)", path, update.Ancestors)
	return storage.AncestorObservation{}
}

func refreshedWindow(t *testing.T, metadata reader.Metadata, keyPrefix string) (time.Time, time.Time) {
	t.Helper()
	for _, r := range metadata.RefreshedRanges {
		if string(r.StartKey) == keyPrefix {
			return storage.Instant(r.ListingStartedAt), storage.Instant(r.ListingFinishedAt)
		}
	}
	t.Fatalf("metadata has no RefreshedRange starting at %q (have %+v)", keyPrefix, metadata.RefreshedRanges)
	return time.Time{}, time.Time{}
}

func waitNextInstant(after time.Time) {
	cut := storage.Instant(after)
	for !storage.Instant(time.Now()).After(cut) {
		runtime.Gosched()
	}
}

func assertWindowEqual(t *testing.T, label string, gotFrom *time.Time, gotAt time.Time, wantFrom, wantAt time.Time) {
	t.Helper()
	if gotFrom == nil || !gotFrom.Equal(wantFrom) || !gotAt.Equal(wantAt) {
		t.Fatalf("%s window = [%v, %v], want [%v, %v]", label, gotFrom, gotAt, wantFrom, wantAt)
	}
}

// TestRangeVersionAncestorWindowPreservesFresherParent verifies W2 end-to-end
// with real Swath datasets on both Filesystem and Bucket: after a base listing
// at T0 and a live parent read at T1, child refreshes at T2 and T3 prepare
// ancestor windows [T0, T2] and [T0, T3], so the fresher parent live read at
// [T1, T1] survives both child refreshes.
func TestRangeVersionAncestorWindowPreservesFresherParent(t *testing.T) {
	t.Run("filesystem", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.Write(t, "data/sub2/d.txt", 9)
		record.Register(t, "data/sub", false)
		record.Register(t, "data/sub2", false)
		record.Current = record.List(t)

		inUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || inUse.ListingStartedAt == nil || inUse.ListingFinishedAt == nil {
			t.Fatalf("inventory in use = (%+v, %t, %v)", inUse, ok, err)
		}
		t0Start := storage.Instant(*inUse.ListingStartedAt)

		waitNextInstant(time.Now())
		// MaxEntries disables range capture so the live read records [T1, T1]
		// on "data" without replacing the inventory's data/ range.
		limit := int64(100)
		liveParent := record.refreshInto(t, "data", refreshOptions{request: storage.PathRefreshRequest{MaxEntries: &limit}})
		if liveParent.Version != nil {
			t.Fatalf("bounded live read of data unexpectedly prepared a version")
		}
		parentT1 := storedObservation(t, record.Lister.Store, record.ID, "data")
		if parentT1.Source != storage.ObservationSourceLive || parentT1.ObservedFrom == nil || !parentT1.ObservedFrom.After(t0Start) {
			t.Fatalf("parent after live read = %+v, want live with ObservedFrom > %v", parentT1, t0Start)
		}

		waitNextInstant(time.Now())
		record.Write(t, "data/sub/new1.txt", 11)
		child1 := record.refreshInto(t, "data/sub", refreshOptions{})
		if child1.Version == nil || !child1.Version.FoundBelow {
			t.Fatalf("child1 version = %+v, want non-nil with FoundBelow=true", child1.Version)
		}
		_, t2End := refreshedWindow(t, record.metadata(t), "data/sub/")
		anc1 := findPreparedAncestor(t, child1.Version, "data")
		assertWindowEqual(t, "ancestor data after child1", anc1.Record.ObservedFrom, anc1.Record.ObservedAt, t0Start, t2End)

		afterChild1 := storedObservation(t, record.Lister.Store, record.ID, "data")
		if afterChild1.Source != storage.ObservationSourceLive || afterChild1.ObservedFrom == nil ||
			!afterChild1.ObservedFrom.Equal(*parentT1.ObservedFrom) || !afterChild1.ObservedAt.Equal(parentT1.ObservedAt) {
			t.Fatalf("parent after child1 = %+v, want live [%v, %v] preserved", afterChild1, parentT1.ObservedFrom, parentT1.ObservedAt)
		}

		waitNextInstant(time.Now())
		record.Write(t, "data/sub2/new2.txt", 13)
		child2 := record.refreshInto(t, "data/sub2", refreshOptions{})
		if child2.Version == nil || !child2.Version.FoundBelow {
			t.Fatalf("child2 version = %+v, want non-nil with FoundBelow=true", child2.Version)
		}
		_, t3End := refreshedWindow(t, record.metadata(t), "data/sub2/")
		anc2 := findPreparedAncestor(t, child2.Version, "data")
		assertWindowEqual(t, "ancestor data after child2", anc2.Record.ObservedFrom, anc2.Record.ObservedAt, t0Start, t3End)

		afterChild2 := storedObservation(t, record.Lister.Store, record.ID, "data")
		if afterChild2.Source != storage.ObservationSourceLive || afterChild2.ObservedFrom == nil ||
			!afterChild2.ObservedFrom.Equal(*parentT1.ObservedFrom) || !afterChild2.ObservedAt.Equal(parentT1.ObservedAt) {
			t.Fatalf("parent after child2 = %+v, want live [%v, %v] preserved", afterChild2, parentT1.ObservedFrom, parentT1.ObservedAt)
		}
	})

	t.Run("bucket", func(t *testing.T) {
		objects := map[string]testobjectstore.Object{
			"a/keep":  {Size: 10, Class: "STANDARD"},
			"a/b/one": {Size: 20, Class: "STANDARD"},
			"a/c/one": {Size: 30, Class: "STANDARD"},
			"other/x": {Size: 40, Class: "STANDARD"},
		}
		record := newBucketRecord(t, objects, "a/", "a/b/", "a/c/", "other/")

		inUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || inUse.ListingStartedAt == nil || inUse.ListingFinishedAt == nil {
			t.Fatalf("inventory in use = (%+v, %t, %v)", inUse, ok, err)
		}
		t0Start := storage.Instant(*inUse.ListingStartedAt)

		waitNextInstant(time.Now())
		limit := int64(100)
		liveParent := record.refreshInto(t, "a/", refreshOptions{request: storage.PathRefreshRequest{MaxEntries: &limit}})
		if liveParent.Version != nil {
			t.Fatalf("bounded live read of a/ unexpectedly prepared a version")
		}
		parentT1 := storedObservation(t, record.Lister.Store, record.ID, "a/")
		if parentT1.Source != storage.ObservationSourceLive || parentT1.ObservedFrom == nil || !parentT1.ObservedFrom.After(t0Start) {
			t.Fatalf("parent after live read = %+v, want live with ObservedFrom > %v", parentT1, t0Start)
		}

		waitNextInstant(time.Now())
		record.Store.Put("a/b/two", 25, "STANDARD")
		child1 := record.refreshInto(t, "a/b/", refreshOptions{})
		if child1.Version == nil || !child1.Version.FoundBelow {
			t.Fatalf("child1 version = %+v, want non-nil with FoundBelow=true", child1.Version)
		}
		_, t2End := refreshedWindow(t, record.metadata(t), "a/b/")
		anc1 := findPreparedAncestor(t, child1.Version, "a/")
		assertWindowEqual(t, "ancestor a/ after child1", anc1.Record.ObservedFrom, anc1.Record.ObservedAt, t0Start, t2End)

		afterChild1 := storedObservation(t, record.Lister.Store, record.ID, "a/")
		if afterChild1.Source != storage.ObservationSourceLive || afterChild1.ObservedFrom == nil ||
			!afterChild1.ObservedFrom.Equal(*parentT1.ObservedFrom) || !afterChild1.ObservedAt.Equal(parentT1.ObservedAt) {
			t.Fatalf("parent after child1 = %+v, want live [%v, %v] preserved", afterChild1, parentT1.ObservedFrom, parentT1.ObservedAt)
		}

		waitNextInstant(time.Now())
		record.Store.Put("a/c/two", 35, "STANDARD")
		child2 := record.refreshInto(t, "a/c/", refreshOptions{})
		if child2.Version == nil || !child2.Version.FoundBelow {
			t.Fatalf("child2 version = %+v, want non-nil with FoundBelow=true", child2.Version)
		}
		_, t3End := refreshedWindow(t, record.metadata(t), "a/c/")
		anc2 := findPreparedAncestor(t, child2.Version, "a/")
		assertWindowEqual(t, "ancestor a/ after child2", anc2.Record.ObservedFrom, anc2.Record.ObservedAt, t0Start, t3End)

		afterChild2 := storedObservation(t, record.Lister.Store, record.ID, "a/")
		if afterChild2.Source != storage.ObservationSourceLive || afterChild2.ObservedFrom == nil ||
			!afterChild2.ObservedFrom.Equal(*parentT1.ObservedFrom) || !afterChild2.ObservedAt.Equal(parentT1.ObservedAt) {
			t.Fatalf("parent after child2 = %+v, want live [%v, %v] preserved", afterChild2, parentT1.ObservedFrom, parentT1.ObservedAt)
		}
	})
}

// TestRangeVersionFoundBelowAndStaleAbsentParent verifies W3 end-to-end with
// real Swath datasets: an empty/absent child refresh sets FoundBelow=false and
// never resurrects a deleted parent, while a non-empty Bucket child refresh
// (registered or unregistered) or an existing Filesystem child directory (even
// empty) sets FoundBelow=true and replaces a stale absent parent.
func TestRangeVersionFoundBelowAndStaleAbsentParent(t *testing.T) {
	t.Run("bucket empty child refresh does not resurrect deleted parent", func(t *testing.T) {
		objects := map[string]testobjectstore.Object{
			"p/keep":  {Size: 10, Class: "STANDARD"},
			"p/x/old": {Size: 20, Class: "STANDARD"},
			"other/z": {Size: 30, Class: "STANDARD"},
		}
		record := newBucketRecord(t, objects, "p/", "p/x/")

		waitNextInstant(time.Now())
		record.Store.Remove("p/keep", "p/x/old")
		limit := int64(100)
		record.refreshInto(t, "p/", refreshOptions{request: storage.PathRefreshRequest{MaxEntries: &limit}})
		if got := storedObservation(t, record.Lister.Store, record.ID, "p/"); got.Kind != observation.KindAbsent {
			t.Fatalf("p/ after live delete check = %s, want absent", got.Kind)
		}

		waitNextInstant(time.Now())
		child := record.refreshInto(t, "p/x/", refreshOptions{})
		if child.Version == nil {
			t.Fatal("empty child refresh prepared no version")
		}
		if child.Version.FoundBelow {
			t.Fatalf("empty bucket child refresh set FoundBelow=true, want false")
		}
		if got := storedObservation(t, record.Lister.Store, record.ID, "p/"); got.Kind != observation.KindAbsent {
			t.Fatalf("p/ after empty child refresh = %s, want absent (deleted parent must not resurrect)", got.Kind)
		}
	})

	t.Run("bucket non-empty child refresh replaces stale absent parent", func(t *testing.T) {
		for _, registerChild := range []bool{true, false} {
			name := "registered"
			if !registerChild {
				name = "unregistered"
			}
			t.Run(name, func(t *testing.T) {
				objects := map[string]testobjectstore.Object{
					"p/keep":  {Size: 10, Class: "STANDARD"},
					"other/z": {Size: 30, Class: "STANDARD"},
				}
				registered := []string{"p/"}
				if registerChild {
					registered = append(registered, "p/x/")
				}
				record := newBucketRecord(t, objects, registered...)

				waitNextInstant(time.Now())
				record.Store.Remove("p/keep")
				limit := int64(100)
				record.refreshInto(t, "p/", refreshOptions{request: storage.PathRefreshRequest{MaxEntries: &limit}})
				if got := storedObservation(t, record.Lister.Store, record.ID, "p/"); got.Kind != observation.KindAbsent {
					t.Fatalf("p/ after live delete check = %s, want absent", got.Kind)
				}

				waitNextInstant(time.Now())
				record.Store.Put("p/x/reborn", 42, "STANDARD")
				child := record.refreshInto(t, "p/x/", refreshOptions{})
				if child.Version == nil {
					t.Fatal("non-empty child refresh prepared no version")
				}
				if !child.Version.FoundBelow {
					t.Fatalf("non-empty bucket child refresh set FoundBelow=false, want true")
				}
				if got := storedObservation(t, record.Lister.Store, record.ID, "p/"); got.Kind != observation.KindPrefix {
					t.Fatalf("p/ after non-empty child refresh = %s, want prefix", got.Kind)
				}
			})
		}
	})

	t.Run("filesystem absent child keeps parent absent while empty existing child replaces stale absent parent", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.Register(t, "data/sub", false)
		record.Current = record.List(t)

		waitNextInstant(time.Now())
		if err := os.RemoveAll(filepath.Join(record.Work, "data")); err != nil {
			t.Fatal(err)
		}
		limit := int64(100)
		record.refreshInto(t, "data", refreshOptions{request: storage.PathRefreshRequest{MaxEntries: &limit}})
		if got := storedObservation(t, record.Lister.Store, record.ID, "data"); got.Kind != observation.KindAbsent {
			t.Fatalf("data after live delete check = %s, want absent", got.Kind)
		}

		waitNextInstant(time.Now())
		// Recreate parent "data" without "data/sub" so Swath writes an absent
		// version for "data/sub" while "data" still holds its T1 absent record.
		if err := os.MkdirAll(filepath.Join(record.Work, "data"), 0o755); err != nil {
			t.Fatal(err)
		}
		absentChild := record.refreshInto(t, "data/sub", refreshOptions{})
		if absentChild.Version == nil {
			t.Fatal("absent child refresh prepared no version")
		}
		if absentChild.Version.FoundBelow {
			t.Fatalf("absent filesystem child refresh set FoundBelow=true, want false")
		}
		if got := storedObservation(t, record.Lister.Store, record.ID, "data"); got.Kind != observation.KindAbsent {
			t.Fatalf("data after absent child refresh = %s, want absent", got.Kind)
		}

		waitNextInstant(time.Now())
		if err := os.MkdirAll(filepath.Join(record.Work, "data", "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		emptyDirChild := record.refreshInto(t, "data/sub", refreshOptions{})
		if emptyDirChild.Version == nil {
			t.Fatal("empty dir child refresh prepared no version")
		}
		if !emptyDirChild.Version.FoundBelow {
			t.Fatalf("existing empty filesystem child dir set FoundBelow=false, want true")
		}
		if got := storedObservation(t, record.Lister.Store, record.ID, "data"); got.Kind != observation.KindDirectory {
			t.Fatalf("data after empty existing child dir refresh = %s, want directory", got.Kind)
		}
	})
}

// TestReadInventoryWithRefreshedRangesComputesPerPathWindows verifies that
// reading from a merged inventory carrying RefreshedRanges assigns each path
// its honest observation window: [T2, T2] inside the refreshed range, [T0, T2]
// on ancestors, and [T0, T0] on untouched siblings, across both ReadInventory
// and first observation on registration (ObserveFirst).
func TestReadInventoryWithRefreshedRangesComputesPerPathWindows(t *testing.T) {
	t.Run("filesystem", func(t *testing.T) {
		record := newVersionedRecord(t)
		record.Register(t, "data/sub", false)
		record.Register(t, "other", false)
		record.Current = record.List(t)

		baseInUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || baseInUse.ListingStartedAt == nil || baseInUse.ListingFinishedAt == nil {
			t.Fatalf("base inventory in use = (%+v, %t, %v)", baseInUse, ok, err)
		}
		t0Start := storage.Instant(*baseInUse.ListingStartedAt)
		t0End := storage.Instant(*baseInUse.ListingFinishedAt)

		waitNextInstant(time.Now())
		record.Write(t, "data/sub/added.txt", 17)
		refreshed := record.refreshInto(t, "data/sub", refreshOptions{})
		if refreshed.Version == nil {
			t.Fatal("child refresh prepared no version")
		}
		t2Start, t2End := refreshedWindow(t, record.metadata(t), "data/sub/")

		inUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || inUse.Handle == nil {
			t.Fatalf("merged inventory in use = (%+v, %t, %v)", inUse, ok, err)
		}
		resolver := listingread.NewTestRefreshResolver(t, record.Lister.Store, record.limits, nil, nil, nil)
		refresher := storage.NewRefresher(record.Lister.Store, resolver, record.Lister.Backend.Service, nil)

		read, err := refresher.ReadInventory(t.Context(), record.ID, "", inUse, *inUse.Handle)
		if err != nil {
			t.Fatalf("ReadInventory: %v", err)
		}
		assertWindowEqual(t, "ReadInventory data/sub", read.PathWindows["data/sub"].From, read.PathWindows["data/sub"].At, t2Start, t2End)
		assertWindowEqual(t, "ReadInventory data", read.PathWindows["data"].From, read.PathWindows["data"].At, t0Start, t2End)
		assertWindowEqual(t, "ReadInventory root", read.PathWindows[""].From, read.PathWindows[""].At, t0Start, t2End)
		assertWindowEqual(t, "ReadInventory other", read.PathWindows["other"].From, read.PathWindows["other"].At, t0Start, t0End)

		// Register a brand-new path inside the refreshed range and observe it
		// from the merged inventory: it must inherit [T2, T2].
		results, err := record.Lister.Store.ApplyRegistrationsAtomically(t.Context(), record.ID, []storage.RegistrationWrite{{Path: "data/sub/added.txt"}}, time.Now().UTC())
		if err != nil || len(results) != 1 {
			t.Fatalf("register data/sub/added.txt = (%+v, %v)", results, err)
		}
		first, err := refresher.ObserveFirst(t.Context(), record.ID, "data/sub/added.txt", results[0].State.RegistrationKey, false)
		if err != nil || first == nil {
			t.Fatalf("ObserveFirst(data/sub/added.txt) = (%+v, %v)", first, err)
		}
		assertWindowEqual(t, "ObserveFirst data/sub/added.txt", first.ObservedFrom, first.ObservedAt, t2Start, t2End)

		// RefreshNamed on a merged Filesystem inventory must preserve per-path
		// windows for both refreshed subtrees and ancestors (Astra P2-1).
		invRecord, err := record.Lister.Store.GetInventoryRecord(t.Context(), inUse.ID)
		if err != nil {
			t.Fatalf("GetInventoryRecord: %v", err)
		}
		named := storage.NamedListing{Inventory: storage.UsableInventory{Record: invRecord}, Location: inUse.Handle.Location}
		if _, err := refresher.RefreshNamed(t.Context(), record.ID, "data/sub", named, false); err != nil {
			t.Fatalf("RefreshNamed(data/sub): %v", err)
		}
		namedObs := storedObservation(t, record.Lister.Store, record.ID, "data/sub")
		assertWindowEqual(t, "RefreshNamed data/sub", namedObs.ObservedFrom, namedObs.ObservedAt, t2Start, t2End)
	})

	t.Run("bucket", func(t *testing.T) {
		objects := map[string]testobjectstore.Object{
			"a/keep":  {Size: 10, Class: "STANDARD"},
			"a/b/one": {Size: 20, Class: "STANDARD"},
			"other/x": {Size: 30, Class: "STANDARD"},
		}
		record := newBucketRecord(t, objects, "a/", "a/b/", "other/")

		baseInUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || baseInUse.ListingStartedAt == nil || baseInUse.ListingFinishedAt == nil {
			t.Fatalf("base inventory in use = (%+v, %t, %v)", baseInUse, ok, err)
		}
		t0Start := storage.Instant(*baseInUse.ListingStartedAt)
		t0End := storage.Instant(*baseInUse.ListingFinishedAt)

		waitNextInstant(time.Now())
		record.Store.Put("a/b/added", 25, "STANDARD")
		refreshed := record.refreshInto(t, "a/b/", refreshOptions{})
		if refreshed.Version == nil {
			t.Fatal("child refresh prepared no version")
		}
		t2Start, t2End := refreshedWindow(t, record.metadata(t), "a/b/")

		inUse, ok, err := record.Lister.Store.InventoryInUse(t.Context(), record.ID)
		if err != nil || !ok || inUse.Handle == nil {
			t.Fatalf("merged inventory in use = (%+v, %t, %v)", inUse, ok, err)
		}
		resolver := listingread.NewTestRefreshResolver(t, record.Lister.Store, record.limits, nil, nil, nil)
		refresher := storage.NewRefresher(record.Lister.Store, resolver, record.Lister.Backend.Service, nil)

		read, err := refresher.ReadInventory(t.Context(), record.ID, "", inUse, *inUse.Handle)
		if err != nil {
			t.Fatalf("ReadInventory: %v", err)
		}
		assertWindowEqual(t, "ReadInventory a/b/", read.PathWindows["a/b/"].From, read.PathWindows["a/b/"].At, t2Start, t2End)
		assertWindowEqual(t, "ReadInventory a/", read.PathWindows["a/"].From, read.PathWindows["a/"].At, t0Start, t2End)
		assertWindowEqual(t, "ReadInventory root", read.PathWindows[""].From, read.PathWindows[""].At, t0Start, t2End)
		assertWindowEqual(t, "ReadInventory other/", read.PathWindows["other/"].From, read.PathWindows["other/"].At, t0Start, t0End)

		// Register a brand-new object inside the refreshed prefix and observe
		// it from the merged inventory: it must inherit [T2, T2].
		results, err := record.Lister.Store.ApplyRegistrationsAtomically(t.Context(), record.ID, []storage.RegistrationWrite{{Path: "a/b/added"}}, time.Now().UTC())
		if err != nil || len(results) != 1 {
			t.Fatalf("register a/b/added = (%+v, %v)", results, err)
		}
		first, err := refresher.ObserveFirst(t.Context(), record.ID, "a/b/added", results[0].State.RegistrationKey, false)
		if err != nil || first == nil {
			t.Fatalf("ObserveFirst(a/b/added) = (%+v, %v)", first, err)
		}
		assertWindowEqual(t, "ObserveFirst a/b/added", first.ObservedFrom, first.ObservedAt, t2Start, t2End)

		// PrepareInventoryUse.ReadMore must also populate per-path windows (Astra P2-1).
		invRecord, err := record.Lister.Store.GetInventoryRecord(t.Context(), inUse.ID)
		if err != nil {
			t.Fatalf("GetInventoryRecord: %v", err)
		}
		use, err := refresher.PrepareInventoryUse(t.Context(), storage.UsableInventory{Record: invRecord}, inUse.Handle.Location)
		if err != nil || use.ReadMore == nil {
			t.Fatalf("PrepareInventoryUse = (%+v, %v)", use, err)
		}
		more, err := use.ReadMore(t.Context(), []string{"a/b/added", "a/b/absent-key"})
		if err != nil {
			t.Fatalf("ReadMore: %v", err)
		}
		assertWindowEqual(t, "ReadMore a/b/added", more.PathWindows["a/b/added"].From, more.PathWindows["a/b/added"].At, t2Start, t2End)
		assertWindowEqual(t, "ReadMore a/b/absent-key", more.PathWindows["a/b/absent-key"].From, more.PathWindows["a/b/absent-key"].At, t2Start, t2End)

		// AnalyzeInventory on a merged Bucket inventory must date refreshed
		// prefixes using their surviving-range windows rather than the base
		// listing (Astra P2-2).
		if _, err := record.Lister.Backend.Service.AnalyzeInventory(t.Context(), record.ID, storage.FiguresOptions{RegisterMinObjects: 1}); err != nil {
			t.Fatalf("AnalyzeInventory: %v", err)
		}
		analyzedChild := storedObservation(t, record.Lister.Store, record.ID, "a/b/")
		assertWindowEqual(t, "AnalyzeInventory a/b/", analyzedChild.ObservedFrom, analyzedChild.ObservedAt, t2Start, t2End)
		analyzedParent := storedObservation(t, record.Lister.Store, record.ID, "a/")
		assertWindowEqual(t, "AnalyzeInventory a/", analyzedParent.ObservedFrom, analyzedParent.ObservedAt, t0Start, t2End)
	})
}
