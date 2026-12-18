// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// DeleteInventory deletes one inventory in one write transaction, as
// deleteInventoryRows does.
func (store *Store) DeleteInventory(ctx context.Context, id extid.Payload, home string) (storage.InventoryRecord, []storage.ListingFiles, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryRecord{}, nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	record, listings, err := deleteInventoryRows(ctx, sqlcgen.New(tx), id, home)
	if err != nil {
		return storage.InventoryRecord{}, nil, err
	}

	if err := tx.Commit(); err != nil {
		return storage.InventoryRecord{}, nil, classify(err)
	}
	return record, listings, nil
}

// deleteInventoryRows deletes, in the caller's write transaction, the
// inventory id names: its row and, for a managed one, the registration of
// its folder in the Filesystem that holds home, with what is written on
// it; registered paths below that folder stay. It reads the inventory in
// the same transaction and refuses it by storage.InventoryDeletionRefusal
// first, so a selection committed before it is a refusal and one after it
// finds no inventory to select. It returns the inventory as it was just
// before, and what its lister wrote, for the caller to remove after the
// commit. An ID that names none is storage.ErrInventoryNotFound.
func deleteInventoryRows(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload, home string) (storage.InventoryRecord, []storage.ListingFiles, error) {
	row, err := queries.GetInventoryByID(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryRecord{}, nil, storage.ErrInventoryNotFound
	}
	if err != nil {
		return storage.InventoryRecord{}, nil, classify(err)
	}
	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID)
	if err != nil {
		return storage.InventoryRecord{}, nil, err
	}
	if err := storage.InventoryDeletionRefusal(record); err != nil {
		return storage.InventoryRecord{}, nil, err
	}

	if err := queries.DeleteInventoryRow(ctx, id[:]); err != nil {
		return storage.InventoryRecord{}, nil, classify(err)
	}

	listing, managed := storage.ListingFilesOf(record)
	if !managed {
		return record, nil, nil
	}
	if err := unregisterInventoryFolder(ctx, queries, record, home); err != nil {
		return storage.InventoryRecord{}, nil, err
	}
	return record, []storage.ListingFiles{listing}, nil
}

// unregisterInventoryFolder deletes the registration of record's folder in
// the Filesystem that holds home, when one does and the folder is
// registered as Varve's (deleteInventoryFolder).
func unregisterInventoryFolder(ctx context.Context, queries *sqlcgen.Queries, record storage.InventoryRecord, home string) error {
	place, found, err := ownFolderPlace(ctx, queries, home)
	if err != nil || !found {
		return err
	}
	holderPK, err := getStoragePK(ctx, queries, place.Filesystem)
	if err != nil {
		return err
	}
	return deleteInventoryFolder(ctx, queries, holderPK, storage.InventoryFolderPath(place, record.StorageID, record.ID), record.ID)
}

// deleteInventoryFolder deletes the holder's row at folder, with its tags
// and attributes, only when it is Varve's row for the inventory id: its
// direct varve.inventory_id names id, as settlement requires before it
// rewrites a registered folder (storage.OwnFolderRow.Admits). A row a
// person registered there without that attribute stays as written.
func deleteInventoryFolder(ctx context.Context, queries *sqlcgen.Queries, holderPK int64, folder string, id extid.Payload) error {
	attributes, err := listAttributes(ctx, queries, holderPK, folder)
	if err != nil {
		return err
	}
	own := storage.OwnFolderRow{OnlyIfInventory: []string{extid.NewInventoryID(id).String()}}
	if !own.Admits(attributes) {
		return nil
	}

	if _, err := queries.DeleteRegisteredPath(ctx, sqlcgen.DeleteRegisteredPathParams{StoragePk: holderPK, Path: folder}); err != nil {
		return classify(err)
	}
	return clearNearestOwnFigures(ctx, queries, holderPK, folder)
}
