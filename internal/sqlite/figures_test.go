// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"fmt"
	"github.com/varveio/varve/internal/observation"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// figuresRecord is a Bucket with a/, a/b/, a/b/c/ and x/ registered under
// its root, and an imported inventory in use at firstManifest.
type figuresRecord struct {
	store     *Store
	id        extid.StorageID
	inventory extid.Payload
	listed    time.Time
}

func newFiguresRecord(t *testing.T) figuresRecord {
	t.Helper()
	store := testStore(t)
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{0xb1}}}
	addTestBucket(t, store, storage.BucketRecord{ID: id.Payload, Slug: "archive", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive", CreatedAt: now, UpdatedAt: now})
	record := figuresRecord{store: store, id: id, inventory: extid.Payload{0xa1}, listed: now}
	for _, path := range []string{"a/", "a/b/", "a/b/c/", "x/"} {
		record.register(t, path)
	}
	putExternalInUse(t, store, id, record.inventory, firstManifest, now)
	return record
}

func (record figuresRecord) register(t *testing.T, path string) {
	t.Helper()
	if _, err := record.store.RegisterPath(t.Context(), record.id, path, nil, record.listed.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
}

// publication is a count of the record as source read it, each registered
// path owning one object of 10 bytes in the class STANDARD, with a read
// that observes no path and keeps every one as it is.
func (record figuresRecord) publication(source storage.FiguresSource) storage.FiguresPublication {
	figures := usage.Figures{Objects: int64(len(source.Paths)), Paths: map[string]usage.PathFigures{}}
	for _, path := range source.Paths {
		class := usage.OwnClass{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: usage.Measure{Objects: 1, Bytes: 10}}, Billable: 10}}
		figures.Paths[path] = usage.PathFigures{
			Own:     usage.OwnFigures{Measure: usage.Measure{Objects: 1, Bytes: 10}, Newest: &record.listed, NewestFiles: 1, Classes: []usage.OwnClass{class}},
			Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}},
		}
	}
	root := figures.Paths[""]
	root.Profile.Total.Files, root.Profile.Total.Bytes = int64(len(source.Paths)), int64(10*len(source.Paths))
	figures.Paths[""] = root
	return storage.FiguresPublication{
		StorageID:      record.id,
		InventoryID:    *source.Handle.InventoryID,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Generation:     source.Generation,
		Coverage:       source.Coverage,
		Figures:        figures,
		Read:           storage.PathRead{StorageID: record.id, Captured: map[string]bool{}, KeepUncaptured: true},
	}
}

func (record figuresRecord) source(t *testing.T) storage.FiguresSource {
	t.Helper()
	source, err := record.store.FiguresSource(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	return source
}

// publish counts the record as it is now and publishes the count.
func (record figuresRecord) publish(t *testing.T) {
	t.Helper()
	if _, err := record.store.PublishFigures(t.Context(), record.publication(record.source(t))); err != nil {
		t.Fatal(err)
	}
}

// stored lists the paths with own totals, with class rows and with a
// profile, and whether the handle's stamp names the current manifest and
// registration generation.
func (record figuresRecord) stored(t *testing.T) (own, classes, profiles []string, complete bool) {
	t.Helper()
	db := record.store.db
	own = queryLines(t, db, "SELECT path FROM paths WHERE own_coverage IS NOT NULL ORDER BY path")
	classes = queryLines(t, db, "SELECT path FROM path_own_classes ORDER BY path")
	profiles = queryLines(t, db, "SELECT path FROM path_profiles ORDER BY path")
	stamp := queryLines(t, db, `SELECT coalesce(h.figures_manifest_sha256 = h.manifest_sha256 AND h.figures_registration_generation = s.registration_generation, 0)
FROM storage_resources AS s
JOIN inventory_handles AS h
  ON h.storage_pk = s.storage_pk`)
	return own, classes, profiles, len(stamp) == 1 && stamp[0] == "1"
}

func wantStored(t *testing.T, record figuresRecord, own, classes, profiles []string, complete bool) {
	t.Helper()
	gotOwn, gotClasses, gotProfiles, gotComplete := record.stored(t)
	if !slices.Equal(gotOwn, own) || !slices.Equal(gotClasses, classes) || !slices.Equal(gotProfiles, profiles) || gotComplete != complete {
		t.Errorf("stored own %q, classes %q, profiles %q, complete %t; want %q, %q, %q, %t", gotOwn, gotClasses, gotProfiles, gotComplete, own, classes, profiles, complete)
	}
}

var figurePaths = []string{"", "a/", "a/b/", "a/b/c/", "x/"}

// A publication writes every path's own totals, class rows and profile,
// and stamps the handle, which makes the figures complete; it gives the
// inventory totals only where it has none.
func TestPublishFiguresStoresEveryPath(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)

	got := queryLines(t, record.store.db, "SELECT path || ' ' || own_file_count || ' ' || own_size_bytes || ' ' || own_unsized_files || ' ' || own_last_modified_at FROM paths WHERE path = 'a/'")
	if want := "a/ 1 10 0 " + formatTime(record.listed); len(got) != 1 || got[0] != want {
		t.Errorf("own totals of a/ = %q, want %q", got, want)
	}
	if got := queryLines(t, record.store.db, "SELECT object_count || ' ' || total_bytes FROM inventories"); !slices.Equal(got, []string{"10 100"}) {
		t.Errorf("the inventory's totals = %q, want its own, 10 100", got)
	}

	execAll(t, record.store.db, "UPDATE inventories SET object_count = NULL, total_bytes = NULL")
	record.publish(t)
	if got := queryLines(t, record.store.db, "SELECT object_count || ' ' || total_bytes || ' ' || unsized_files FROM inventories"); !slices.Equal(got, []string{"5 50 0"}) {
		t.Errorf("the inventory's totals = %q, want the count's, 5 50 0", got)
	}
}

// A path registered or unregistered while the figures were counted, or
// another inventory put in use, refuses their publication, which writes
// nothing.
func TestPublishFiguresRefusesAChangedCount(t *testing.T) {
	for _, test := range []struct {
		name    string
		change  func(t *testing.T, record figuresRecord)
		want    storage.FiguresChange
		current *extid.Payload
	}{
		{"registered", func(t *testing.T, record figuresRecord) { record.register(t, "y/") }, storage.FiguresRegistrationsChanged, &extid.Payload{0xa1}},
		{"unregistered", func(t *testing.T, record figuresRecord) { unregister(t, record, "x/") }, storage.FiguresRegistrationsChanged, &extid.Payload{0xa1}},
		{"another inventory", func(t *testing.T, record figuresRecord) {
			putExternalInUse(t, record.store, record.id, extid.Payload{0xa2}, secondManifest, record.listed.Add(time.Hour))
		}, storage.FiguresInventoryChanged, &extid.Payload{0xa2}},
		{"no inventory", func(t *testing.T, record figuresRecord) { clearInventory(t, record) }, storage.FiguresInventoryChanged, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newFiguresRecord(t)
			source := record.source(t)
			test.change(t, record)

			_, err := record.store.PublishFigures(t.Context(), record.publication(source))
			var changed *storage.FiguresChangedError
			if !errors.As(err, &changed) || changed.Change != test.want || (changed.Current == nil) != (test.current == nil) || changed.Current != nil && *changed.Current != *test.current {
				t.Fatalf("publication = %v, want %s changed with %v in use", err, test.want, test.current)
			}
			wantStored(t, record, nil, nil, nil, false)
		})
	}
}

// Registering a path with no figures read for it keeps the stored totals
// complete: the path has none, its objects stay with the nearest
// registered path above it, and every other path keeps its own.
// Unregistering a path gives its own objects to the nearest registered
// path above it that has own totals, and keeps them complete; one with
// none changes no figure.
func TestRegistrationKeepsTheFiguresComplete(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)

	record.register(t, "a/b/d/")
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)

	unregister(t, record, "x/")
	kept := []string{"", "a/", "a/b/", "a/b/c/"}
	wantStored(t, record, kept, kept, kept, true)
	own := "SELECT path || ' ' || own_file_count || ' ' || own_size_bytes || ' ' || own_newest_files FROM paths WHERE path = ''"
	if got := queryLines(t, record.store.db, own); !slices.Equal(got, []string{" 2 20 2"}) {
		t.Errorf("own totals of the root = %q, want its object and that of x/", got)
	}
	if got := queryLines(t, record.store.db, "SELECT object_count || ' ' || size_bytes FROM path_own_classes WHERE path = ''"); !slices.Equal(got, []string{"2 20"}) {
		t.Errorf("class rows of the root = %q, want 2 objects of 20 bytes", got)
	}

	unregister(t, record, "a/b/d/")
	wantStored(t, record, kept, kept, kept, true)

	// An object's exact key is registered as any path is.
	record.register(t, "a/b/c/e.txt")
	wantStored(t, record, kept, kept, kept, true)
}

// Putting another inventory in use, or none, clears every stored total.
func TestInventorySelectionClearsFigures(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)
	putExternalInUse(t, record.store, record.id, extid.Payload{0xa2}, secondManifest, record.listed.Add(time.Hour))
	wantStored(t, record, nil, nil, nil, false)

	record.publish(t)
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)
	clearInventory(t, record)
	wantStored(t, record, nil, nil, nil, false)
}

// version is a new version, at manifest, of the record's inventory at
// expected, that a refresh of a/b/ wrote, keeping the other paths'
// figures or not.
func (record figuresRecord) version(expected, manifest string, keeps bool) storage.InventoryVersionUpdate {
	prefix := func(count int64) storage.ObservationRecord {
		size := count * 10
		return storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: count, Bytes: size, SizeBytes: &size}}
	}
	walked := record.listed.Add(time.Hour)
	return storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: expected},
		ManifestSHA256: manifest,
		PublishedAt:    walked,
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: record.id,
			Path:      "a/b/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked,
			EndedAt:   walked,
			Captured:  map[string]bool{"a/b/": true, "a/b/c/": true},
			Found:     map[string]storage.ObservationRecord{"a/b/": prefix(3), "a/b/c/": prefix(1)},
		},
		Ancestors:   []storage.AncestorObservation{{Path: "a/", Record: prefix(5)}, {Path: "", Record: prefix(9)}},
		KeepsOthers: keeps,
	}
}

// A Bucket's version replaces the keys under a key prefix: it clears the
// figures of a/b/, of what is under it and of what is above it, but not of
// a/bc/, whose name begins with a/b, nor of x/, whose profile is carried
// to the new manifest; counted again, the figures are complete. A version
// that keeps no other figure clears every one.
func TestBucketInventoryVersionClearsByPrefix(t *testing.T) {
	record := newFiguresRecord(t)
	record.register(t, "a/bc/")
	record.publish(t)

	version := record.version
	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, version(firstManifest, secondManifest, true)); err != nil {
		t.Fatal(err)
	}
	kept := []string{"a/bc/", "x/"}
	wantStored(t, record, kept, kept, kept, false)
	if got := queryLines(t, record.store.db, "SELECT profiles_manifest_sha256 FROM inventory_handles"); !slices.Equal(got, []string{secondManifest}) {
		t.Errorf("kept profiles are at %q, want the new manifest", got)
	}

	all := []string{"", "a/", "a/b/", "a/b/c/", "a/bc/", "x/"}
	record.publish(t)
	wantStored(t, record, all, all, all, true)

	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, version(secondManifest, thirdManifest, false)); err != nil {
		t.Fatal(err)
	}
	wantStored(t, record, nil, nil, nil, false)
}

// A version refused after it carried the profiles, as by a total the
// record refuses, writes nothing: every profile, those of the paths around
// a/b/ included, is still served at the manifest it was counted at, and
// the figures are still complete. Carrying the profiles writes the
// handle, which the version's transaction writes after it.
func TestARefusedVersionLeavesTheProfiles(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)

	update := record.version(firstManifest, secondManifest, true)
	refused := int64(-1)
	update.Totals.ObjectCount = &refused
	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, update); err == nil {
		t.Fatal("a version with a negative object count was published")
	}
	wantServed(t, record, "a/b/c/", firstManifest, true, "", "a/", "a/b/", "a/b/c/")
	wantServed(t, record, "x/", firstManifest, true, "", "x/")
}

// A version that keeps no other figure deletes every profile and leaves
// the handle naming no manifest for them, so that a later version back to
// the manifest they were counted at serves none until a build.
func TestProfilesStayGoneWhenTheManifestReturns(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)
	for _, update := range []storage.InventoryVersionUpdate{
		record.version(firstManifest, secondManifest, false),
		record.version(secondManifest, firstManifest, true),
	} {
		if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, update); err != nil {
			t.Fatal(err)
		}
		if got := queryLines(t, record.store.db, "SELECT coalesce(profiles_manifest_sha256, 'null') FROM inventory_handles"); !slices.Equal(got, []string{"null"}) {
			t.Errorf("after %.8s to %.8s the profiles are at %.8q, want no manifest", update.Expected.ManifestSHA256, update.ManifestSHA256, got)
		}
	}
	wantServed(t, record, "x/", firstManifest, false)

	record.publish(t)
	wantServed(t, record, "x/", firstManifest, true, "", "x/")
}

// Figures whose handle names no manifest for the profiles are not
// complete, and serve no profile; a version then carries none of them,
// and deletes them.
func TestFiguresNeedTheProfilesAtTheManifest(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)
	execAll(t, record.store.db, "UPDATE inventory_handles SET profiles_manifest_sha256 = NULL")
	wantServed(t, record, "x/", firstManifest, false)

	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, record.version(firstManifest, secondManifest, true)); err != nil {
		t.Fatal(err)
	}
	if got := queryLines(t, record.store.db, "SELECT path FROM path_profiles"); len(got) != 0 {
		t.Errorf("profiles of %q are left, want none", got)
	}
}

// wantServed reads the stored figures of path and checks that they are of
// manifest, complete or not, with the profiles of paths, those of path
// and the paths above it that are served.
func wantServed(t *testing.T, record figuresRecord, path, manifest string, complete bool, paths ...string) {
	t.Helper()
	figures, err := record.store.StoredFigures(t.Context(), record.id, path, false)
	if err != nil {
		t.Fatal(err)
	}
	served := slices.Sorted(maps.Keys(figures.Profiles))
	if figures.ManifestSHA256 != manifest || figures.Complete != complete || !slices.Equal(served, paths) {
		t.Errorf("figures of %s at %.8s, complete %t, with the profiles of %q; want at %.8s, complete %t, with %q", path, figures.ManifestSHA256, figures.Complete, served, manifest, complete, paths)
	}
}

// Unregistering a path below a thousand levels finds the registered path
// above it that has own totals in batches, the nearest first, and gives
// it its own objects.
func TestUnregisteringADeepPathFindsTheNearestAbove(t *testing.T) {
	record := newFiguresRecord(t)
	deep := "a/" + strings.Repeat("d/", 1000)
	record.register(t, deep)
	record.publish(t)
	unregister(t, record, deep)
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)
	if got := queryLines(t, record.store.db, "SELECT own_file_count FROM paths WHERE path = 'a/'"); !slices.Equal(got, []string{"2"}) {
		t.Errorf("own files of a/ = %q, want its own and the deep path's", got)
	}
}

// A publication of a Filesystem's figures, or of figures that leave out a
// registered path, writes nothing.
func TestPublishFiguresRefusesAnIncompletePublication(t *testing.T) {
	record := newFiguresRecord(t)
	publication := record.publication(record.source(t))
	delete(publication.Figures.Paths, "x/")
	if _, err := record.store.PublishFigures(t.Context(), publication); err == nil {
		t.Error("a publication without x/ was written")
	}
	wantStored(t, record, nil, nil, nil, false)

	version := newVersionRecord(t)
	filesystem := figuresRecord{store: version.store, id: version.id, listed: version.listed}
	source := storage.FiguresSource{Handle: storage.InventoryHandleRecord{InventoryID: &version.inventory, ManifestSHA256: firstManifest}, Paths: []string{"", "a", "a/b", "a/b/c"}}
	if _, err := version.store.PublishFigures(t.Context(), filesystem.publication(source)); err == nil {
		t.Error("a Filesystem's figures were written")
	}
	wantStored(t, filesystem, nil, nil, nil, false)
}

// An inventory with no totals takes the count's, with no total length
// when no object has one.
func TestPublishFiguresFillsTotalsOnlyKnown(t *testing.T) {
	record := newFiguresRecord(t)
	execAll(t, record.store.db, "UPDATE inventories SET object_count = NULL, total_bytes = NULL")
	publication := record.publication(record.source(t))
	root := publication.Figures.Paths[""]
	root.Profile.Total.ProfileCount = usage.ProfileCount{Files: 4, UnsizedFiles: 4}
	publication.Figures.Paths[""] = root
	if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
		t.Fatal(err)
	}
	if got := queryLines(t, record.store.db, "SELECT object_count || ' ' || coalesce(total_bytes, 'null') || ' ' || unsized_files FROM inventories"); !slices.Equal(got, []string{"4 null 4"}) {
		t.Errorf("the inventory's totals = %q, want 4 null 4", got)
	}
}

// A record at schema version 2 with registered paths and an inventory in
// use upgrades to one whose paths are manual registrations with no stored
// totals, at registration generation 0, whose handle names none, and
// whose figures can be counted and published, with a folder registered
// automatically, and are then complete, the profiles in BLOB columns read
// back; a tag on that folder promotes it.
func TestUpgradeFromSchemaTwoAddsFigures(t *testing.T) {
	path, db := versionOneRecord(t)
	migrateTo(t, db, 2)
	const at = "'2026-11-19T12:00:00.000000000Z'"
	execAll(t, db,
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, X'B10000000000000000000000', 'archive', 'bucket', "+at+", "+at+")",
		"INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings) VALUES (1, 'gcs', 'gcs', 'archive', '{}')",
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, '', "+at+", "+at+"), (1, 'a/', "+at+", "+at+")",
		"INSERT INTO inventories (id, storage_pk, status, ownership, imported_at, location, manifest_sha256, coverage, observed_from, observed_through, object_count, total_bytes) VALUES (X'A10000000000000000000000', 1, 'completed', 'external', "+at+", '/listings/11111111', '"+firstManifest+"', 'full', "+at+", "+at+", 10, 100)",
		"UPDATE storage_resources SET inventory_id = X'A10000000000000000000000'",
		"INSERT INTO inventory_handles (storage_pk, location, published_at, manifest_sha256, attached_at) VALUES (1, '/listings/11111111', "+at+", '"+firstManifest+"', "+at+")",
		"PRAGMA journal_mode = DELETE",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if from, to, ok := store.Upgraded(); !ok || from != 2 || to != latestSchemaVersion {
		t.Fatalf("Upgraded() = (%d, %d, %t), want (2, %d, true)", from, to, ok, latestSchemaVersion)
	}
	got := queryLines(t, store.db, "SELECT path || ' ' || coalesce(own_file_count, 'null') || ' ' || s.registration_generation || ' ' || registration_method FROM paths JOIN storage_resources AS s USING (storage_pk) ORDER BY path")
	if want := []string{" null 0 manual", "a/ null 0 manual"}; !slices.Equal(got, want) {
		t.Errorf("upgraded paths = %q, want %q", got, want)
	}
	if got := queryLines(t, store.db, "SELECT coalesce(figures_manifest_sha256, 'null') || ' ' || coalesce(figures_registration_generation, 'null') FROM inventory_handles"); !slices.Equal(got, []string{"null null"}) {
		t.Errorf("upgraded handle = %q, want no figures", got)
	}

	record := figuresRecord{store: store, id: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{0xb1}}}, inventory: extid.Payload{0xa1}, listed: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	source := record.source(t)
	if source.Handle.InventoryID == nil || *source.Handle.InventoryID != record.inventory || source.Generation != 0 {
		t.Fatalf("source = %+v, want the inventory in use at generation 0", source)
	}
	if _, err := store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"a/b/"}, nil)); err != nil {
		t.Fatal(err)
	}
	wantStored(t, record, []string{"", "a/", "a/b/"}, []string{"", "a/", "a/b/"}, []string{"", "a/", "a/b/"}, true)
	wantStoredJSONColumns(t, store.db)
	if got := queryLines(t, store.db, "SELECT DISTINCT typeof(profile) FROM path_profiles"); !slices.Equal(got, []string{"blob"}) {
		t.Errorf("upgraded profiles are stored as %q, want blob", got)
	}
	if figures, err := store.StoredFigures(t.Context(), record.id, "", false); err != nil || figures.Profiles[""].Total.Files != 3 {
		t.Errorf("upgraded root profile = %+v, %v; want 3 files", figures.Profiles[""], err)
	}
	if _, err := store.RegisterPath(t.Context(), record.id, "a/b/", map[string]string{"team": "keep"}, record.listed); err != nil {
		t.Fatal(err)
	}
	if got := queryLines(t, store.db, "SELECT path FROM paths WHERE registration_method <> 'manual'"); len(got) != 0 {
		t.Errorf("automatic after a tag = %q", got)
	}
}

// A record at schema version 5 whose Bucket has complete figures and
// profiles of the inventory in use at the manifest of its handle, of
// another manifest, and of another inventory upgrades to one that serves
// the first as before, at the handle's manifest, and holds the others no
// more, with the figures still complete; a new version that keeps the
// other paths' figures then carries x/'s profile to its manifest. Beside
// it, a Bucket with complete figures and no profile left, which a version
// that replaced keys under its root leaves, stays complete; a Bucket with
// neither, and a Filesystem, whose profile no reader serves, end with no
// profile and no manifest for them, as a new handle has.
func TestUpgradeFromSchemaFiveKeepsValidProfiles(t *testing.T) {
	path, db := versionOneRecord(t)
	migrateTo(t, db, 5)
	const at = "'2026-11-19T12:00:00.000000000Z'"
	profile := func(storage, path, inventory, manifest string) string {
		return "INSERT INTO path_profiles (storage_pk, path, inventory_id, manifest_sha256, profile_version, producer, profile) VALUES (" + storage + ", '" + path + "', X'" + inventory + "', '" + manifest + "', " + fmt.Sprint(usage.ProfileVersion) + ", '" + usage.ProfileProducer + "', CAST(X'00' || '{}' AS BLOB))"
	}
	// inUse adds an inventory in use of storage at firstManifest, and its
	// handle, its figures counted for it where complete.
	inUse := func(storage, inventory string, complete bool) []string {
		figures := "NULL, NULL"
		if complete {
			figures = "'" + firstManifest + "', (SELECT registration_generation FROM storage_resources WHERE storage_pk = " + storage + ")"
		}
		return []string{
			"INSERT INTO inventories (id, storage_pk, status, ownership, imported_at, location, manifest_sha256, coverage, observed_from, observed_through, object_count, total_bytes) VALUES (X'" + inventory + "', " + storage + ", 'completed', 'external', " + at + ", '/listings/" + storage + "', '" + firstManifest + "', 'full', " + at + ", " + at + ", 10, 100)",
			"UPDATE storage_resources SET inventory_id = X'" + inventory + "' WHERE storage_pk = " + storage,
			"INSERT INTO inventory_handles (storage_pk, location, published_at, manifest_sha256, attached_at, figures_manifest_sha256, figures_registration_generation) VALUES (" + storage + ", '/listings/" + storage + "', " + at + ", '" + firstManifest + "', " + at + ", " + figures + ")",
		}
	}
	bucket := func(storage, name string) []string {
		return []string{
			"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (" + storage + ", X'B" + storage + "0000000000000000000000', '" + name + "', 'bucket', " + at + ", " + at + ")",
			"INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings) VALUES (" + storage + ", 'gcs', 'gcs', '" + name + "', '{}')",
			"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (" + storage + ", '', " + at + ", " + at + ")",
		}
	}
	archive, other := "A10000000000000000000000", "A20000000000000000000000"
	statements := slices.Concat(
		bucket("1", "archive"),
		[]string{"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, 'a/', " + at + ", " + at + "), (1, 'a/b/', " + at + ", " + at + "), (1, 'x/', " + at + ", " + at + ")"},
		inUse("1", archive, true),
		[]string{
			profile("1", "", archive, firstManifest),
			profile("1", "x/", archive, firstManifest),
			profile("1", "a/", archive, secondManifest),
			profile("1", "a/b/", other, firstManifest),
		},
		bucket("2", "empty"), inUse("2", "A30000000000000000000000", false),
		bucket("3", "rooted"), inUse("3", "A40000000000000000000000", true),
		[]string{
			"INSERT INTO machines (machine_pk, machine_id, name, created_at, updated_at) VALUES (1, X'C10000000000000000000000', 'other', " + at + ", " + at + ")",
			"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, declared_locator, current_locator, machine_pk, created_at, updated_at) VALUES (4, X'F10000000000000000000000', 'disk', 'filesystem', 'file:///disk', 'file:///disk', 1, " + at + ", " + at + ")",
			"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (4, '', " + at + ", " + at + ")",
		},
		inUse("4", "A50000000000000000000000", false),
		[]string{profile("4", "", "A50000000000000000000000", firstManifest), "PRAGMA journal_mode = DELETE"},
	)
	execAll(t, db, statements...)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if from, to, ok := store.Upgraded(); !ok || from != 5 || to != latestSchemaVersion {
		t.Fatalf("Upgraded() = (%d, %d, %t), want (5, %d, true)", from, to, ok, latestSchemaVersion)
	}
	record := figuresRecord{store: store, id: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{0xb1}}}, inventory: extid.Payload{0xa1}, listed: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	wantServed(t, record, "a/b/", firstManifest, true, "")
	wantServed(t, record, "x/", firstManifest, true, "", "x/")
	if got := queryLines(t, store.db, "SELECT storage_pk || ' ' || path FROM path_profiles ORDER BY storage_pk, path"); !slices.Equal(got, []string{"1 ", "1 x/"}) {
		t.Errorf("profiles left = %q, want those of the root and x/ of archive", got)
	}
	if got := queryLines(t, store.db, "SELECT storage_pk || ' ' || coalesce(substr(profiles_manifest_sha256, 1, 8), 'null') FROM inventory_handles ORDER BY storage_pk"); !slices.Equal(got, []string{"1 11111111", "2 null", "3 11111111", "4 null"}) {
		t.Errorf("handles' manifests for the profiles = %q", got)
	}
	rooted := figuresRecord{store: store, id: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{0xb3}}}}
	wantServed(t, rooted, "", firstManifest, true)

	if _, err := store.PublishInventoryVersion(t.Context(), record.id, record.version(firstManifest, secondManifest, true)); err != nil {
		t.Fatal(err)
	}
	wantServed(t, record, "a/b/", secondManifest, false)
	wantServed(t, record, "x/", secondManifest, false, "x/")
}

// The record refuses own totals that are not all known or all null, and
// a class row or profile of a path that is not registered.
func TestFigureColumnsAreKnownOrNull(t *testing.T) {
	record := newFiguresRecord(t)
	for _, statement := range []string{
		"UPDATE paths SET own_file_count = 1 WHERE path = 'a/'",
		"UPDATE paths SET own_file_count = 1, own_size_bytes = 10, own_unsized_files = 0 WHERE path = 'a/'",
		"UPDATE paths SET own_file_count = 1, own_size_bytes = 0, own_unsized_files = 2, own_coverage = 'full' WHERE path = 'a/'",
		"UPDATE paths SET own_file_count = 1, own_size_bytes = 0, own_unsized_files = 0, own_coverage = 'partial' WHERE path = 'a/'",
		"INSERT INTO path_own_classes VALUES (1, 'nowhere/', 'STANDARD', 1, 10, 0, 10, 0, 0)",
		"INSERT INTO path_profiles VALUES (1, 'a/', X'A10000000000000000000000', 1, 'varve', '[]', NULL)",
		"UPDATE inventory_handles SET figures_manifest_sha256 = '" + firstManifest + "'",
		"UPDATE paths SET registration_method = 'chosen' WHERE path = 'a/'",
		"INSERT INTO path_profiles VALUES (1, 'a/', X'A10000000000000000000000', 1, 'varve', X'007B7D', X'025B5D')",
		"UPDATE inventory_handles SET profiles_manifest_sha256 = 'short'",
		"INSERT INTO path_pattern_rules VALUES (1, 'nowhere/', 1, X'007B7D')",
		"INSERT INTO path_pattern_rules VALUES (1, 'a/', 0, X'007B7D')",
		"INSERT INTO path_pattern_rules VALUES (1, 'a/', 1, X'7275')",
	} {
		if _, err := record.store.db.Exec(statement); err == nil {
			t.Errorf("%s: accepted", strings.SplitN(statement, " WHERE", 2)[0])
		}
	}
}

func unregister(t *testing.T, record figuresRecord, path string) {
	t.Helper()
	named := storage.NamedStorage{ID: record.id}
	if _, err := record.store.UnregisterPath(t.Context(), named, path, true, func(storage.MetadataState) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func clearInventory(t *testing.T, record figuresRecord) {
	t.Helper()
	tx, err := record.store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := ClearInventory(t.Context(), sqlcgen.New(tx), record.id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// A child folder whose name is not valid UTF-8 keeps its bytes through the
// record: JSON gives Name with U+FFFD in it, and NameBytes the name itself,
// which the profile a reader gets back answers with (ProfileChild.Key).
func TestStoredFiguresKeepAChildNameThatIsNotUTF8(t *testing.T) {
	record := newFiguresRecord(t)
	source := record.source(t)
	publication := record.publication(source)
	const name = "\xffb/"
	root := publication.Figures.Paths[""]
	root.Profile.Children.Top = []usage.ProfileChild{{Name: name, NameBytes: []byte(name), ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}}}
	root.Profile.Children.Folders = 1
	publication.Figures.Paths[""] = root
	if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
		t.Fatal(err)
	}

	figures, err := record.store.StoredFigures(t.Context(), record.id, "", false)
	if err != nil {
		t.Fatal(err)
	}
	children := figures.Profiles[""].Children.Top
	if len(children) != 1 || children[0].Key() != name || children[0].Name == name {
		t.Fatalf("children = %+v, want the name %q back from its bytes, beside a valid text", children, name)
	}
}
