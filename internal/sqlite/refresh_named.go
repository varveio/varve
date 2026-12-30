// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// PublishNamedRefresh writes a refresh read from a listing named
// (refreshPath, *A listing named*) behind its fence, in one write
// transaction: the inventory is read again there and checked as before
// the read (storage.CheckNamedFence), so that nothing is written once it
// is gone, changed or no longer the listing read; then read is settled
// against the path and the registered paths under it as their rows are
// there, and every observation the settlement gives is written. An
// inventory gone is storage.ErrInventoryNotFound.
func (store *Store) PublishNamedRefresh(ctx context.Context, id extid.StorageID, fence storage.NamedListingFence, read storage.PathRead) (storage.PathRefreshResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(newPreparedTx(tx))
	inventory, err := usableInventory(ctx, queries, fence.InventoryID)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := storage.CheckNamedFence(id, read.Path, fence, inventory.Record); err != nil {
		return storage.PathRefreshResult{}, err
	}

	result, err := writePathRefresh(ctx, queries, id, read)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	return result, nil
}
