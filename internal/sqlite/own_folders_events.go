// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// WriteResourceOwnFolders writes Varve's own rows after an inventory event
// or at a server start in one write transaction, which finds where they go
// and reads what decides them, the resource's slug included, so a
// Filesystem moved, a storage renamed, an inventory put in use or a
// description set by another writer is either committed before it, and
// seen, or waits for it.
func (store *Store) WriteResourceOwnFolders(ctx context.Context, home string, resource *extid.StorageID, plan storage.OwnFolderPlan, now time.Time) (storage.OwnFolderPlace, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.OwnFolderPlace{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	place, found, err := ownFolderPlace(ctx, queries, home)
	if err != nil || !found {
		return storage.OwnFolderPlace{}, false, err
	}
	snapshot := storage.OwnFolderSnapshot{Place: place}
	if resource != nil {
		storagePK, err := getStoragePK(ctx, queries, *resource)
		if err != nil {
			return storage.OwnFolderPlace{}, false, err
		}
		if snapshot.Storage, err = ownStorage(ctx, queries, storagePK); err != nil {
			return storage.OwnFolderPlace{}, false, err
		}
		if snapshot.Inventories, err = ownInventories(ctx, queries, storagePK); err != nil {
			return storage.OwnFolderPlace{}, false, err
		}
	}

	if _, err := writeOwnFolderRows(ctx, queries, place, plan(snapshot), now); err != nil {
		return storage.OwnFolderPlace{}, false, err
	}

	if err := tx.Commit(); err != nil {
		return storage.OwnFolderPlace{}, false, classify(err)
	}
	return place, true, nil
}

// ownInventories reads the storage's completed Managed inventories, newest
// first.
func ownInventories(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) ([]storage.OwnInventory, error) {
	rows, err := queries.ListCompletedManagedInventories(ctx, storagePK)
	if err != nil {
		return nil, classify(err)
	}

	inventories := make([]storage.OwnInventory, 0, len(rows))
	for _, row := range rows {
		id, err := inventoryIDValue(row.InventoryID)
		if err != nil {
			return nil, err
		}
		inventories = append(inventories, storage.OwnInventory{ID: id, Location: row.Location.String})
	}
	return inventories, nil
}
