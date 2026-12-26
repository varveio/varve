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
		`SELECT storage_pk, inventory_id FROM storage_resources ORDER BY storage_pk`,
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

	var manifest, handleManifest, handlePublished string
	var objects, bytes, dataset any
	err := record.store.db.QueryRowContext(ctx, `
SELECT
  i.manifest_sha256,
  i.object_count,
  i.total_bytes,
  i.dataset_bytes,
  h.manifest_sha256,
  h.published_at
FROM inventories AS i
JOIN inventory_handles AS h
  ON h.storage_pk = i.storage_pk
WHERE i.id = ?`, record.inventory[:]).Scan(&manifest, &objects, &bytes, &dataset, &handleManifest, &handlePublished)
	if err != nil {
		t.Fatal(err)
	}
	if handlePublished != formatTime(record.walked) {
		t.Errorf("the handle's published_at = %s, want the new manifest's, %s", handlePublished, formatTime(record.walked))
	}
	if manifest != secondManifest || handleManifest != secondManifest {
		t.Errorf("manifest = %s on the inventory and %s on its handle, want %s", manifest, handleManifest, secondManifest)
	}
	if objects != int64(13) || bytes != int64(130) || dataset != int64(4096) {
		t.Errorf("totals = %v files, %v bytes, %v dataset; want 13, 130, 4096", objects, bytes, dataset)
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

// TestPathsNameAnInventoryFigureVersionOnce: a figure read from an
// inventory names the version it is in by its own inventory and run, so
// the record refuses a second pair beside it, which could name another.
func TestPathsNameAnInventoryFigureVersionOnce(t *testing.T) {
	ctx := t.Context()
	record := newVersionRecord(t)
	if _, err := record.store.PublishInventoryVersion(ctx, record.id, record.update(firstManifest, secondManifest, 3)); err != nil {
		t.Fatal(err)
	}

	other := extid.Payload{0xb2}
	_, err := record.store.db.ExecContext(ctx, `UPDATE paths SET version_inventory_id = ?, version_manifest_sha256 = ? WHERE path = 'a'`, other[:], thirdManifest)
	if err == nil {
		t.Fatal("an inventory figure was given another version pair")
	}
	if _, err := record.store.db.ExecContext(ctx, `UPDATE paths SET version_inventory_id = ?, version_manifest_sha256 = ? WHERE path = 'a/b'`, other[:], thirdManifest); err != nil {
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
