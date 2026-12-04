// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// useRecord is a Bucket with two registered paths, the root and a, both
// registered before any listing began, and a second Bucket that holds the
// folders of its managed inventories.
type useRecord struct {
	path   string
	store  *Store
	bucket extid.StorageID
	holder extid.StorageID
}

var useBegan = inventoryTestTime.Add(time.Hour)

func newUseRecord(t *testing.T) useRecord {
	t.Helper()
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetListingHome(filepath.Dir(path))

	record := useRecord{path: path, store: store, bucket: testInventoryBucket(t, store, 1), holder: testInventoryBucket(t, store, 9)}
	for _, registered := range []string{"", "a"} {
		if _, err := store.RegisterPath(t.Context(), record.bucket, registered, nil, inventoryTestTime); err != nil {
			t.Fatal(err)
		}
	}
	return record
}

// completed records a managed inventory of the Bucket that completed
// after a listing that ended at ended, and registers its folder.
func (record useRecord) completed(t *testing.T, value byte, ended time.Time) extid.Payload {
	t.Helper()
	id := insertTestInventory(t, record.store, record.bucket, value)
	count := int64(1)
	settleTestListing(t, record.store, storage.ListingSettlement{
		ID:         id,
		StorageID:  record.bucket,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: ended,
		Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, ListingStartedAt: &useBegan, ListingFinishedAt: ended, ManifestSHA256: strings.Repeat("a", 64)},
	})

	folder := storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"varve.inventory_id": extid.NewInventoryID(id).String()}}
	if _, err := record.store.RegisterPathWithMetadata(t.Context(), record.holder, record.folder(id), folder, inventoryTestTime); err != nil {
		t.Fatal(err)
	}
	return id
}

func (record useRecord) folder(id extid.Payload) string {
	return "inventories/" + extid.NewInventoryID(id).String()
}

// use is putting id in use with a read, prepared now, that ended at ended,
// captured the paths registered now, and found an object at each of them.
func (record useRecord) use(t *testing.T, id extid.Payload, ended time.Time) storage.InventoryUse {
	t.Helper()
	rows, err := record.store.RegisteredPathsUnder(t.Context(), record.bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	read := storage.PathRead{
		StorageID:   record.bucket,
		Source:      storage.ObservationSourceInventory,
		InventoryID: &id,
		Run:         strings.Repeat("a", 64),
		BeganAt:     useBegan,
		EndedAt:     ended,
		Captured:    map[string]bool{},
		Found:       map[string]storage.ObservationRecord{},
	}
	for _, row := range rows {
		read.Captured[row.Path] = true
		read.Found[row.Path] = foundObject()
	}
	return storage.InventoryUse{
		StorageID:   record.bucket,
		InventoryID: id,
		Handle:      storage.InventoryHandleRecord{Location: storage.InventoryFolder(filepath.Dir(record.path), record.bucket, id), PublishedAt: ended, ManifestSHA256: strings.Repeat("a", 64)},
		Read:        read,
	}
}

func foundObject() storage.ObservationRecord {
	size := int64(1)
	return storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}}
}

// commit runs UseInventory in a transaction of its own.
func (record useRecord) commit(t *testing.T, use storage.InventoryUse) (storage.InventoryUseResult, error) {
	t.Helper()
	tx, err := record.store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := UseInventory(t.Context(), sqlcgen.New(tx), use, inventoryTestTime)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// observedAt is when each registered path's observation ended, zero for
// none.
func (record useRecord) observedAt(t *testing.T) map[string]time.Time {
	t.Helper()
	rows, err := record.store.RegisteredPathsUnder(t.Context(), record.bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	observed := map[string]time.Time{}
	for _, row := range rows {
		observed[row.Path] = time.Time{}
		if row.ObservedAt != nil {
			observed[row.Path] = *row.ObservedAt
		}
	}
	return observed
}

func (record useRecord) inUse(t *testing.T) *extid.Payload {
	t.Helper()
	storagePK, err := getStoragePK(t.Context(), sqlcgen.New(record.store.db), record.bucket)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := storageSelection(t.Context(), sqlcgen.New(record.store.db), storagePK)
	if err != nil {
		t.Fatal(err)
	}
	return selected
}

func (record useRecord) folderInUse(t *testing.T, id extid.Payload) string {
	t.Helper()
	var value string
	err := record.store.db.QueryRowContext(t.Context(), `SELECT value FROM path_tags WHERE path = ? AND key = 'varve.in_use'`, record.folder(id)).Scan(&value)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// A path registered while the listing's figures were being read, after
// the read captured its paths, is not read inside the write transaction:
// UseInventory refuses naming it, and PutInventoryInUse reads it from the
// listing with the record's writer free, then settles it with the others.
func TestUseInventoryReadsAPathRegisteredAfterItsReadWasPrepared(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	use := record.use(t, first, ended)

	if _, err := record.store.RegisterPath(t.Context(), record.bucket, "late", nil, ended.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var asked []string
	use.ReadMore = func(_ context.Context, paths []string) (map[string]storage.ObservationRecord, error) {
		asked = append(asked, paths...)
		if writerHeld(t, record.path) {
			t.Error("the listing was read with the record's writer held")
		}
		return map[string]storage.ObservationRecord{"late": foundObject()}, nil
	}
	var since *registeredSinceRead
	if _, err := record.commit(t, use); !errors.As(err, &since) || !slices.Equal(since.paths, []string{"late"}) || asked != nil {
		t.Fatalf("use in one transaction = %v, read %v, want late named and nothing read", err, asked)
	}

	result, err := record.store.PutInventoryInUse(t.Context(), use, inventoryTestTime)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(asked, []string{"late"}) {
		t.Fatalf("read again = %v, want [late]", asked)
	}
	if result.Refresh.UpdatedCount != 3 || !result.Changed || result.Previous != nil {
		t.Fatalf("result = %+v", result)
	}
	for path, at := range record.observedAt(t) {
		if !at.Equal(ended) {
			t.Errorf("%q observed at %v, want %v", path, at, ended)
		}
	}
}

// Without a way to read the listing again, a path registered since the
// read was prepared is left as it is, for its own first read; the other
// paths are written all the same.
func TestUseInventoryLeavesAPathItCannotReadForItsFirstRead(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	use := record.use(t, first, ended)
	if _, err := record.store.RegisterPath(t.Context(), record.bucket, "late", nil, ended.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	result, err := record.commit(t, use)
	if err != nil {
		t.Fatal(err)
	}
	observed := record.observedAt(t)
	if !observed["late"].IsZero() || !observed["a"].Equal(ended) || result.Refresh.UnchangedCount != 1 {
		t.Fatalf("observed = %v, result = %+v", observed, result)
	}
}

// A path whose live observation ended after the listing keeps it.
func TestUseInventoryKeepsANewerObservation(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	use := record.use(t, first, ended)

	later := ended.Add(3 * time.Hour)
	live := storage.PathRead{StorageID: record.bucket, Path: "a", Source: storage.ObservationSourceLive, BeganAt: later, EndedAt: later, Captured: map[string]bool{"a": true}, Found: map[string]storage.ObservationRecord{"a": foundObject()}}
	if _, err := record.store.PublishPathRefresh(t.Context(), record.bucket, live); err != nil {
		t.Fatal(err)
	}

	result, err := record.commit(t, use)
	if err != nil {
		t.Fatal(err)
	}
	observed := record.observedAt(t)
	if !observed["a"].Equal(later) || !observed[""].Equal(ended) {
		t.Fatalf("observed = %v", observed)
	}
	if !slices.Contains(result.Refresh.Unchanged, storage.UnchangedPath{Path: "a", Reason: storage.UnchangedSuperseded}) {
		t.Fatalf("unchanged = %+v", result.Refresh.Unchanged)
	}
}

// Another inventory put in use between this use's preparation and its
// transaction is the one this transaction takes out of use: the later
// transaction wins the selection whole, and each path keeps the newer of
// the two observations.
func TestUseInventoryChecksTheSelectionAgainInsideItsTransaction(t *testing.T) {
	record := newUseRecord(t)
	firstEnded := useBegan.Add(time.Hour)
	secondEnded := useBegan.Add(2 * time.Hour)
	first := record.completed(t, 1, firstEnded)
	second := record.completed(t, 2, secondEnded)
	prepared := record.use(t, first, firstEnded)

	if _, err := record.commit(t, record.use(t, second, secondEnded)); err != nil {
		t.Fatal(err)
	}
	if record.folderInUse(t, second) != "true" || record.folderInUse(t, first) != "false" {
		t.Fatal("the second use did not move varve.in_use")
	}

	result, err := record.commit(t, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if result.Previous == nil || *result.Previous != second {
		t.Fatalf("taken out of use = %v, want the second", result.Previous)
	}
	if selected := record.inUse(t); selected == nil || *selected != first {
		t.Fatalf("in use = %v, want the first", selected)
	}
	if record.folderInUse(t, first) != "true" || record.folderInUse(t, second) != "false" {
		t.Fatal("varve.in_use does not follow the later transaction")
	}
	handle, attached, err := record.store.GetInventoryHandle(t.Context(), record.bucket)
	if err != nil || !attached || handle.InventoryID == nil || *handle.InventoryID != first || handle.Location != prepared.Handle.Location {
		t.Fatalf("handle = (%+v, %t, %v)", handle, attached, err)
	}
	for path, at := range record.observedAt(t) {
		if !at.Equal(secondEnded) {
			t.Errorf("%q observed at %v, want the newer %v", path, at, secondEnded)
		}
	}

	// The one in use already passes and writes nothing.
	again, err := record.commit(t, record.use(t, first, firstEnded))
	if err != nil || again.Changed {
		t.Fatalf("again = (%+v, %v)", again, err)
	}
}

// A use refused writes nothing, and an automatic one records why on the
// inventory, here a listing that cannot be read again for a path
// registered since the read, read outside the transaction and refused in
// the next, though the path was unregistered meanwhile: the storage keeps
// the inventory it had, and the result carries the refusal so that
// retention is skipped.
func TestAutomaticUseRefusedKeepsTheSelectionAndRecordsWhy(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	second := record.completed(t, 2, ended.Add(time.Hour))
	if _, err := record.commit(t, record.use(t, first, ended)); err != nil {
		t.Fatal(err)
	}
	before := record.observedAt(t)

	use := record.use(t, second, ended.Add(time.Hour))
	if _, err := record.store.RegisterPath(t.Context(), record.bucket, "late", nil, ended); err != nil {
		t.Fatal(err)
	}
	use.ReadMore = func(ctx context.Context, _ []string) (map[string]storage.ObservationRecord, error) {
		named := storage.NamedStorage{ID: record.bucket, Slug: "bucket-b"}
		if _, err := record.store.UnregisterPath(ctx, named, "late", false, func(storage.MetadataState) error { return nil }); err != nil {
			t.Error(err)
		}
		return nil, storage.InventoryNotUsable(record.bucket, second, storage.UseRefusedUnreadable, nil)
	}

	result, err := record.store.PutInventoryInUse(t.Context(), use, inventoryTestTime)
	if err != nil {
		t.Fatal(err)
	}

	if result.Refusal == nil || result.Changed || result.Refusal.Details["reason"] != storage.UseRefusedUnreadable {
		t.Fatalf("result = %+v", result)
	}
	if selected := record.inUse(t); selected == nil || *selected != first {
		t.Fatalf("in use = %v, want the first still", selected)
	}
	after := record.observedAt(t)
	delete(after, "late")
	if !mapsEqualTimes(before, after) {
		t.Fatalf("observations changed: %v, then %v", before, after)
	}
	refused, err := record.store.GetInventoryRecord(t.Context(), second)
	if err != nil || refused.UseError == nil || refused.UseError.Code != "INVENTORY_NOT_USABLE" || refused.UseError.Details["reason"] != "unreadable" {
		t.Fatalf("refused = (%+v, %v)", refused, err)
	}

	// Put in use later after all, it has no use_error any more.
	if _, err := record.commit(t, record.use(t, second, ended.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if used, err := record.store.GetInventoryRecord(t.Context(), second); err != nil || used.UseError != nil || !used.InUse {
		t.Fatalf("used = (%+v, %v)", used, err)
	}
}

// An inventory deleted between preparation and the transaction is
// refused, and nothing is written.
func TestUseInventoryOfAnInventoryGoneWritesNothing(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	use := record.use(t, extid.Payload{0xa0, 7}, ended)

	if _, err := record.commit(t, use); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("use = %v", err)
	}
	if observed := record.observedAt(t); !observed["a"].IsZero() || record.inUse(t) != nil {
		t.Fatalf("observed = %v", observed)
	}
}

// Taking the inventory out of use keeps every observation.
func TestClearInventoryKeepsTheObservations(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	if _, err := record.commit(t, record.use(t, first, ended)); err != nil {
		t.Fatal(err)
	}

	tx, err := record.store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := ClearInventory(t.Context(), sqlcgen.New(tx), record.bucket)
	if err != nil || previous == nil || *previous != first {
		t.Fatalf("clear = (%v, %v)", previous, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if record.inUse(t) != nil || record.folderInUse(t, first) != "false" {
		t.Fatal("the inventory is still in use")
	}
	if _, attached, err := record.store.GetInventoryHandle(t.Context(), record.bucket); err != nil || attached {
		t.Fatalf("handle = (%t, %v)", attached, err)
	}
	for path, at := range record.observedAt(t) {
		if !at.Equal(ended) {
			t.Errorf("%q observed at %v after clearing, want %v", path, at, ended)
		}
	}
}

func mapsEqualTimes(left, right map[string]time.Time) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if !right[key].Equal(value) {
			return false
		}
	}
	return true
}

// A refusal recorded after another transaction put the inventory in use,
// as an import's that found its listing unreadable before a patch selected
// it, writes nothing on that inventory.
func TestUseRefusalSkipsTheInventoryInUse(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	id := record.completed(t, 1, ended)
	if _, err := record.commit(t, record.use(t, id, ended)); err != nil {
		t.Fatal(err)
	}

	refusal := storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
	if err := record.store.RecordInventoryUseRefusal(t.Context(), id, refusal); err != nil {
		t.Fatal(err)
	}
	var useError sql.NullString
	if err := record.store.db.QueryRowContext(t.Context(), `SELECT use_error FROM inventories WHERE id = ?`, id[:]).Scan(&useError); err != nil {
		t.Fatal(err)
	}
	if useError.Valid {
		t.Fatalf("use_error = %q, want none", useError.String)
	}
}

// A patch that found its inventory in use checks it again in its
// transaction: one another request took out of use is ErrSelectionChanged,
// one deleted since is not found, and neither writes the patch.
func TestKeptInventoryIsCheckedInsideTheTransaction(t *testing.T) {
	record := newUseRecord(t)
	firstEnded := useBegan.Add(time.Hour)
	secondEnded := useBegan.Add(2 * time.Hour)
	first := record.completed(t, 1, firstEnded)
	second := record.completed(t, 2, secondEnded)
	if _, err := record.commit(t, record.use(t, first, firstEnded)); err != nil {
		t.Fatal(err)
	}
	if _, err := record.commit(t, record.use(t, second, secondEnded)); err != nil {
		t.Fatal(err)
	}

	update := func() error {
		describe := func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			description := "not written"
			current.Description = &description
			return current, nil
		}
		_, err := record.store.UpdateStorageSelecting(t.Context(), storage.ParseStorageRef(record.bucket.String()), inventoryTestTime, describe, &storage.InventorySelection{Kept: &first})
		return err
	}
	if err := update(); !errors.Is(err, storage.ErrSelectionChanged) {
		t.Fatalf("kept out of use = %v", err)
	}
	if _, err := record.store.db.ExecContext(t.Context(), `DELETE FROM inventories WHERE id = ?`, first[:]); err != nil {
		t.Fatal(err)
	}
	if err := update(); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("kept deleted = %v", err)
	}

	resource, err := record.store.GetResource(t.Context(), record.bucket)
	if err != nil || resource.Description != nil {
		t.Fatalf("description = (%v, %v), want none", resource.Description, err)
	}
	if selected := record.inUse(t); selected == nil || *selected != second {
		t.Fatalf("in use = %v, want the second", selected)
	}
}
