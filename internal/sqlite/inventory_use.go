// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// UsableInventory reads one inventory as putting it in use reads it: its
// record, with whether its storage has it in use, and its listing's pins.
// An ID that names none is storage.ErrInventoryNotFound.
func (store *Store) UsableInventory(ctx context.Context, id extid.Payload) (storage.UsableInventory, error) {
	return usableInventory(ctx, sqlcgen.New(store.db), id)
}

func usableInventory(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storage.UsableInventory, error) {
	row, err := queries.GetInventoryByID(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return storage.UsableInventory{}, storage.ErrInventoryNotFound
	}
	if err != nil {
		return storage.UsableInventory{}, classify(err)
	}

	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0)
	if err != nil {
		return storage.UsableInventory{}, err
	}
	return storage.UsableInventory{Record: record, Snapshot: append([]byte(nil), row.Inventory.Snapshot...)}, nil
}

// PutInventoryInUse puts use's inventory in use automatically, in one
// transaction (UseInventoryAutomatically), tried again as storage.RetryUse says:
// an import with use does.
func (store *Store) PutInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error) {
	var result storage.InventoryUseResult
	err := storage.RetryUse(ctx, &use, func(use *storage.InventoryUse) error {
		var err error
		result, err = store.putInventoryInUse(ctx, *use, now)
		return err
	})
	return result, err
}

func (store *Store) putInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryUseResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := UseInventoryAutomatically(ctx, sqlcgen.New(newPreparedTx(tx)), use, now)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.InventoryUseResult{}, classify(err)
	}
	return result, nil
}

// RecordInventoryUseRefusal records why an automatic use of a completed
// inventory was refused before its transaction began: its listing could
// not be read. Nothing else changes. A listing that leaves the inventory in use
// as it is keeps the use error it had, unless it is refused as incomplete.
func (store *Store) RecordInventoryUseRefusal(ctx context.Context, inventory extid.Payload, refusal storage.InventoryError) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(newPreparedTx(tx))
	item, err := usableInventory(ctx, queries, inventory)
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.Record.InUse || item.Record.Status != storage.InventoryCompleted {
		return nil
	}
	storagePK, err := getStoragePK(ctx, queries, item.Record.StorageID)
	if err != nil {
		return err
	}
	previous, err := storageSelection(ctx, queries, storagePK)
	if err != nil {
		return err
	}
	kept, err := importKeepsInUse(ctx, queries, item.Record, previous)
	if err != nil {
		return err
	}
	if kept && !refusal.Incomplete() {
		if err := clearUseNotFinished(ctx, queries, item.Record); err != nil {
			return err
		}
		return classify(tx.Commit())
	}
	if err := recordUseRefusal(ctx, queries, inventory, refusal); err != nil {
		return err
	}
	return classify(tx.Commit())
}

// UseInventoryAutomatically is UseInventory for a use nobody asked for by
// name: a listing of the whole storage that completes, or an import with
// use. It runs inside the caller's transaction, through queries. A refusal
// writes nothing but itself: the inventory's use_error, when the
// inventory is still there; the storage keeps the inventory it had, and
// the result carries the refusal, so the caller skips retention.
func UseInventoryAutomatically(ctx context.Context, queries *sqlcgen.Queries, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error) {
	result, err := useInventory(ctx, queries, use, now, true)
	refusal, refused := storage.UseRefusal(err)
	if !refused {
		return result, err
	}

	if err := recordUseRefusal(ctx, queries, use.InventoryID, refusal); err != nil {
		return storage.InventoryUseResult{}, err
	}
	return storage.InventoryUseResult{Refusal: &refusal}, nil
}

// UseInventory puts use's inventory in use inside the caller's
// transaction, through queries, as
// api/v1/spec/api/schemas/StoragePatch.md#inventory_id says. It checks again, on the record as the transaction sees it, that the
// storage and the inventory are there and that the inventory can be put
// in use; one already in use changes nothing, and a read prepared at a
// manifest the inventory no longer has is storage.ErrSelectionChanged, for
// the caller to prepare again. Otherwise it settles use's
// read against the root and every path registered now; a path registered
// since the read was prepared is refused with
// storage.RegisteredSinceReadError, for the caller to read outside the
// transaction (storage.RetryUse), unless
// use.ReadMoreInTransaction has it read from the listing here. It writes
// every observation the settlement gives; makes the inventory the
// storage's, with its handle; and moves varve.in_use to its folder. Every
// refusal comes before the first write, so a caller that rolls back on an
// error leaves the record as it was.
func UseInventory(ctx context.Context, queries *sqlcgen.Queries, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error) {
	return useInventory(ctx, queries, use, now, false)
}

func useInventory(ctx context.Context, queries *sqlcgen.Queries, use storage.InventoryUse, now time.Time, automatic bool) (storage.InventoryUseResult, error) {
	storagePK, err := getStoragePK(ctx, queries, use.StorageID)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}
	inventory, err := usableInventory(ctx, queries, use.InventoryID)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}
	if err := storage.CheckUsable(use.StorageID, inventory.Record); err != nil {
		return storage.InventoryUseResult{}, err
	}
	if inventory.Record.InUse {
		return storage.InventoryUseResult{}, nil
	}
	// A version published while the inventory was in use, after the read
	// was prepared, makes the read one of an older version.
	if err := use.CheckPreparedManifest(inventory.Record); err != nil {
		return storage.InventoryUseResult{}, err
	}
	previous, err := storageSelection(ctx, queries, storagePK)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}

	// The selection is read here again: one made after the read was prepared
	// counts too.
	if automatic {
		kept, err := importKeepsInUse(ctx, queries, inventory.Record, previous)
		if err != nil {
			return storage.InventoryUseResult{}, err
		}
		if kept {
			return storage.InventoryUseResult{}, clearUseNotFinished(ctx, queries, inventory.Record)
		}
	}

	read, err := readRegisteredSince(ctx, queries, use)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}
	refresh, err := writePathRead(ctx, queries, use.StorageID, read, inventory.Record.ScopePrefix == nil)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}

	handle := use.Handle
	handle.InventoryID = &use.InventoryID
	handle.AttachedAt = now
	if err := writeInventoryHandle(ctx, queries, storagePK, handle); err != nil {
		return storage.InventoryUseResult{}, err
	}
	if err := queries.ClearInventoryUseRefusal(ctx, use.InventoryID[:]); err != nil {
		return storage.InventoryUseResult{}, classify(err)
	}
	if err := markInventoryFolders(ctx, queries, storagePK, &use.InventoryID); err != nil {
		return storage.InventoryUseResult{}, err
	}

	refresh.Source = storage.EntrySourceInventory
	return storage.InventoryUseResult{Changed: true, Previous: previous, Refresh: refresh}, nil
}

// clearUseNotFinished clears a use_error of storage.UseRefusedNotFinished, for
// a use that was not tried. Any other refusal stays.
func clearUseNotFinished(ctx context.Context, queries *sqlcgen.Queries, inventory storage.InventoryRecord) error {
	if !inventory.UseError.UseNotFinished() {
		return nil
	}
	return classify(queries.ClearInventoryUseRefusal(ctx, inventory.ID[:]))
}

// importKeepsInUse reports whether the automatic use of candidate leaves the
// selected inventory, nil for none, as it is (storage.ImportKeepsInUse).
// Both imported inventories and managed report conversions respect freshness
// so a lagged provider report never displaces a fresher live inventory.
func importKeepsInUse(ctx context.Context, queries *sqlcgen.Queries, candidate storage.InventoryRecord, selected *extid.Payload) (bool, error) {
	if (candidate.Origin != storage.OriginImported && !candidate.IsReport()) || selected == nil {
		return false, nil
	}
	inUse, err := usableInventory(ctx, queries, *selected)
	if err != nil {
		return false, err
	}
	return storage.ImportKeepsInUse(candidate.Extent(), inUse.Record.Extent()), nil
}

// ClearInventory takes the storage's inventory in use out of use inside
// the caller's transaction: no inventory in use, no handle, and
// varve.in_use false on that inventory's folder, and none of the stored
// totals counted from it. Every observation stays as it is. A storage
// with none in use changes nothing. It returns the inventory taken out of
// use, nil for none.
func ClearInventory(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (*extid.Payload, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	previous, err := storageSelection(ctx, queries, storagePK)
	if err != nil || previous == nil {
		return nil, err
	}

	if err := materializeObservationLineage(ctx, queries, storagePK); err != nil {
		return nil, err
	}
	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return nil, err
	}
	if err := queries.DeleteInventorySelection(ctx, storagePK); err != nil {
		return nil, classify(err)
	}
	if err := markInventoryFolders(ctx, queries, storagePK, nil); err != nil {
		return nil, err
	}
	return previous, nil
}

// readRegisteredSince is use's read with every path registered since it
// captured its paths settled as storage.InventoryUse.ReadRegistered says, or
// the failure of an earlier try's read of them.
func readRegisteredSince(ctx context.Context, queries *sqlcgen.Queries, use storage.InventoryUse) (storage.PathRead, error) {
	if use.ReadMoreErr != nil {
		return storage.PathRead{}, use.ReadMoreErr
	}

	rows, err := registeredPathsUnder(ctx, queries, use.StorageID, use.Read.Path)
	if err != nil {
		return storage.PathRead{}, err
	}
	return use.ReadRegistered(ctx, rows)
}

// storageSelection is the inventory the storage has in use, nil for none.
func storageSelection(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (*extid.Payload, error) {
	selected, err := queries.GetStorageSelection(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storage.ErrStorageNotFound
	}
	if err != nil {
		return nil, classify(err)
	}
	return optionalInventoryID(selected)
}

// markInventoryFolders writes varve.in_use on every registered folder of
// the storage's managed inventories: true on inUse's, false on every
// other's.
func markInventoryFolders(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, inUse *extid.Payload) error {
	ids, err := queries.ListManagedInventoryIDs(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	managed := make(map[string]bool, len(ids))
	for _, id := range ids {
		if len(id) != len(extid.Payload{}) {
			return errors.New("database contains an invalid inventory ID")
		}
		managed[extid.NewInventoryID(extid.Payload(id)).String()] = true
	}
	var named string
	if inUse != nil {
		named = extid.NewInventoryID(*inUse).String()
	}

	folders, err := queries.ListInventoryFolders(ctx)
	if err != nil {
		return classify(err)
	}
	for _, folder := range folders {
		id := folder.Value
		if !managed[id] {
			continue
		}
		value := "false"
		if id == named {
			value = "true"
		}
		if err := queries.SetInventoryFolderInUse(ctx, sqlcgen.SetInventoryFolderInUseParams{PathPk: folder.PathPk, Value: value}); err != nil {
			return classify(err)
		}
	}
	return nil
}

// recordUseRefusal writes refusal as the use_error of a completed
// inventory.
func recordUseRefusal(ctx context.Context, queries *sqlcgen.Queries, inventory extid.Payload, refusal storage.InventoryError) error {
	code, details, err := useErrorColumns(refusal)
	if err != nil {
		return err
	}
	return classify(queries.SetInventoryUseRefusal(ctx, sqlcgen.SetInventoryUseRefusalParams{
		UseError:        code,
		UseErrorDetails: details,
		InventoryID:     inventory[:],
	}))
}

// useErrorColumns are the use_error and use_error_details that store
// refusal, as useErrorOf reads them.
func useErrorColumns(refusal storage.InventoryError) (code, details sql.NullString, err error) {
	encoded, err := json.Marshal(refusal.Details)
	if err != nil {
		return code, details, err
	}
	return sql.NullString{String: refusal.Code, Valid: true}, sql.NullString{String: string(encoded), Valid: true}, nil
}
