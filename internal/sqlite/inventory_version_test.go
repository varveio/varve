// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// versionRecord is a Filesystem with a and a/b/c registered under the
// path a/b, and an imported inventory in use at manifest first.
type versionRecord struct {
	store     *Store
	id        extid.StorageID
	inventory extid.Payload
	listed    time.Time
	walked    time.Time
}

var (
	firstManifest  = strings.Repeat("1", 64)
	secondManifest = strings.Repeat("2", 64)
	thirdManifest  = strings.Repeat("3", 64)
)

func newVersionRecord(t *testing.T) versionRecord {
	t.Helper()
	store := testStore(t)
	record := versionRecord{
		store:     store,
		id:        testFilesystem(t, store),
		inventory: extid.Payload{0xa1},
		listed:    time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
		walked:    time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
	}
	for _, path := range []string{"a", "a/b", "a/b/c"} {
		registerTestPath(t, store, record.id, path, storage.RegisterPathInput{}, record.listed.Add(-time.Hour))
	}
	putExternalInUse(t, store, record.id, record.inventory, firstManifest, record.listed)
	return record
}

// putExternalInUse imports a listing of id, which ended at listed, as
// inventory at manifest, and puts it in use with a read that captured no
// path.
func putExternalInUse(t testing.TB, store *Store, id extid.StorageID, inventory extid.Payload, manifest string, listed time.Time) {
	t.Helper()
	files, bytes := int64(10), int64(100)
	row := storage.ExternalInventory{
		ID:         inventory,
		StorageID:  id,
		Location:   "/listings/" + manifest[:8],
		ImportedAt: listed,
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &files,
			SizeBytes:         &bytes,
			ListingStartedAt:  &listed,
			ListingFinishedAt: listed,
			ManifestSHA256:    manifest,
		},
	}
	if _, _, err := store.InsertExternalInventory(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	if result, err := store.PutInventoryInUse(t.Context(), externalUse(id, inventory, manifest, listed), listed); err != nil || result.Refusal != nil {
		t.Fatalf("put %x in use = (%+v, %v)", inventory, result, err)
	}
}

// externalUse is putting inventory, at manifest, in use with a read that
// captured no path.
func externalUse(id extid.StorageID, inventory extid.Payload, manifest string, listed time.Time) storage.InventoryUse {
	return storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventory,
		Handle:      storage.InventoryHandleRecord{Location: "/listings/" + manifest[:8], PublishedAt: listed, ManifestSHA256: manifest},
		Read:        storage.PathRead{StorageID: id, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: manifest, BeganAt: listed, EndedAt: listed, Captured: map[string]bool{}},
	}
}

// update is a refresh of a/b, found with files files, published as manifest
// against expected, with a prepared for a and the root.
func (record versionRecord) update(expected, manifest string, files int64) storage.InventoryVersionUpdate {
	directory := func(count int64) storage.ObservationRecord {
		size := count * 10
		return storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: count, Bytes: size, SizeBytes: &size}}
	}
	ancestorDirectory := func(count int64) storage.ObservationRecord {
		obs := directory(count)
		obs.ObservedFrom = &record.listed
		return obs
	}
	objects, bytes, dataset := files+10, (files+10)*10, int64(4096)
	return storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: expected},
		ManifestSHA256: manifest,
		PublishedAt:    record.walked,
		Totals:         storage.InventoryTotals{ObjectCount: &objects, TotalBytes: &bytes, DatasetBytes: &dataset},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: record.id,
			Path:      "a/b",
			Source:    storage.ObservationSourceLive,
			BeganAt:   record.walked,
			EndedAt:   record.walked,
			Captured:  map[string]bool{"a/b": true, "a/b/c": true},
			Found:     map[string]storage.ObservationRecord{"a/b": directory(files), "a/b/c": directory(files)},
		},
		Ancestors: []storage.AncestorObservation{
			{Path: "a", Record: ancestorDirectory(files + 1)},
			{Path: "", Record: ancestorDirectory(files + 10)},
		},
		KeepsOthers: true,
	}
}

// unregistered is a refresh of the folder x, which is not registered,
// published as manifest against expected.
func (record versionRecord) unregistered(expected, manifest string) storage.InventoryVersionUpdate {
	update := record.update(expected, manifest, 1)
	update.Read.Path, update.Read.UnregisteredTarget, update.Read.KeepUncaptured = "x", true, true
	update.Read.Captured = map[string]bool{}
	update.Read.Found = map[string]storage.ObservationRecord{"x": update.Read.Found["a/b"]}
	update.Ancestors = []storage.AncestorObservation{{Path: "", Record: update.Ancestors[1].Record}}
	return update
}

// TestPublishInventoryVersionRefusesAFolderRegisteredSince publishes a read of
// the folder x, registered since it was read: it is refused and writes nothing.
func TestPublishInventoryVersionRefusesAFolderRegisteredSince(t *testing.T) {
	record := newVersionRecord(t)
	update := record.unregistered(firstManifest, secondManifest)
	registerTestPath(t, record.store, record.id, "x", storage.RegisterPathInput{}, record.walked)
	before := record.state(t)

	_, err := record.store.PublishInventoryVersion(t.Context(), record.id, update)
	if err == nil || errors.Is(err, storage.ErrInventoryVersionChanged) || !strings.Contains(err.Error(), "registered") {
		t.Fatalf("publish = %v, want a refusal for a path registered while it was read", err)
	}
	if after := record.state(t); after != before {
		t.Fatalf("record after a refused publication:\n%s\nwant as before:\n%s", after, before)
	}
}

// TestPublishInventoryVersionRefusesAutomaticRegisteredTarget verifies that a
// registered Bucket folder unregistered and then registered automatically
// during its refresh is refused with ErrPathRecordNotFound and writes nothing.
func TestPublishInventoryVersionRefusesAutomaticRegisteredTarget(t *testing.T) {
	record := newFiguresRecord(t)
	ctx := t.Context()
	// Unregister a/b/c/ manually, then register it automatically via analysis.
	unregister(t, record, "a/b/c/")
	if _, err := record.store.PublishFigures(ctx, record.automaticPublication(t, []string{"a/b/c/"}, nil)); err != nil {
		t.Fatal(err)
	}

	walked := record.listed.Add(time.Hour)
	update := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: firstManifest},
		ManifestSHA256: secondManifest,
		PublishedAt:    walked,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(5)), TotalBytes: new(int64(50))},
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: record.id,
			Path:      "a/b/c/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked,
			EndedAt:   walked,
			Captured:  map[string]bool{"a/b/c/": true},
			Found:     map[string]storage.ObservationRecord{"a/b/c/": prefixOf(2)},
		},
		Ancestors: []storage.AncestorObservation{
			{Path: "a/b/", Record: prefixOf(3)},
			{Path: "a/", Record: prefixOf(4)},
			{Path: "", Record: prefixOf(5)},
		},
		KeepsOthers: true,
	}

	rowBefore, err := record.store.GetRegisteredPath(ctx, record.id.Owner(), "a/b/c/")
	if err != nil || !rowBefore.RegistrationMethod.Automatic() {
		t.Fatalf("a/b/c/ before = (%+v, %v), want automatic registration", rowBefore, err)
	}
	_, err = record.store.PublishInventoryVersion(ctx, record.id, update)
	if !errors.Is(err, storage.ErrPathRecordNotFound) {
		t.Fatalf("PublishInventoryVersion on automatic target = %v, want ErrPathRecordNotFound", err)
	}
	rowAfter, err := record.store.GetRegisteredPath(ctx, record.id.Owner(), "a/b/c/")
	if err != nil || !reflect.DeepEqual(rowAfter.Observation, rowBefore.Observation) {
		t.Fatalf("a/b/c/ observation changed after refusal: got %+v, want %+v", rowAfter.Observation, rowBefore.Observation)
	}
	inUse, ok, err := record.store.InventoryInUse(ctx, record.id)
	if err != nil || !ok || inUse.Handle.ManifestSHA256 != firstManifest {
		t.Fatalf("inventory in use = (%+v, %t, %v), want manifest %s", inUse, ok, err, firstManifest)
	}
}

// TestPublishInventoryVersionClearsFiguresWhenFolderRegistrationsChange
// verifies that when a path inside the refreshed Bucket folder is registered
// or unregistered between counting VersionFigures and publishing the version,
// keepVersionFigures declines and clears the replaced range's figures instead
// of keeping stale complete totals.
func TestPublishInventoryVersionClearsFiguresWhenFolderRegistrationsChange(t *testing.T) {
	for _, change := range []string{"registered", "unregistered"} {
		t.Run(change, func(t *testing.T) {
			record := newFiguresRecord(t)
			ctx := t.Context()
			record.publish(t)

			// Counted figures expect only a/b/ and a/b/c/ under a/b/.
			own := func(objects int64) usage.OwnFigures {
				at := record.listed
				return usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}, Newest: &at, NewestFiles: objects}
			}
			counted := &storage.VersionFigures{
				Prefix:         "a/b/",
				InventoryID:    record.inventory,
				ManifestSHA256: secondManifest,
				Coverage:       storage.InventoryCoverageFull,
				Own:            map[string]usage.OwnFigures{"a/b/": own(1), "a/b/c/": own(1)},
				Old:            map[string]usage.OwnFigures{"a/b/": own(1), "a/b/c/": own(1)},
			}

			if change == "registered" {
				registerTestPath(t, record.store, record.id, "a/b/d/", storage.RegisterPathInput{}, record.listed.Add(time.Minute))
			} else {
				unregister(t, record, "a/b/c/")
			}

			walked := record.listed.Add(time.Hour)
			update := storage.InventoryVersionUpdate{
				Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: firstManifest},
				ManifestSHA256: secondManifest,
				PublishedAt:    walked,
				Totals:         storage.InventoryTotals{ObjectCount: new(int64(5)), TotalBytes: new(int64(50))},
				Coverage:       storage.InventoryCoverageFull,
				Read: storage.PathRead{
					StorageID:      record.id,
					Path:           "a/b/",
					Source:         storage.ObservationSourceLive,
					BeganAt:        walked,
					EndedAt:        walked,
					KeepUncaptured: true,
					Captured:       map[string]bool{"a/b/": true, "a/b/c/": true},
					Found:          map[string]storage.ObservationRecord{"a/b/": prefixOf(2), "a/b/c/": prefixOf(1)},
				},
				Ancestors: []storage.AncestorObservation{
					{Path: "a/", Record: prefixOf(3)},
					{Path: "", Record: prefixOf(5)},
				},
				KeepsOthers: true,
				Figures:     counted,
			}

			if _, err := record.store.PublishInventoryVersion(ctx, record.id, update); err != nil {
				t.Fatalf("PublishInventoryVersion = %v", err)
			}
			stored, err := record.store.StoredFigures(ctx, record.id, "a/b/", false)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Complete {
				t.Fatalf("StoredFigures.Complete = true after %s path in folder, want false (cleared)", change)
			}
			if len(stored.Own) != 0 {
				t.Fatalf("StoredFigures.Own = %+v after %s path in folder, want cleared", stored.Own, change)
			}
		})
	}
}

// state is every row a publication of a version may change, as text.
func (record versionRecord) state(t *testing.T) string {
	t.Helper()
	var state strings.Builder
	for _, query := range []string{
		`SELECT * FROM paths ORDER BY path`,
		`SELECT * FROM inventories ORDER BY inventory_pk`,
		`SELECT * FROM inventory_handles ORDER BY storage_pk`,
		`SELECT storage_pk, registration_generation FROM storage_resources ORDER BY storage_pk`,
	} {
		rows, err := record.store.db.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for index := range values {
				pointers[index] = &values[index]
			}
			if err := rows.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&state, "%v\n", values)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return state.String()
}

func TestPublishInventoryVersionSettlesEveryFigureAtTheNewVersion(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)

	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}

	var manifest, handleManifest []byte
	var handlePublished int64
	var objects, bytes any
	err := record.store.db.QueryRowContext(ctx, `
SELECT
  i.manifest_sha256,
  i.object_count,
  i.total_bytes,
  h.manifest_sha256,
  h.published_at
FROM inventories AS i
JOIN inventory_handles AS h
  ON h.storage_pk = i.storage_pk
 AND h.inventory_pk = i.inventory_pk
WHERE i.inventory_id = ?`, record.inventory[:]).Scan(&manifest, &objects, &bytes, &handleManifest, &handlePublished)
	if err != nil {
		t.Fatal(err)
	}
	if handlePublished != storedTime(record.walked) {
		t.Errorf("the handle's published_at = %d, want the new manifest's, %d", handlePublished, storedTime(record.walked))
	}
	if digestOf(manifest) != secondManifest || digestOf(handleManifest) != secondManifest {
		t.Errorf("manifest = %s on the inventory and %s on its handle, want %s", manifest, handleManifest, secondManifest)
	}
	if objects != int64(13) || bytes != int64(130) {
		t.Errorf("totals = %v files, %v bytes; want 13, 130", objects, bytes)
	}
}

// TestPublishInventoryVersionWritesUnreadEntriesWithCoverage: a version
// writes, with the inventory's coverage, how many entries its listing could
// not read when they alone truncate it. The storage's handle reads both from
// the inventory. A version that is full, or truncated for more, clears the
// count. A count beside a full coverage is refused by the record, and nothing
// is written.
func TestPublishInventoryVersionWritesUnreadEntriesWithCoverage(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)
	recorded := func() (storage.InventoryCoverage, *int64, *int64) {
		t.Helper()
		inventory, err := record.store.GetInventoryRecord(ctx, record.inventory)
		if err != nil || inventory.Result == nil {
			t.Fatalf("inventory = (%+v, %v)", inventory, err)
		}
		handle, attached, err := record.store.GetInventoryHandle(ctx, record.id)
		if err != nil || !attached {
			t.Fatalf("handle = (%v, %v)", attached, err)
		}
		if handle.Coverage != inventory.Result.Coverage {
			t.Fatalf("coverage = %q on the handle, want the inventory's, %q", handle.Coverage, inventory.Result.Coverage)
		}
		return inventory.Result.Coverage, inventory.Result.UnreadEntriesOnly, handle.UnreadEntriesOnly
	}

	update := record.update(firstManifest, secondManifest, 3)
	update.Coverage, update.UnreadEntriesOnly = storage.InventoryCoverageTruncated, new(int64(2))
	if _, err := record.store.PublishInventoryVersion(ctx, record.id, update); err != nil {
		t.Fatal(err)
	}
	if coverage, unread, handle := recorded(); coverage != storage.InventoryCoverageTruncated || unread == nil || *unread != 2 || handle == nil || *handle != 2 {
		t.Fatalf("after a version truncated by 2 unread entries alone: %s, %v on the inventory, %v on its handle", coverage, unread, handle)
	}

	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(secondManifest, thirdManifest, 3)); err != nil {
		t.Fatal(err)
	}
	if coverage, unread, handle := recorded(); coverage != storage.InventoryCoverageFull || unread != nil || handle != nil {
		t.Fatalf("after a full version: %s, %v on the inventory, %v on its handle; want full with none", coverage, unread, handle)
	}

	refused := record.update(thirdManifest, strings.Repeat("4", 64), 3)
	refused.UnreadEntriesOnly = new(int64(2))
	before := record.state(t)
	if _, err := record.store.PublishInventoryVersion(ctx, record.id, refused); err == nil {
		t.Fatal("a full version with unread entries alone was published")
	}
	if after := record.state(t); after != before {
		t.Fatalf("record after a refused publication:\n%s\nwant as before:\n%s", after, before)
	}
}

// TestPathsNameAnInventoryFigureVersionOnce: a path row holds one shared
// lineage pair (observation_inventory_id, observation_version_stamp_sha256).
// An inventory observation must have a non-null stamp (inventory ID
// nullable); a live observation must have both columns NULL or both set.
func TestPathsNameAnInventoryFigureVersionOnce(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)
	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}

	other := extid.Payload{0xb2}
	// An inventory observation without a stamp is refused.
	if _, err := record.store.db.ExecContext(ctx, `UPDATE paths SET observation_version_stamp_sha256 = NULL WHERE path = 'a'`); err == nil {
		t.Fatal("an inventory figure without a version stamp was accepted")
	}
	// A live observation with only one half of the pair is refused.
	if _, err := record.store.db.ExecContext(ctx, `UPDATE paths SET observation_inventory_id = ?, observation_version_stamp_sha256 = NULL WHERE path = 'a/b'`, other[:]); err == nil {
		t.Fatal("a live figure with only observation_inventory_id was accepted")
	}
	// A live observation with a complete version pair is accepted.
	if _, err := record.store.db.ExecContext(ctx, `UPDATE paths SET observation_inventory_id = ?, observation_version_stamp_sha256 = ? WHERE path = 'a/b'`, other[:], storedDigest(thirdManifest)); err != nil {
		t.Fatalf("a live figure's version pair: %v", err)
	}
}

// TestPublishInventoryVersionRefusesWithoutWriting compares every column of
// the rows a version may change, before and after each refusal. The
// conformance suite reads the record through Store, which does not give every
// column: inventories.dataset_bytes is one it leaves out.
func TestPublishInventoryVersionRefusesWithoutWriting(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, record versionRecord) storage.InventoryVersionUpdate
		want    error
	}{
		{
			name: "stale manifest",
			prepare: func(t *testing.T, record versionRecord) storage.InventoryVersionUpdate {
				if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
					t.Fatal(err)
				}
				return record.update(firstManifest, thirdManifest, 5)
			},
			want: storage.ErrInventoryVersionChanged,
		},
		{
			name: "another inventory in use",
			prepare: func(t *testing.T, record versionRecord) storage.InventoryVersionUpdate {
				putExternalInUse(t, record.store, record.id, extid.Payload{0xb2}, thirdManifest, record.listed)
				return record.update(firstManifest, secondManifest, 3)
			},
			want: storage.ErrInventoryVersionChanged,
		},
		{
			name: "stale manifest of a read of a folder not registered",
			prepare: func(t *testing.T, record versionRecord) storage.InventoryVersionUpdate {
				if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
					t.Fatal(err)
				}
				return record.unregistered(firstManifest, thirdManifest)
			},
			want: storage.ErrInventoryVersionChanged,
		},
		{
			name: "ancestor derived from a figure no longer of the version",
			prepare: func(t *testing.T, record versionRecord) storage.InventoryVersionUpdate {
				size := int64(7)
				setObservation(t, record.store, record.id, "a", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}, ObservedAt: record.listed})
				update := record.update(firstManifest, secondManifest, 3)
				update.Ancestors[0].FromSaved = true
				return update
			},
			want: storage.ErrInventoryVersionChanged,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newVersionRecord(t)
			update := test.prepare(t, record)
			before := record.state(t)

			_, err := record.store.PublishInventoryVersion(t.Context(), record.id, update)
			if !errors.Is(err, test.want) {
				t.Fatalf("publish = %v, want %v", err, test.want)
			}
			if after := record.state(t); after != before {
				t.Fatalf("record after a refused publication:\n%s\nwant as before:\n%s", after, before)
			}
		})
	}
}

func TestPublishInventoryVersionAcceptsAnAncestorOfTheExpectedVersion(t *testing.T) {
	record := newVersionRecord(t)
	inventory := record.inventory
	size := int64(7)
	publishObservation(t, record.store, record.id, "a", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}, ObservedAt: record.listed, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: firstManifest})

	update := record.update(firstManifest, secondManifest, 3)
	update.Ancestors[0].FromSaved = true
	if _, err := record.store.PublishInventoryVersion(t.Context(), record.id, update); err != nil {
		t.Fatal(err)
	}
	row, err := record.store.GetRegisteredPath(t.Context(), record.id.Owner(), "a")
	if err != nil || row.Observation == nil || row.Observation.Run != secondManifest || row.Observation.Stats.Count != 4 {
		t.Fatalf("a = (%+v, %v), want 4 files at the second manifest", row.Observation, err)
	}
}

func TestPublishInventoryVersionLetsOnePublisherOfAVersionWin(t *testing.T) {
	record := newVersionRecord(t)
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, manifest := range []string{secondManifest, thirdManifest} {
		go func() {
			<-start
			_, err := record.store.PublishInventoryVersion(context.Background(), record.id, record.update(firstManifest, manifest, 3))
			errs <- err
		}()
	}
	close(start)

	var won, lost int
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			won++
		case errors.Is(err, storage.ErrInventoryVersionChanged):
			lost++
		default:
			t.Fatal(err)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("%d publishers won and %d lost, want one of each", won, lost)
	}
}

func TestPublishInventoryVersionLeavesAnotherInventoryReadable(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)
	other := extid.Payload{0xb2}
	putExternalInUse(t, record.store, record.id, other, thirdManifest, record.listed)
	putExternalInUse(t, record.store, record.id, record.inventory, firstManifest, record.listed)
	before, err := record.store.GetInventoryRecord(ctx, other)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}
	after, err := record.store.GetInventoryRecord(ctx, other)
	if err != nil || !reflect.DeepEqual(after.Result, before.Result) {
		t.Fatalf("other inventory after a version of the one in use = (%+v, %v), want %+v", after.Result, err, before.Result)
	}

	later := record.walked.Add(time.Hour)
	size := int64(70)
	read := storage.PathRead{
		StorageID:   record.id,
		Path:        "a/b/c",
		Source:      storage.ObservationSourceInventory,
		InventoryID: &other,
		Run:         thirdManifest,
		BeganAt:     later,
		EndedAt:     later,
		Captured:    map[string]bool{"a/b/c": true},
		Found:       map[string]storage.ObservationRecord{"a/b/c": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 7, Bytes: size, SizeBytes: &size}}},
	}
	fence := storage.NamedListingFence{InventoryID: other, ManifestSHA256: thirdManifest}
	if _, err := record.store.PublishNamedRefresh(ctx, record.id, fence, read); err != nil {
		t.Fatal(err)
	}
	row, err := record.store.GetRegisteredPath(ctx, record.id.Owner(), "a/b/c")
	if err != nil || row.Observation == nil || *row.Observation.InventoryID != other || row.Observation.Run != thirdManifest {
		t.Fatalf("a/b/c after a refresh from the other inventory = (%+v, %v)", row.Observation, err)
	}
}

func TestUseOfAnInventoryReadAtAReplacedVersionIsRedone(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)
	stale := externalUse(record.id, record.inventory, firstManifest, record.listed)
	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}
	other := extid.Payload{0xb2}
	putExternalInUse(t, record.store, record.id, other, thirdManifest, record.listed)
	before := record.state(t)

	_, err := record.store.PutInventoryInUse(ctx, stale, record.walked)
	if !errors.Is(err, storage.ErrSelectionChanged) {
		t.Fatalf("use of a read of the replaced version = %v, want %v", err, storage.ErrSelectionChanged)
	}
	if after := record.state(t); after != before {
		t.Fatalf("record after a refused use:\n%s\nwant as before:\n%s", after, before)
	}
}

// TestStatusDoesNotCountAVersionsFiguresAsNewer: figures a folder refresh
// settled into the inventory in use were observed after its listing ended
// and are figures of that inventory, so the storage has no observation
// newer than its inventory; a live read of a path after it is one.
func TestStatusDoesNotCountAVersionsFiguresAsNewer(t *testing.T) {
	record := newVersionRecord(t)
	ctx := t.Context()
	newer := func() int64 {
		t.Helper()
		status, err := record.store.ReadStatus(ctx, storage.StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return status.Counts.NewerObservationStorageCount
	}

	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}
	if count := newer(); count != 0 {
		t.Fatalf("storages with observations newer than their inventory = %d after a version was published, want 0", count)
	}

	later := record.walked.Add(time.Minute)
	directory := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{SizeBytes: new(int64)}}
	live := storage.PathRead{StorageID: record.id, Path: "a/b/c", Source: storage.ObservationSourceLive, BeganAt: later, EndedAt: later, Captured: map[string]bool{"a/b/c": true}, Found: map[string]storage.ObservationRecord{"a/b/c": directory}}
	if _, err := record.store.PublishPathRefresh(ctx, record.id, live); err != nil {
		t.Fatal(err)
	}
	if count := newer(); count != 1 {
		t.Fatalf("storages with observations newer than their inventory = %d after a live read, want 1", count)
	}
}

// TestPublishInventoryVersionObservationLineage verifies O(1) observation
// lineage carry, O(1) invalidation on KeepsOthers=false, multi-hop
// M1 -> M2 (true) -> M3 (true) -> M4 (false) including SettleAncestors
// (FromSaved) and every read path, and that late writers targeting M1 after
// M2 published cannot spoof M2.
func TestPublishInventoryVersionObservationLineage(t *testing.T) {
	ctx := t.Context()
	fourthManifest := strings.Repeat("4", 64)

	rawPathState := func(t *testing.T, store *Store, path string) (run, ver string, gen int64) {
		t.Helper()
		var rawSource *string
		var rawStamp []byte
		if err := store.db.QueryRowContext(ctx,
			`SELECT observation_source, observation_version_stamp_sha256, refresh_generation FROM paths WHERE path = ?`, path,
		).Scan(&rawSource, &rawStamp, &gen); err != nil {
			t.Fatalf("SELECT raw state for %q: %v", path, err)
		}
		if rawSource != nil && rawStamp != nil {
			if *rawSource == string(storage.ObservationSourceInventory) {
				run = digestOf(rawStamp)
			} else {
				ver = digestOf(rawStamp)
			}
		}
		return run, ver, gen
	}

	rawHandleLineage := func(t *testing.T, store *Store) (manifest, lineage string) {
		t.Helper()
		var storedManifest, storedLineage []byte
		if err := store.db.QueryRowContext(ctx,
			`SELECT manifest_sha256, observation_lineage_sha256 FROM inventory_handles`,
		).Scan(&storedManifest, &storedLineage); err != nil {
			t.Fatalf("SELECT handle lineage: %v", err)
		}
		return digestOf(storedManifest), digestOf(storedLineage)
	}

	assertAllReadsReport := func(t *testing.T, store *Store, id extid.StorageID, path string, want storage.InventoryVersion) {
		t.Helper()
		// 1. GetRegisteredPath
		single, err := store.GetRegisteredPath(ctx, id.Owner(), path)
		if err != nil || single.Observation == nil {
			t.Fatalf("GetRegisteredPath(%q) = (%+v, %v)", path, single, err)
		}
		if got, ok := single.Observation.FromVersion(); !ok || got != want {
			t.Errorf("GetRegisteredPath(%q).FromVersion() = (%+v, %t), want %+v", path, got, ok, want)
		}

		// 2. GetMetadataState
		meta, err := store.GetMetadataState(ctx, id.Owner(), path)
		if err != nil || meta.Registration == nil || meta.Registration.Observation == nil {
			t.Fatalf("GetMetadataState(%q) = (%+v, %v)", path, meta, err)
		}
		if got, ok := meta.Registration.Observation.FromVersion(); !ok || got != want {
			t.Errorf("GetMetadataState(%q).FromVersion() = (%+v, %t), want %+v", path, got, ok, want)
		}

		// 3. ListRegistrationsForPaths
		children, err := store.ListRegistrationsForPaths(ctx, id, []string{path})
		if err != nil || len(children) != 1 || children[0].Observation == nil {
			t.Fatalf("ListRegistrationsForPaths(%q) = (%+v, %v)", path, children, err)
		}
		if got, ok := children[0].Observation.FromVersion(); !ok || got != want {
			t.Errorf("ListRegistrationsForPaths(%q).FromVersion() = (%+v, %t), want %+v", path, got, ok, want)
		}

		// 4. QueryPaths (page + group members)
		page, err := store.QueryPaths(ctx, storage.PathQuery{
			Filter:    storage.PathFilter{StorageIDs: []extid.StorageID{id}, Path: &path},
			Limit:     10,
			Summary:   true,
			GroupKeys: []string{"team"},
		})
		if err != nil {
			t.Fatalf("QueryPaths(%q): %v", path, err)
		}
		var foundPage, foundGroup bool
		for _, rec := range page.Records {
			if rec.Path != path {
				continue
			}
			foundPage = true
			if got, ok := rec.Observation.FromVersion(); !ok || got != want {
				t.Errorf("QueryPaths.Records(%q).FromVersion() = (%+v, %t), want %+v", path, got, ok, want)
			}
		}
		if !foundPage {
			t.Errorf("QueryPaths.Records omitted %q", path)
		}
		for _, member := range page.GroupMembers {
			if member.Path != path {
				continue
			}
			foundGroup = true
			// GroupMembers selects WrittenInto (not observation_run); check WrittenInto when live.
			if member.Observation != nil && member.Observation.WrittenInto != nil && *member.Observation.WrittenInto != want {
				t.Errorf("QueryPaths.GroupMembers(%q).WrittenInto = %+v, want %+v", path, member.Observation.WrittenInto, want)
			}
		}
		if !foundGroup {
			t.Errorf("QueryPaths.GroupMembers omitted %q", path)
		}
	}

	t.Run("O1CarryAndMultiHopAndKeepsOthersFalse", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		seedFigure(t, store, id, "untouched/inv", observation.KindDirectory, 5, inv, firstManifest, false, record.listed)
		seedFigure(t, store, id, "untouched/live", observation.KindDirectory, 2, inv, firstManifest, true, record.listed)
		seedFigure(t, store, id, "a", observation.KindDirectory, 4, inv, firstManifest, false, record.listed)
		seedFigure(t, store, id, "", observation.KindDirectory, 10, inv, firstManifest, false, record.listed)

		_, _, invGenBefore := rawPathState(t, store, "untouched/inv")
		_, _, liveGenBefore := rawPathState(t, store, "untouched/live")

		// Hop 1: M1 -> M2 (KeepsOthers=true), with FromSaved=true on "a".
		hop1 := record.update(firstManifest, secondManifest, 3)
		hop1.Ancestors[0].FromSaved = true
		if _, err := store.PublishInventoryVersion(ctx, id, hop1); err != nil {
			t.Fatalf("hop 1 (M1->M2): %v", err)
		}

		// Handle advanced manifest to M2 while keeping lineage at M1.
		gotMan, gotLin := rawHandleLineage(t, store)
		if gotMan != secondManifest || gotLin != firstManifest {
			t.Fatalf("after hop 1 handle = (%s, %s), want (%s, %s)", gotMan, gotLin, secondManifest, firstManifest)
		}

		// Untouched rows were NOT rewritten on disk: raw stamp stays M1, refresh_generation unchanged.
		if run, _, gen := rawPathState(t, store, "untouched/inv"); run != firstManifest || gen != invGenBefore {
			t.Errorf("untouched/inv raw after hop 1 = (run=%s, gen=%d), want (%s, %d)", run, gen, firstManifest, invGenBefore)
		}
		if _, ver, gen := rawPathState(t, store, "untouched/live"); ver != firstManifest || gen != liveGenBefore {
			t.Errorf("untouched/live raw after hop 1 = (ver=%s, gen=%d), want (%s, %d)", ver, gen, firstManifest, liveGenBefore)
		}
		// Touched rows written in hop 1 are stamped with lineage (M1), NOT M2.
		if _, ver, _ := rawPathState(t, store, "a/b"); ver != firstManifest {
			t.Errorf("a/b raw version_manifest_sha256 after hop 1 = %s, want lineage %s", ver, firstManifest)
		}
		if run, _, _ := rawPathState(t, store, "a"); run != firstManifest {
			t.Errorf("a raw observation_run after hop 1 = %s, want lineage %s", run, firstManifest)
		}

		// Every API read path reports M2 for both untouched and touched paths!
		v2 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: secondManifest}
		for _, p := range []string{"untouched/inv", "untouched/live", "a/b", "a/b/c", "a", ""} {
			assertAllReadsReport(t, store, id, p, v2)
		}

		// Also verify a PublishPathRefresh / PublishRegistrationObservation at M2 stamps lineage M1 so it carries to M3.
		registerTestPath(t, store, id, "fresh", storage.RegisterPathInput{}, record.walked)
		claim, err := store.ClaimRegistrationObservation(ctx, id, "fresh", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		freshSize := int64(30)
		freshObs := storage.ObservationRecord{
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Stats:        &storage.StatsRecord{Count: 3, Bytes: freshSize, SizeBytes: &freshSize},
			ObservedFrom: &record.walked,
			ObservedAt:   record.walked,
			Source:       storage.ObservationSourceInventory,
			InventoryID:  &inv,
			Run:          secondManifest,
		}
		if published, err := store.PublishRegistrationObservation(ctx, id, "fresh", claim, freshObs, false); err != nil || !published {
			t.Fatalf("PublishRegistrationObservation at M2 = (%t, %v), want (true, nil)", published, err)
		}
		if run, _, _ := rawPathState(t, store, "fresh"); run != firstManifest {
			t.Errorf("fresh raw observation_run = %s, want lineage %s", run, firstManifest)
		}

		// Hop 2: M2 -> M3 (KeepsOthers=true), with FromSaved=true on "a" (proving SettleAncestors translates L -> M2!).
		record.walked = record.walked.Add(time.Hour)
		hop2 := record.update(secondManifest, thirdManifest, 4)
		hop2.Ancestors[0].FromSaved = true
		if _, err := store.PublishInventoryVersion(ctx, id, hop2); err != nil {
			t.Fatalf("hop 2 (M2->M3): %v", err)
		}
		gotMan, gotLin = rawHandleLineage(t, store)
		if gotMan != thirdManifest || gotLin != firstManifest {
			t.Fatalf("after hop 2 handle = (%s, %s), want (%s, %s)", gotMan, gotLin, thirdManifest, firstManifest)
		}
		// Untouched rows STILL untouched on disk!
		if run, _, gen := rawPathState(t, store, "untouched/inv"); run != firstManifest || gen != invGenBefore {
			t.Errorf("untouched/inv raw after hop 2 = (run=%s, gen=%d), want (%s, %d)", run, gen, firstManifest, invGenBefore)
		}
		if _, ver, gen := rawPathState(t, store, "untouched/live"); ver != firstManifest || gen != liveGenBefore {
			t.Errorf("untouched/live raw after hop 2 = (ver=%s, gen=%d), want (%s, %d)", ver, gen, firstManifest, liveGenBefore)
		}
		v3 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: thirdManifest}
		for _, p := range []string{"untouched/inv", "untouched/live", "fresh", "a/b", "a/b/c", "a", ""} {
			assertAllReadsReport(t, store, id, p, v3)
		}

		// Hop 3: M3 -> M4 (KeepsOthers=false) retires the carried lineage (L=M1 != M3),
		// materializing M3 onto rows carried/written at M3 so they stay at M3 (not M1 or M4).
		record.walked = record.walked.Add(time.Hour)
		hop3 := record.update(thirdManifest, fourthManifest, 5)
		hop3.KeepsOthers = false
		if _, err := store.PublishInventoryVersion(ctx, id, hop3); err != nil {
			t.Fatalf("hop 3 (M3->M4 KeepsOthers=false): %v", err)
		}
		gotMan, gotLin = rawHandleLineage(t, store)
		if gotMan != fourthManifest || gotLin != fourthManifest {
			t.Fatalf("after hop 3 handle = (%s, %s), want (%s, %s)", gotMan, gotLin, fourthManifest, fourthManifest)
		}
		// Untouched rows materialized to M3 (with refresh_generation unchanged) and read as M3 (stale vs M4).
		if run, _, gen := rawPathState(t, store, "untouched/inv"); run != thirdManifest || gen != invGenBefore {
			t.Errorf("untouched/inv raw after hop 3 = (run=%s, gen=%d), want (%s, %d)", run, gen, thirdManifest, invGenBefore)
		}
		v4 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: fourthManifest}
		for _, p := range []string{"untouched/inv", "untouched/live", "fresh"} {
			assertAllReadsReport(t, store, id, p, v3)
		}
		for _, p := range []string{"a/b", "a/b/c", "a", ""} {
			assertAllReadsReport(t, store, id, p, v4)
		}
	})

	t.Run("SingleHopKeepsOthersFalseIsO1", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		seedFigure(t, store, id, "untouched/inv", observation.KindDirectory, 5, inv, firstManifest, false, record.listed)
		_, _, genBefore := rawPathState(t, store, "untouched/inv")

		// When L == manifest (M1 == M1), KeepsOthers=false advances lineage in O(1) without touching untouched rows.
		update := record.update(firstManifest, secondManifest, 3)
		update.KeepsOthers = false
		if _, err := store.PublishInventoryVersion(ctx, id, update); err != nil {
			t.Fatal(err)
		}
		gotMan, gotLin := rawHandleLineage(t, store)
		if gotMan != secondManifest || gotLin != secondManifest {
			t.Fatalf("handle = (%s, %s), want (%s, %s)", gotMan, gotLin, secondManifest, secondManifest)
		}
		if run, _, gen := rawPathState(t, store, "untouched/inv"); run != firstManifest || gen != genBefore {
			t.Errorf("untouched/inv raw = (run=%s, gen=%d), want (%s, %d)", run, gen, firstManifest, genBefore)
		}
		assertAllReadsReport(t, store, id, "untouched/inv", storage.InventoryVersion{InventoryID: inv, ManifestSHA256: firstManifest})
		assertAllReadsReport(t, store, id, "a/b", storage.InventoryVersion{InventoryID: inv, ManifestSHA256: secondManifest})
	})

	t.Run("RetireByKeepsOthersFalsePreservesM2", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		seedFigure(t, store, id, "untouched", observation.KindDirectory, 5, inv, firstManifest, false, record.listed)

		// Hop 1: M1 -> M2 (KeepsOthers=true) writes a/b, a/b/c, a, "" with L=M1.
		if _, err := store.PublishInventoryVersion(ctx, id, record.update(firstManifest, secondManifest, 3)); err != nil {
			t.Fatal(err)
		}
		// Write a fresh path at M2 (stored with L=M1 on disk).
		registerTestPath(t, store, id, "written-at-m2", storage.RegisterPathInput{}, record.walked)
		claim, err := store.ClaimRegistrationObservation(ctx, id, "written-at-m2", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		size := int64(40)
		obsAtM2 := storage.ObservationRecord{
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Stats:        &storage.StatsRecord{Count: 4, Bytes: size, SizeBytes: &size},
			ObservedFrom: &record.walked,
			ObservedAt:   record.walked,
			Source:       storage.ObservationSourceInventory,
			InventoryID:  &inv,
			Run:          secondManifest,
		}
		if published, err := store.PublishRegistrationObservation(ctx, id, "written-at-m2", claim, obsAtM2, false); err != nil || !published {
			t.Fatalf("PublishRegistrationObservation at M2 = (%t, %v)", published, err)
		}
		if run, _, _ := rawPathState(t, store, "written-at-m2"); run != firstManifest {
			t.Fatalf("written-at-m2 raw before retire = %s, want lineage %s", run, firstManifest)
		}

		// Hop 2: M2 -> M3 (KeepsOthers=false) retires L=M1.
		record.walked = record.walked.Add(time.Hour)
		hop2 := record.update(secondManifest, thirdManifest, 6)
		hop2.KeepsOthers = false
		if _, err := store.PublishInventoryVersion(ctx, id, hop2); err != nil {
			t.Fatal(err)
		}
		// Both written-at-m2 and untouched (carried to M2) must read as M2, NOT M1!
		v2 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: secondManifest}
		v3 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: thirdManifest}
		assertAllReadsReport(t, store, id, "written-at-m2", v2)
		assertAllReadsReport(t, store, id, "untouched", v2)
		assertAllReadsReport(t, store, id, "a/b", v3)
	})

	t.Run("RetireByClearInventoryPreservesM2", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		seedFigure(t, store, id, "untouched", observation.KindDirectory, 5, inv, firstManifest, false, record.listed)

		// Hop 1: M1 -> M2 (KeepsOthers=true): a/b (live WrittenInto), a (inventory), untouched all hold L=M1 on disk.
		if _, err := store.PublishInventoryVersion(ctx, id, record.update(firstManifest, secondManifest, 3)); err != nil {
			t.Fatal(err)
		}
		if _, ver, _ := rawPathState(t, store, "a/b"); ver != firstManifest {
			t.Fatalf("a/b raw before clear = %s, want lineage %s", ver, firstManifest)
		}

		// Detach the inventory in use via ClearInventory.
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ClearInventory(ctx, sqlcgen.New(tx), id); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		// Every M2 figure (live WrittenInto and inventory Run) must still read as M2, NOT M1!
		v2 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: secondManifest}
		for _, p := range []string{"a/b", "a/b/c", "a", "", "untouched"} {
			assertAllReadsReport(t, store, id, p, v2)
		}
	})

	t.Run("RetireByHandleSwitchAndReattachPreservesM2", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		seedFigure(t, store, id, "untouched", observation.KindDirectory, 5, inv, firstManifest, false, record.listed)

		// Hop 1: M1 -> M2 (KeepsOthers=true): rows hold L=M1 on disk, read as M2.
		if _, err := store.PublishInventoryVersion(ctx, id, record.update(firstManifest, secondManifest, 3)); err != nil {
			t.Fatal(err)
		}

		// Switch handle to another inventory (other at thirdManifest).
		other := extid.Payload{0xb2}
		putExternalInUse(t, store, id, other, thirdManifest, record.listed)

		// Observations from inv written/carried at M2 must preserve M2, NOT revert to M1!
		v2 := storage.InventoryVersion{InventoryID: inv, ManifestSHA256: secondManifest}
		for _, p := range []string{"a/b", "a/b/c", "a", "", "untouched"} {
			assertAllReadsReport(t, store, id, p, v2)
		}

		// Re-attaching inv at M2 keeps those M2 rows current at M2 cleanly!
		if result, err := store.PutInventoryInUse(ctx, externalUse(id, inv, secondManifest, record.listed), record.walked.Add(time.Hour)); err != nil || result.Refusal != nil {
			t.Fatalf("re-attach inv at M2 = (%+v, %v)", result, err)
		}
		for _, p := range []string{"a/b", "a/b/c", "a", "", "untouched"} {
			assertAllReadsReport(t, store, id, p, v2)
		}
	})

	t.Run("LateWritersTargetingM1AfterM2CannotSpoofM2", func(t *testing.T) {
		record := newVersionRecord(t)
		store, id, inv := record.store, record.id, record.inventory
		registerTestPath(t, store, id, "late", storage.RegisterPathInput{}, record.listed.Add(-time.Hour))

		// Take a registration claim while M1 is in use (M1 == L).
		claimAtM1, err := store.ClaimRegistrationObservation(ctx, id, "late", 0, false)
		if err != nil {
			t.Fatal(err)
		}

		// Publish M1 -> M2 (KeepsOthers=true): now manifest=M2, lineage=M1.
		if _, err := store.PublishInventoryVersion(ctx, id, record.update(firstManifest, secondManifest, 3)); err != nil {
			t.Fatal(err)
		}
		gotMan, gotLin := rawHandleLineage(t, store)
		if gotMan != secondManifest || gotLin != firstManifest {
			t.Fatalf("handle = (%s, %s), want (%s, %s)", gotMan, gotLin, secondManifest, firstManifest)
		}

		later := record.walked.Add(time.Hour)
		size := int64(20)
		staleInvObs := storage.ObservationRecord{
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Stats:        &storage.StatsRecord{Count: 2, Bytes: size, SizeBytes: &size},
			ObservedFrom: &record.listed,
			ObservedAt:   later,
			Source:       storage.ObservationSourceInventory,
			InventoryID:  &inv,
			Run:          firstManifest,
		}
		staleWrittenObs := storage.ObservationRecord{
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Stats:        &storage.StatsRecord{Count: 2, Bytes: size, SizeBytes: &size},
			ObservedFrom: &record.listed,
			ObservedAt:   later,
			Source:       storage.ObservationSourceLive,
			WrittenInto:  &storage.InventoryVersion{InventoryID: inv, ManifestSHA256: firstManifest},
		}

		// 1. PublishInventoryVersion expecting M1 is refused.
		if _, err := store.PublishInventoryVersion(ctx, id, record.update(firstManifest, thirdManifest, 9)); !errors.Is(err, storage.ErrInventoryVersionChanged) {
			t.Errorf("stale PublishInventoryVersion = %v, want ErrInventoryVersionChanged", err)
		}

		// 2. PublishPathRefresh from inventory M1 is refused.
		if _, err := store.PublishPathRefresh(ctx, id, storage.PathRead{
			StorageID:   id,
			Path:        "late",
			Source:      storage.ObservationSourceInventory,
			InventoryID: &inv,
			Run:         firstManifest,
			BeganAt:     later,
			EndedAt:     later,
			Captured:    map[string]bool{"late": true},
			Found:       map[string]storage.ObservationRecord{"late": staleInvObs},
		}); !errors.Is(err, storage.ErrInventoryVersionChanged) {
			t.Errorf("stale inventory PublishPathRefresh = %v, want ErrInventoryVersionChanged", err)
		}

		// 3. PublishPathRefresh with live WrittenInto=M1 is refused (cannot spoof M2 via lineage collision).
		if _, err := store.PublishPathRefresh(ctx, id, storage.PathRead{
			StorageID:   id,
			Path:        "late",
			Source:      storage.ObservationSourceLive,
			WrittenInto: &storage.InventoryVersion{InventoryID: inv, ManifestSHA256: firstManifest},
			BeganAt:     later,
			EndedAt:     later,
			Captured:    map[string]bool{"late": true},
			Found:       map[string]storage.ObservationRecord{"late": staleWrittenObs},
		}); !errors.Is(err, storage.ErrInventoryVersionChanged) {
			t.Errorf("stale WrittenInto PublishPathRefresh = %v, want ErrInventoryVersionChanged", err)
		}

		// 4. PublishNamedRefresh fenced at M1 is refused.
		if _, err := store.PublishNamedRefresh(ctx, id, storage.NamedListingFence{InventoryID: inv, ManifestSHA256: firstManifest}, storage.PathRead{
			StorageID:   id,
			Path:        "late",
			Source:      storage.ObservationSourceInventory,
			InventoryID: &inv,
			Run:         firstManifest,
			BeganAt:     later,
			EndedAt:     later,
			Captured:    map[string]bool{"late": true},
			Found:       map[string]storage.ObservationRecord{"late": staleInvObs},
		}); err == nil {
			t.Errorf("stale PublishNamedRefresh succeeded, want refusal")
		}

		// 5. PublishRegistrationObservation claimed at M1 is refused.
		if published, err := store.PublishRegistrationObservation(ctx, id, "late", claimAtM1, staleInvObs, false); !errors.Is(err, storage.ErrInventoryHandleChanged) || published {
			t.Errorf("stale PublishRegistrationObservation = (%t, %v), want (false, ErrInventoryHandleChanged)", published, err)
		}

		// 6. PublishPassedOverObservation carrying M1 (inventory or WrittenInto) is refused so it cannot spoof M2.
		if published, err := store.PublishPassedOverObservation(ctx, id, "late", claimAtM1, staleInvObs, false); !errors.Is(err, storage.ErrInventoryVersionChanged) || published {
			t.Errorf("stale inventory PublishPassedOverObservation = (%t, %v), want (false, ErrInventoryVersionChanged)", published, err)
		}
		if published, err := store.PublishPassedOverObservation(ctx, id, "late", claimAtM1, staleWrittenObs, false); !errors.Is(err, storage.ErrInventoryVersionChanged) || published {
			t.Errorf("stale WrittenInto PublishPassedOverObservation = (%t, %v), want (false, ErrInventoryVersionChanged)", published, err)
		}

		// Confirm "late" was never written by any of the rejected late writers.
		row, err := store.GetRegisteredPath(ctx, id.Owner(), "late")
		if err != nil || row.Observation != nil {
			t.Fatalf("late after rejected writers = (%+v, %v), want unobserved", row.Observation, err)
		}
	})
}
