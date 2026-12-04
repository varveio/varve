// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestDeleteInventoryRemovesRowAndFolderRegistrationOnly(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	holder := testFilesystemAt(t, store, disk)
	home := disk.Address.Path + "/home"
	place := storage.OwnFolderPlace{Filesystem: holder, Home: "home"}
	deleted := settleTestInventory(t, store, holder, insertTestInventory(t, store, holder, 1), storage.InventoryCancelled)
	kept := insertTestInventory(t, store, holder, 2)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:           kept,
		StorageID:    holder,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   inventoryTestTime,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}},
	})

	folder := storage.InventoryFolderPath(place, holder, deleted)
	keptFolder := storage.InventoryFolderPath(place, holder, kept)
	ownFolder := "home/inventories/" + holder.String()
	tags := map[string]string{"varve.inventory_status": "cancelled", "keep": "yes"}
	registerTestInventoryFolder(t, store, holder, folder, deleted, tags)
	for _, path := range []string{ownFolder, folder + "/mine", keptFolder} {
		if _, err := store.RegisterPath(ctx, holder, path, tags, inventoryTestTime); err != nil {
			t.Fatal(err)
		}
	}

	record, listings, err := store.DeleteInventory(ctx, deleted, home)
	if err != nil {
		t.Fatal(err)
	}
	if record.ID != deleted || record.Status != storage.InventoryCancelled || record.Ownership != storage.InventoryManaged {
		t.Fatalf("deleted record = %+v", record)
	}
	want := storage.ListingFiles{StorageID: holder, InventoryID: deleted, Attempts: 1}
	if len(listings) != 1 || listings[0] != want {
		t.Fatalf("listings = %+v, want [%+v]", listings, want)
	}

	if _, err := store.GetInventoryRecord(ctx, deleted); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("deleted inventory read = %v, want not found", err)
	}
	if _, err := store.GetInventoryRecord(ctx, kept); err != nil {
		t.Fatalf("other inventory read = %v", err)
	}
	if _, err := store.GetRegisteredPath(ctx, holder.Owner(), folder); !errors.Is(err, storage.ErrPathRecordNotFound) {
		t.Fatalf("deleted inventory's folder read = %v, want not registered", err)
	}
	for path, want := range map[string]int{folder: 0, ownFolder: 2, folder + "/mine": 2, keptFolder: 2} {
		if got := countTestTags(t, store, path); got != want {
			t.Fatalf("%s holds %d tags after the delete, want %d", path, got, want)
		}
	}

	if _, _, err := store.DeleteInventory(ctx, deleted, home); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("second delete = %v, want not found", err)
	}
}

// registerTestInventoryFolder registers folder in holder as Varve's row for
// the inventory id, with its varve.inventory_id, and tags.
func registerTestInventoryFolder(t *testing.T, store *Store, holder extid.StorageID, folder string, id extid.Payload, tags map[string]string) {
	t.Helper()
	ctx := t.Context()
	queries := sqlcgen.New(store.db)
	holderPK, err := getStoragePK(ctx, queries, holder)
	if err != nil {
		t.Fatal(err)
	}
	input := storage.RegisterPathInput{Tags: tags, Attributes: map[string]storage.AttributeValue{"varve.inventory_id": extid.NewInventoryID(id).String()}}
	if _, err := registerPath(ctx, queries, holderPK, storage.RegistrationWrite{Path: folder, Input: input}, inventoryTestTime); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteInventoryOfExternalListingHasNoListingFiles(t *testing.T) {
	disk := testtemp.NewDisk(t)
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := insertTestImport(t, store, bucket, 1, "/external/listing")

	record, listings, err := store.DeleteInventory(ctx, id, disk.Address.Path+"/home")
	if err != nil {
		t.Fatal(err)
	}
	if record.Ownership != storage.InventoryExternal || len(listings) != 0 {
		t.Fatalf("external delete = %+v, %+v", record, listings)
	}
}

func TestDeleteInventoryRefusesActiveThenInUse(t *testing.T) {
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	holder := testFilesystemAt(t, store, disk)
	home := disk.Address.Path + "/home"

	active := insertTestInventory(t, store, holder, 1)
	wantDeleteRefused(t, store, active, home, "INVENTORY_ACTIVE")

	settleTestInventory(t, store, holder, active, storage.InventoryCompleted)
	selectTestInventory(t, store.db, holder, active)
	wantDeleteRefused(t, store, active, home, "INVENTORY_IN_USE")
}

// TestDeleteInventoryAfterConcurrentSelectionIsRefused holds a selection
// of the inventory in a write transaction while the delete starts: the
// delete waits for the lock, reads the selection once it commits, and is
// refused with INVENTORY_IN_USE, not a foreign-key failure.
func TestDeleteInventoryAfterConcurrentSelectionIsRefused(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	holder := testFilesystemAt(t, store, disk)
	home := disk.Address.Path + "/home"
	id := settleTestInventory(t, store, holder, insertTestInventory(t, store, holder, 1), storage.InventoryCompleted)

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	pk, err := getStoragePK(ctx, sqlcgen.New(tx), holder)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlcgen.New(tx).SetStorageInventory(ctx, sqlcgen.SetStorageInventoryParams{StoragePk: pk, InventoryID: id[:]}); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, _, err := store.DeleteInventory(context.Background(), id, home)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("delete finished while the selection held the lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	wantCode(t, <-done, "INVENTORY_IN_USE")
	if _, err := store.GetInventoryRecord(ctx, id); err != nil {
		t.Fatalf("refused inventory read = %v", err)
	}
}

// countTestTags counts the direct tags of path in any storage.
func countTestTags(t *testing.T, store *Store, path string) int {
	t.Helper()
	var count int
	if err := store.db.QueryRow("SELECT count(*) FROM path_tags WHERE path = ?", path).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func selectTestInventory(t *testing.T, db sqlcgen.DBTX, id extid.StorageID, inventoryID extid.Payload) {
	t.Helper()
	ctx := context.Background()
	queries := sqlcgen.New(db)
	pk, err := getStoragePK(ctx, queries, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := queries.SetStorageInventory(ctx, sqlcgen.SetStorageInventoryParams{StoragePk: pk, InventoryID: inventoryID[:]}); err != nil {
		t.Fatal(err)
	}
}

func wantDeleteRefused(t *testing.T, store *Store, id extid.Payload, home string, code apierr.Code) {
	t.Helper()
	_, listings, err := store.DeleteInventory(context.Background(), id, home)
	wantCode(t, err, code)
	if listings != nil {
		t.Fatalf("refused delete returned listings %+v", listings)
	}
	if _, err := store.GetInventoryRecord(context.Background(), id); err != nil {
		t.Fatalf("refused inventory read = %v", err)
	}
}

func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code || portable.HTTPStatus() != 409 {
		t.Fatalf("error = %v, want %s (409)", err, code)
	}
}
