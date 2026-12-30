// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// heldPublication holds the first refresh publication, after its read,
// until resume is closed.
type heldPublication struct {
	*storesqlite.Store
	once   sync.Once
	ready  chan storage.PathRead
	resume chan struct{}
}

func (store *heldPublication) PublishPathRefresh(ctx context.Context, id extid.StorageID, read storage.PathRead) (storage.PathRefreshResult, error) {
	store.once.Do(func() {
		store.ready <- read
		<-store.resume
	})
	return store.Store.PublishPathRefresh(ctx, id, read)
}

// versionedInventory reads each path as a directory holding the files its
// manifest names, and records the manifests it was read at.
type versionedInventory struct {
	storage.RefreshResolver
	mu    sync.Mutex
	files map[string]int64
	reads []string
}

func (resolver *versionedInventory) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return nil, errors.New("the test binds no live observer")
}

func (resolver *versionedInventory) ResolveInventory(_ context.Context, _ extid.StorageID, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	resolver.reads = append(resolver.reads, handle.ManifestSHA256)
	return versionedRead{files: resolver.files[handle.ManifestSHA256], at: handle.PublishedAt}, nil
}

type versionedRead struct {
	files int64
	at    time.Time
}

func (read versionedRead) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = directoryObservation(path, read.at)
		results[index].Result.Stats = &observation.Stats{Count: read.files, Bytes: read.files}
	}
	return results, nil
}

// TestRefreshFromAReplacedVersionReadsTheCurrentOne holds a refresh of
// parent from the inventory in use after it read version A, publishes
// version B settling parent at the same time, and lets the held refresh
// publish: it must not put A's figures over B's, but read B and publish
// that.
func TestRefreshFromAReplacedVersionReadsTheCurrentOne(t *testing.T) {
	ctx := t.Context()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	listed := fixture.now.Add(-time.Hour)
	inventory := extid.Payload{1}
	versionA := putInUse(t, fixture.store, importedListing(fixture.id, inventory, listed)).ManifestSHA256
	versionB := "b" + versionA[1:]
	for _, path := range []string{"parent", "parent/folder"} {
		if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: path}}, listed.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	held := &heldPublication{Store: fixture.store, ready: make(chan storage.PathRead, 1), resume: make(chan struct{})}
	resolver := &versionedInventory{files: map[string]int64{versionA: 2, versionB: 3}}
	clock := func() time.Time { return fixture.now }
	refresher := storage.NewRefresher(held, resolver, teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

	done := make(chan struct{})
	var result storage.PathRefreshResult
	var refreshErr error
	go func() {
		defer close(done)
		result, refreshErr = refresher.RefreshPath(ctx, fixture.id, "parent", storage.PathRefreshRequest{Source: new(storage.EntrySourceInventory), ExpectedInventoryID: &inventory})
	}()
	resume := sync.OnceFunc(func() { close(held.resume) })
	defer func() {
		resume()
		<-done
	}()

	var read storage.PathRead
	select {
	case read = <-held.ready:
	case <-done:
		t.Fatalf("refresh returned before it published: %v", refreshErr)
	}
	if read.Run != versionA || read.Found["parent"].Stats.Count != 2 {
		t.Fatalf("held read = %+v, want parent's 2 files at version A", read)
	}

	// The new version settles parent at the time the held read ended.
	directory := func(count int64) storage.ObservationRecord {
		return storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: count, Bytes: count, SizeBytes: &count}}
	}
	update := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: versionA},
		ManifestSHA256: versionB,
		PublishedAt:    read.EndedAt,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: fixture.id,
			Path:      "parent/folder",
			BeganAt:   read.EndedAt,
			EndedAt:   read.EndedAt,
			Captured:  map[string]bool{"parent/folder": true},
			Found:     map[string]storage.ObservationRecord{"parent/folder": directory(3)},
		},
		Ancestors: []storage.AncestorObservation{{Path: "parent", Record: directory(3)}, {Path: "", Record: directory(3)}},
	}
	if _, err := fixture.store.PublishInventoryVersion(ctx, fixture.id, update); err != nil {
		t.Fatal(err)
	}

	resume()
	<-done
	if refreshErr != nil {
		t.Fatal(refreshErr)
	}
	if result.InventoryID == nil || *result.InventoryID != inventory || result.UpdatedCount == 0 {
		t.Fatalf("refresh = %+v, want it published from the inventory", result)
	}
	parent, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "parent")
	if err != nil || parent.Observation == nil || parent.Observation.Stats == nil {
		t.Fatalf("parent = (%+v, %v)", parent, err)
	}
	if parent.Observation.Run != versionB || parent.Observation.Stats.Count != 3 {
		t.Fatalf("parent = %d files at %s, want 3 files at version B", parent.Observation.Stats.Count, parent.Observation.Run)
	}
	if len(resolver.reads) != 2 || resolver.reads[1] != versionB {
		t.Fatalf("versions read = %v, want A and then B", resolver.reads)
	}
}

// movedBeforeOpen is versionedInventory whose first open finds its
// version gone: before it answers, the record moves to the next version
// (move), and the open is ErrInventoryVersionChanged, as the inventory
// browser answers when the manifest it was asked for was removed.
type movedBeforeOpen struct {
	*versionedInventory
	move func()
	once sync.Once
}

func (resolver *movedBeforeOpen) ResolveInventory(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	moved := false
	resolver.once.Do(func() {
		resolver.move()
		moved = true
	})
	if moved {
		resolver.mu.Lock()
		resolver.reads = append(resolver.reads, handle.ManifestSHA256)
		resolver.mu.Unlock()
		return nil, storage.ErrInventoryVersionChanged
	}
	return resolver.versionedInventory.ResolveInventory(ctx, id, binding, handle)
}

// TestRefreshFromAVersionGoneBeforeItOpenedReadsTheCurrentOne moves the
// inventory in use to version B after a refresh read version A from the
// record and before it opened it: the refresh reads the record again and
// publishes B's figures.
func TestRefreshFromAVersionGoneBeforeItOpenedReadsTheCurrentOne(t *testing.T) {
	ctx := t.Context()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	listed := fixture.now.Add(-time.Hour)
	inventory := extid.Payload{1}
	versionA := putInUse(t, fixture.store, importedListing(fixture.id, inventory, listed)).ManifestSHA256
	versionB := "b" + versionA[1:]
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "parent"}}, listed.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	// A live read of a directory always has its size.
	empty := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{SizeBytes: new(int64(0))}}
	move := func() {
		update := storage.InventoryVersionUpdate{
			Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: versionA},
			ManifestSHA256: versionB,
			PublishedAt:    listed,
			Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
			Coverage:       storage.InventoryCoverageFull,
			Read: storage.PathRead{
				StorageID: fixture.id,
				Path:      "parent",
				BeganAt:   listed.Add(-time.Minute),
				EndedAt:   listed.Add(-time.Minute),
				Captured:  map[string]bool{"parent": true},
				Found:     map[string]storage.ObservationRecord{"parent": empty},
			},
			Ancestors: []storage.AncestorObservation{{Path: "", Record: empty}},
		}
		if _, err := fixture.store.PublishInventoryVersion(ctx, fixture.id, update); err != nil {
			t.Error(err)
		}
	}
	resolver := &movedBeforeOpen{versionedInventory: &versionedInventory{files: map[string]int64{versionA: 2, versionB: 3}}, move: move}
	clock := func() time.Time { return fixture.now }
	refresher := storage.NewRefresher(fixture.store, resolver, teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

	if _, err := refresher.RefreshPath(ctx, fixture.id, "parent", storage.PathRefreshRequest{Source: new(storage.EntrySourceInventory)}); err != nil {
		t.Fatal(err)
	}
	parent, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "parent")
	if err != nil || parent.Observation == nil || parent.Observation.Stats == nil {
		t.Fatalf("parent = (%+v, %v)", parent, err)
	}
	if parent.Observation.Run != versionB || parent.Observation.Stats.Count != 3 {
		t.Fatalf("parent = %d files at %s, want 3 files at version B", parent.Observation.Stats.Count, parent.Observation.Run)
	}
	if len(resolver.reads) != 2 || resolver.reads[0] != versionA || resolver.reads[1] != versionB {
		t.Fatalf("versions opened = %v, want A and then B", resolver.reads)
	}
}

// TestSettleAncestorsKeepsAPathPreparedAsUnchanged: a path above the
// refreshed one that the new version has no figure for keeps the
// observation it has, while one prepared with a figure gets it.
func TestSettleAncestorsKeepsAPathPreparedAsUnchanged(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	walked := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	directory := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 3}}
	update := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: "a"},
		ManifestSHA256: "b",
		Read:           storage.PathRead{StorageID: id, Path: "a/b/c", EndedAt: walked},
		Ancestors: []storage.AncestorObservation{
			{Path: "a/b", Unchanged: true},
			{Path: "a", Record: directory},
		},
	}

	publications, err := update.SettleAncestors([]storage.AncestorState{{Path: "a/b"}, {Path: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(publications) != 1 || publications[0].Path != "a" || publications[0].Record.Run != "b" || publications[0].Record.Stats.Count != 3 {
		t.Fatalf("publications = %+v, want a alone, at the new manifest", publications)
	}
}

// TestSettleAncestorsFreshnessRules1And2 verifies window freshness and rule 2
// (observations naming the updated inventory are replaced regardless of window)
// for registered paths above the refreshed path.
func TestSettleAncestorsFreshnessRules1And2(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	began := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	ended := began.Add(time.Minute)
	invA := storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: "a"}
	invB := storage.InventoryVersion{InventoryID: extid.Payload{2}, ManifestSHA256: "z"}
	directory := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, ObservedFrom: &began, Stats: &storage.StatsRecord{Count: 3}}

	update := storage.InventoryVersionUpdate{
		Expected:       invA,
		ManifestSHA256: "b",
		Read:           storage.PathRead{StorageID: id, Path: "a/b", BeganAt: began, EndedAt: ended, ClientRead: true},
		Ancestors:      []storage.AncestorObservation{{Path: "a", Record: directory}},
	}
	atPtr := func(ts time.Time) *time.Time { return &ts }
	for _, tc := range []struct {
		name        string
		observedAt  *time.Time
		version     *storage.InventoryVersion
		wantPublish bool
	}{
		{"at began_at publishes", atPtr(began), nil, true},
		{"1us after began_at with no inventory kept", atPtr(began.Add(time.Microsecond)), nil, false},
		{"1us after began_at with other inventory kept", atPtr(began.Add(time.Microsecond)), &invB, false},
		{"later with same inventory replaced by rule 2", atPtr(ended.Add(5 * time.Minute)), &invA, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pubs, err := update.SettleAncestors([]storage.AncestorState{{
				Path:         "a",
				ObservedFrom: tc.observedAt,
				ObservedAt:   tc.observedAt,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       storage.ObservationSourceLive,
				Version:      tc.version,
			}})
			if err != nil {
				t.Fatalf("SettleAncestors = %v", err)
			}
			if got := len(pubs) == 1; got != tc.wantPublish {
				t.Errorf("published = %t, want %t", got, tc.wantPublish)
			}
		})
	}
}

// TestSettleAncestorsRefusesASavedFigureOfAnotherVersion: a path above
// the refreshed one whose figure was derived from its saved observation is
// published only while that observation is still of the expected version.
// One of another version, or of none, refuses the publication with
// ErrInventoryVersionChanged, so that the caller reads again.
func TestSettleAncestorsRefusesASavedFigureOfAnotherVersion(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	walked := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	expected := storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: "a"}
	replaced := storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: "z"}
	directory := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 3}}
	update := storage.InventoryVersionUpdate{
		Expected:       expected,
		ManifestSHA256: "b",
		Read:           storage.PathRead{StorageID: id, Path: "a/b", EndedAt: walked},
		Ancestors:      []storage.AncestorObservation{{Path: "a", Record: directory, FromSaved: true}},
	}

	for _, test := range []struct {
		name    string
		version *storage.InventoryVersion
		want    error
	}{
		{"of the expected version", &expected, nil},
		{"of another version", &replaced, storage.ErrInventoryVersionChanged},
		{"of no version", nil, storage.ErrInventoryVersionChanged},
	} {
		publications, err := update.SettleAncestors([]storage.AncestorState{{Path: "a", Version: test.version}})
		if !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
			continue
		}
		if test.want == nil && (len(publications) != 1 || publications[0].Path != "a" || publications[0].Record.Run != "b") {
			t.Errorf("%s: publications = %+v, want a alone, at the new manifest", test.name, publications)
		}
	}
}

// liveVersionObserver supplies a complete folder read and a fixed next
// manifest, leaving version selection and publication to the real refresher.
type liveVersionObserver struct {
	storage.RefreshResolver
	at       time.Time
	expected storage.InventoryVersion
	manifest string

	// mode is how the last read was captured. recordsGaps writes a read
	// that left something out into a version when the capture allows it,
	// as a version that records where does; without it such a read is
	// written into none, as the observer answers for one it cannot record.
	mode           storage.CaptureMode
	recordsGaps    bool
	declineVersion bool

	// prepared counts the reads the refresh asked to be written into a
	// version.
	prepared int
}

// Resolve returns the fixture itself as the observation source.
func (observer *liveVersionObserver) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return observer, nil
}

// ObserveMany returns a complete directory observation with fixed stats for each path.
func (observer *liveVersionObserver) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = directoryObservation(path, observer.at)
		results[index].Result.Stats = &observation.Stats{Count: 1, Bytes: 7, SizeBytes: new(int64(7))}
	}
	return results, nil
}

// CaptureRange records the current inventory version and reports success.
func (observer *liveVersionObserver) CaptureRange(_ context.Context, _ extid.StorageID, _ string, inventory storage.InventoryInUse, mode storage.CaptureMode) (bool, error) {
	observer.expected = storage.InventoryVersion{InventoryID: inventory.ID, ManifestSHA256: inventory.Handle.ManifestSHA256}
	observer.mode = mode
	return true, nil
}

// PrepareVersion returns an update for the fixed manifest using the folder read for each ancestor.
func (observer *liveVersionObserver) PrepareVersion(_ context.Context, read storage.PathRead, ancestors []storage.SavedAncestor) (*storage.InventoryVersionUpdate, error) {
	observer.prepared++
	if observer.declineVersion || read.LeftOut && (observer.mode != storage.CaptureFolderWithGaps || !observer.recordsGaps) {
		return nil, nil
	}
	prepared := make([]storage.AncestorObservation, len(ancestors))
	for index, ancestor := range ancestors {
		prepared[index] = storage.AncestorObservation{Path: ancestor.Path, Record: read.Found[read.Path]}
	}
	return &storage.InventoryVersionUpdate{
		Expected:       observer.expected,
		ManifestSHA256: observer.manifest,
		PublishedAt:    read.EndedAt,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
		Coverage:       storage.InventoryCoverageFull,
		Read:           read,
		Ancestors:      prepared,
		KeepsOthers:    true,
	}, nil
}

// TestLiveFolderRefreshNamesInventoryOnlyWhenItPublishesAVersion verifies that a
// write-back refresh names the inventory in the result and observation when it
// publishes a version and leaves both references null otherwise.
func TestLiveFolderRefreshNamesInventoryOnlyWhenItPublishesAVersion(t *testing.T) {
	ctx := t.Context()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
	store := fixture.store
	inventory := extid.Payload{1}
	listed := fixture.now.Add(-time.Hour)
	const path = "folder"
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)

	store.SetListingHome(t.TempDir())
	if _, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: inventory, StorageID: fixture.id, RequestedAt: listed}); err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	if started, err := store.StartInventoryAttempt(ctx, inventory, 1, listed); err != nil || !started {
		t.Fatalf("start inventory attempt = (%t, %v)", started, err)
	}
	listing := storage.InventoryResult{
		Coverage: storage.InventoryCoverageFull, ListingStartedAt: &listed,
		FileCount:         new(int64(0)),
		ListingFinishedAt: listed, ManifestSHA256: before,
	}
	use := storage.InventoryUse{
		StorageID:   fixture.id,
		InventoryID: inventory,
		Handle:      storage.InventoryHandleRecord{Location: "/listings/initial", PublishedAt: listed, ManifestSHA256: before},
		Read:        storage.PathRead{StorageID: fixture.id, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: before, BeganAt: listed, EndedAt: listed},
	}
	settlement := storage.ListingSettlement{
		ID: inventory, StorageID: fixture.id, Attempt: 1, Status: storage.InventoryCompleted,
		FinishedAt: listed, Result: &listing, Use: &use,
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil || !settled {
		t.Fatalf("settle listing = (%t, %v)", settled, err)
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: path}}, fixture.now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	observer := &liveVersionObserver{at: fixture.now, manifest: after}
	refresher := fixture.refresher(observer)
	assertRefresh := func(request storage.PathRefreshRequest, wantID *extid.Payload, wantManifest string) {
		t.Helper()
		result, err := refresher.RefreshPath(ctx, fixture.id, path, request)
		if err != nil {
			t.Fatal(err)
		}

		inUse, ok, err := store.InventoryInUse(ctx, fixture.id)
		if err != nil || !ok || inUse.ID != inventory || inUse.Handle == nil || inUse.Handle.ManifestSHA256 != wantManifest {
			t.Fatalf("inventory in use = (%+v, %t, %v), want %x at %s", inUse, ok, err, inventory, wantManifest)
		}
		saved, err := store.GetInventoryRecord(ctx, inventory)
		if err != nil || !saved.InUse || saved.Result == nil || saved.Result.ManifestSHA256 != wantManifest {
			t.Fatalf("inventory record = (%+v, %v), want in use at %s", saved, err, wantManifest)
		}
		row, err := store.GetRegisteredPath(ctx, fixture.id.Owner(), path)
		if err != nil || row.Observation == nil {
			t.Fatalf("read folder observation = (%+v, %v)", row.Observation, err)
		}
		observation := row.Observation
		version, written := observation.FromVersion()
		if observation.Source != storage.ObservationSourceLive || observation.InventoryID != nil ||
			written != (wantID != nil) || written && (version.InventoryID != *wantID || version.ManifestSHA256 != wantManifest) {
			t.Fatalf("folder observation = %+v, version = (%+v, %t), want live with inventory ID %v", observation, version, written, wantID)
		}

		if result.Source != storage.EntrySourceLive || result.UpdatedCount != 1 {
			t.Fatalf("refresh = %+v, want one live update", result)
		}
		if wantID == nil && result.InventoryID != nil || wantID != nil && (result.InventoryID == nil || *result.InventoryID != *wantID) {
			t.Fatalf("refresh inventory ID = %v, want %v", result.InventoryID, wantID)
		}
	}

	live := storage.EntrySourceLive
	assertRefresh(storage.PathRefreshRequest{Source: &live}, &inventory, observer.manifest)
	observer.at = observer.at.Add(time.Minute)
	observer.manifest = strings.Repeat("c", 64)
	assertRefresh(storage.PathRefreshRequest{Source: &live, MaxEntries: new(int64(10))}, nil, after)
}

func TestSettleAncestorsRecomputesCurrentThrough(t *testing.T) {
	invID := extid.Payload{9}
	expected := storage.InventoryVersion{InventoryID: invID, ManifestSHA256: strings.Repeat("a", 64)}
	oldAt := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	newAt := oldAt.Add(3 * time.Hour)
	readEnd := oldAt.Add(4 * time.Hour)
	staleThrough := oldAt.Add(-24 * time.Hour)

	update := storage.InventoryVersionUpdate{
		Expected:       expected,
		ManifestSHA256: strings.Repeat("b", 64),
		PublishedAt:    readEnd,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
		Read: storage.PathRead{
			StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}},
			Path:      "a/b/c",
			BeganAt:   newAt,
			EndedAt:   readEnd,
		},
		Ancestors: []storage.AncestorObservation{
			{
				Path: "a/b",
				Record: storage.ObservationRecord{
					Kind:             observation.KindDirectory,
					Coverage:         observation.CoverageFull,
					ObservedFrom:     &oldAt,
					ObservedAt:       newAt,
					CurrentThroughAt: staleThrough,
				},
			},
			{
				Path: "a",
				Record: storage.ObservationRecord{
					Kind:             observation.KindDirectory,
					Coverage:         observation.CoverageFull,
					ObservedFrom:     &oldAt,
					ObservedAt:       time.Time{}, // falls back to Read.EndedAt
					CurrentThroughAt: staleThrough,
				},
			},
			{
				Path:      "",
				Unchanged: true,
			},
		},
	}

	rows := []storage.AncestorState{
		{Path: "a/b", ObservedFrom: &oldAt, ObservedAt: &oldAt, CurrentThrough: &oldAt, Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: storage.ObservationSourceInventory, Version: &expected},
		{Path: "a", ObservedFrom: &oldAt, ObservedAt: &oldAt, CurrentThrough: &oldAt, Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: storage.ObservationSourceInventory, Version: &expected},
		{Path: "", ObservedFrom: &oldAt, ObservedAt: &oldAt, CurrentThrough: &staleThrough, Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: storage.ObservationSourceInventory, Version: &expected},
	}

	pubs, err := update.SettleAncestors(rows)
	if err != nil {
		t.Fatalf("SettleAncestors: %v", err)
	}
	if len(pubs) != 2 {
		t.Fatalf("publications = %d, want 2 (unchanged root skipped)", len(pubs))
	}

	byPath := map[string]storage.ObservationRecord{}
	for _, pub := range pubs {
		byPath[pub.Path] = pub.Record
	}

	if got := byPath["a/b"]; !got.ObservedAt.Equal(newAt) || !got.CurrentThroughAt.Equal(newAt) {
		t.Errorf("a/b = ObservedAt %v CurrentThroughAt %v, want both %v (not stale %v)", got.ObservedAt, got.CurrentThroughAt, newAt, staleThrough)
	}
	if got := byPath["a"]; !got.ObservedAt.Equal(readEnd) || !got.CurrentThroughAt.Equal(readEnd) {
		t.Errorf("a = ObservedAt %v CurrentThroughAt %v, want both %v (not stale %v)", got.ObservedAt, got.CurrentThroughAt, readEnd, staleThrough)
	}
}
