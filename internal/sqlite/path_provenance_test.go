// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// TestImportedInventoryIsUsedOnlyByItsBucket puts an imported inventory in
// use for its own Bucket, then for another, which is refused as
// other_storage and keeps no inventory in use. Below that check, the
// record itself refuses a handle that names another storage's inventory.
func TestImportedInventoryIsUsedOnlyByItsBucket(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	handle := testImportHandle("gs://archive/run")
	id := insertTestImport(t, store, bucket, 1, handle.Location)
	useTestInventory(t, store, bucket, id, handle)

	resource, err := store.GetBucketByID(ctx, bucket.Payload)
	if err != nil || resource.InventoryID == nil || *resource.InventoryID != id {
		t.Fatalf("bucket inventory ID = %v, %v, want %v", resource.InventoryID, err, id)
	}

	other := testInventoryBucket(t, store, 2)
	result, err := store.PutInventoryInUse(ctx, testInventoryUse(other, id, handle), inventoryTestTime)
	if err != nil || result.Refusal == nil || result.Refusal.Details["reason"] != storage.UseRefusedOtherStorage {
		t.Fatalf("using another bucket's inventory = (%+v, %v), want refused as %s", result, err, storage.UseRefusedOtherStorage)
	}
	if resource, err := store.GetBucketByID(ctx, other.Payload); err != nil || resource.InventoryID != nil {
		t.Fatalf("other bucket inventory ID = %v, %v, want none", resource.InventoryID, err)
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)
	pk, err := getStoragePK(ctx, queries, other)
	if err != nil {
		t.Fatal(err)
	}
	handle.InventoryID = &id
	if _, err := writeInventoryHandle(ctx, queries, other, pk, handle, nil); !isConstraint(err) {
		t.Fatalf("a handle naming another bucket's inventory returned %v, want foreign key failure", err)
	}
}

func TestObservationPublicationsRequireSource(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testInventoryBucket(t, store, 1)
	queries := sqlcgen.New(store.db)
	pk, err := getStoragePK(ctx, queries, id)
	if err != nil {
		t.Fatal(err)
	}
	requireCheck := func(err error) {
		t.Helper()
		var failure *sqliteDriver.Error
		if !errors.As(err, &failure) || failure.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
			t.Fatalf("source-less publication returned %v, want CHECK failure", err)
		}
	}

	first := sqlcgen.PublishFirstObservationParams{
		StoragePk: pk, Kind: "absent", Coverage: "full", ObservedAt: formatTime(inventoryTestTime),
		PermissionDeniedCount: 0, NestedMountCount: 0, SymlinkCount: 0, OverBudgetCount: 0, IoErrorCount: 0,
	}
	_, err = queries.PublishFirstObservation(ctx, first)
	requireCheck(err)
	first.ObservationSource = "live"
	if _, err := queries.PublishFirstObservation(ctx, first); err != nil {
		t.Fatalf("valid first observation: %v", err)
	}

	refresh := sqlcgen.PublishPathObservationParams{
		StoragePk: pk, Kind: "absent", Coverage: "full", ObservedAt: formatTime(inventoryTestTime),
		PermissionDeniedCount: 0, NestedMountCount: 0, SymlinkCount: 0, OverBudgetCount: 0, IoErrorCount: 0,
	}
	requireCheck(queries.PublishPathObservation(ctx, refresh))
	refresh.ObservationSource = "live"
	if err := queries.PublishPathObservation(ctx, refresh); err != nil {
		t.Fatalf("valid refresh observation: %v", err)
	}
}
