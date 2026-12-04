// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// RequestListingCancel makes a pending or running managed inventory
// cancelling, asked to stop at at, with its registered folder's
// varve.inventory_status, and returns it as that transaction left it, with
// true. Any other inventory is left as it is, and false.
func (store *Store) RequestListingCancel(ctx context.Context, id extid.Payload, at time.Time) (storage.InventoryRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	changed, err := queries.RequestListingCancel(ctx, sqlcgen.RequestListingCancelParams{
		CancelRequestedAt: sql.NullString{String: formatTime(at), Valid: true},
		ID:                id[:],
	})
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	if changed != 1 {
		return storage.InventoryRecord{}, false, nil
	}

	record, err := inventoryInTx(ctx, queries, id)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := setInventoryFolderStatus(ctx, queries, id, record.Status); err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	return record, true, nil
}

// ListingAttemptState reads what the process carrying attempt of the
// inventory id reads of it while it runs. An inventory no longer at that
// attempt is storage.ErrInventoryNotFound.
func (store *Store) ListingAttemptState(ctx context.Context, id extid.Payload, attempt int64) (storage.ListingAttemptState, error) {
	row, err := sqlcgen.New(store.db).GetListingAttemptState(ctx, sqlcgen.GetListingAttemptStateParams{ID: id[:], Attempt: attempt})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ListingAttemptState{}, storage.ErrInventoryNotFound
	}
	if err != nil {
		return storage.ListingAttemptState{}, classify(err)
	}

	retained, err := parseNullTime(row.ObservedFrom)
	if err != nil {
		return storage.ListingAttemptState{}, fmt.Errorf("parse inventory listing start: %w", err)
	}
	return storage.ListingAttemptState{
		Status:          storage.InventoryStatus(row.Status),
		CancelRequested: row.CancelRequestedAt.Valid,
		RetainedStart:   retained,
	}, nil
}

// ResumeListing makes an interrupted managed inventory pending at its next
// attempt, with its registered folder's varve.inventory_status, and
// returns it with true. When its storage has another active
// inventory, which the update finds by the unique index on active rows,
// it changes nothing and returns that one with false; when the inventory
// is no longer interrupted at that attempt, it changes nothing and
// returns false alone.
func (store *Store) ResumeListing(ctx context.Context, resume storage.ListingResume) (storage.InventoryRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	carriesOn := int64(0)
	if resume.CarriesOn {
		carriesOn = 1
	}
	changed, err := queries.ResumeListing(ctx, sqlcgen.ResumeListingParams{CarriesOn: carriesOn, ID: resume.ID[:], Attempt: resume.Attempt})
	if isUniqueViolation(err) {
		return activeOfStorage(ctx, queries, resume.StorageID, err)
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	if changed != 1 {
		return storage.InventoryRecord{}, false, nil
	}

	record, err := inventoryInTx(ctx, queries, resume.ID)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := setInventoryFolderStatus(ctx, queries, resume.ID, record.Status); err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	return record, true, nil
}

// inventoryInTx reads the inventory id in the transaction of queries.
func inventoryInTx(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storage.InventoryRecord, error) {
	row, err := queries.GetInventoryByID(ctx, id[:])
	if err != nil {
		return storage.InventoryRecord{}, classify(err)
	}
	return inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID)
}

// setInventoryFolderStatus writes status, the inventory's in this
// transaction, as varve.inventory_status on its registered folder, which
// its direct varve.inventory_id names, as the transaction that changes
// the status must (updateStorage, Varve's folders for inventories). An
// inventory whose folder is not registered has nothing written.
func setInventoryFolderStatus(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload, status storage.InventoryStatus) error {
	return classify(queries.SetInventoryFolderStatus(ctx, sqlcgen.SetInventoryFolderStatusParams{
		Status:      string(status),
		InventoryID: extid.NewInventoryID(id).String(),
	}))
}

// activeOfStorage is the storage's active inventory, which made a write
// fail with the unique violation cause, and false.
func activeOfStorage(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, cause error) (storage.InventoryRecord, bool, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	active, found, err := activeInventory(ctx, queries, storagePK)
	if err != nil || !found {
		return storage.InventoryRecord{}, false, errors.Join(classify(cause), err)
	}
	return active, false, nil
}

// authMode is the auth_mode column of a listing made without credentials
// when anonymous, and with them otherwise.
func authMode(anonymous bool) string {
	if anonymous {
		return "anonymous"
	}
	return "signed"
}
