// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID)
	if err != nil {
		return storage.UsableInventory{}, err
	}
	return storage.UsableInventory{Record: record, Snapshot: append([]byte(nil), row.Inventory.Snapshot...)}, nil
}

// PutInventoryInUse puts use's inventory in use automatically, in one
// transaction (UseInventoryAutomatically), tried again as retryUse says:
// an import with use does.
func (store *Store) PutInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error) {
	var result storage.InventoryUseResult
	err := retryUse(ctx, &use, func(use *storage.InventoryUse) error {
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

	result, err := UseInventoryAutomatically(ctx, sqlcgen.New(tx), use, now)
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
// not be read. Nothing else changes.
func (store *Store) RecordInventoryUseRefusal(ctx context.Context, inventory extid.Payload, refusal storage.InventoryError) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	item, err := usableInventory(ctx, queries, inventory)
	if errors.Is(err, storage.ErrInventoryNotFound) || item.Record.InUse {
		return nil
	}
	if err != nil {
		return err
	}
	if item.Record.ScopePrefix != nil {
		storagePK, err := getStoragePK(ctx, queries, item.Record.StorageID)
		if err != nil {
			return err
		}
		previous, err := storageSelection(ctx, queries, storagePK)
		if err != nil {
			return err
		}
		kept, err := keepWholeInventory(ctx, queries, previous)
		if err != nil || kept {
			return err
		}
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
// since the read was prepared is refused with registeredSinceRead, for
// the caller to read outside the transaction (retryUse), unless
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
	if inventory.Record.Result.ManifestSHA256 != use.Handle.ManifestSHA256 {
		return storage.InventoryUseResult{}, storage.ErrSelectionChanged
	}
	previous, err := storageSelection(ctx, queries, storagePK)
	if err != nil {
		return storage.InventoryUseResult{}, err
	}

	// Automatic use of an imported prefix keeps the whole listing selected
	// at publication, including one selected after the read was prepared.
	if automatic && inventory.Record.ScopePrefix != nil {
		kept, err := keepWholeInventory(ctx, queries, previous)
		if kept || err != nil {
			return storage.InventoryUseResult{}, err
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
	if inventory.Record.Ownership == storage.InventoryManaged {
		handle.Location = storage.ManagedListingLocation(use.StorageID, use.InventoryID)
	}
	if _, err := writeInventoryHandle(ctx, queries, use.StorageID, storagePK, handle, nil); err != nil {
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

func keepWholeInventory(ctx context.Context, queries *sqlcgen.Queries, selected *extid.Payload) (bool, error) {
	if selected == nil {
		return false, nil
	}
	inventory, err := usableInventory(ctx, queries, *selected)
	return err == nil && inventory.Record.ScopePrefix == nil, err
}

// ClearInventory takes the storage's inventory in use out of use inside
// the caller's transaction: no inventory in use, no handle, and
// varve.in_use false on that inventory's folder, and none of the stored
// figures counted from it. Every observation stays as it is. A storage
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

	if err := queries.SetStorageInventory(ctx, sqlcgen.SetStorageInventoryParams{StoragePk: storagePK}); err != nil {
		return nil, classify(err)
	}
	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return nil, err
	}
	if err := queries.DeleteInventoryHandle(ctx, storagePK); err != nil {
		return nil, classify(err)
	}
	if err := markInventoryFolders(ctx, queries, storagePK, nil); err != nil {
		return nil, err
	}
	return previous, nil
}

// readRegisteredSince is use's read with every path registered since it
// captured its paths read too, from the same listing, so that none is
// passed over: registeredSinceRead naming them, for the caller to read,
// unless use.ReadMoreInTransaction has them read here. Without ReadMore
// such a path is kept as it is.
func readRegisteredSince(ctx context.Context, queries *sqlcgen.Queries, use storage.InventoryUse) (storage.PathRead, error) {
	if use.ReadMoreErr != nil {
		return storage.PathRead{}, use.ReadMoreErr
	}

	read := use.Read
	rows, err := registeredPathsUnder(ctx, queries, use.StorageID, read.Path)
	if err != nil {
		return storage.PathRead{}, err
	}

	var since []string
	for _, row := range rows {
		if !read.Captured[row.Path] {
			since = append(since, row.Path)
		}
	}
	if len(since) == 0 {
		return read, nil
	}
	if use.ReadMore == nil {
		read.KeepUncaptured = true
		return read, nil
	}
	if !use.ReadMoreInTransaction {
		return storage.PathRead{}, &registeredSinceRead{paths: since}
	}

	found, err := use.ReadMore(ctx, since)
	if err != nil {
		return storage.PathRead{}, err
	}
	return read.WithPaths(since, found), nil
}

// registeredSinceRead is UseInventory's refusal to read the listing
// inside its transaction: paths were registered since use's read
// captured its own.
type registeredSinceRead struct {
	paths []string
}

func (err *registeredSinceRead) Error() string {
	return fmt.Sprintf("%d paths were registered since the inventory's read was prepared", len(err.paths))
}

// useRetries is how many times retryUse reads, outside the transaction,
// the paths registered since an inventory's read, and tries again.
const useRetries = 3

// retryUse runs attempt, one write transaction that puts a copy of
// prepared in use, or none with prepared nil. While attempt rolls back
// with registeredSinceRead, it reads those paths from the listing outside
// any transaction, adds them to the copy's read and tries again, at most
// useRetries times; after that the last try reads them inside its
// transaction (ReadMoreInTransaction). A read that fails is replayed in
// the next try (ReadMoreErr), so that the transaction refuses or records
// it as it would its own.
func retryUse(ctx context.Context, prepared *storage.InventoryUse, attempt func(use *storage.InventoryUse) error) error {
	if prepared == nil {
		return attempt(nil)
	}

	use := *prepared
	for retries := 0; ; retries++ {
		err := attempt(&use)
		var since *registeredSinceRead
		if !errors.As(err, &since) {
			return err
		}

		found, readErr := use.ReadMore(ctx, since.paths)
		if readErr != nil {
			use.ReadMoreErr = readErr
			continue
		}
		use.Read = use.Read.WithPaths(since.paths, found)
		use.ReadMoreInTransaction = retries+1 == useRetries
	}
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
		var id string
		if json.Unmarshal([]byte(folder.ValueJson), &id) != nil || !managed[id] {
			continue
		}
		value := "false"
		if id == named {
			value = "true"
		}
		if err := queries.SetInventoryFolderInUse(ctx, sqlcgen.SetInventoryFolderInUseParams{StoragePk: folder.StoragePk, Path: folder.Path, Value: value}); err != nil {
			return classify(err)
		}
	}
	return nil
}

// recordUseRefusal writes refusal as the use_error of a completed
// inventory.
func recordUseRefusal(ctx context.Context, queries *sqlcgen.Queries, inventory extid.Payload, refusal storage.InventoryError) error {
	details, err := json.Marshal(refusal.Details)
	if err != nil {
		return err
	}
	return classify(queries.SetInventoryUseRefusal(ctx, sqlcgen.SetInventoryUseRefusalParams{
		UseError:        sql.NullString{String: refusal.Code, Valid: true},
		UseErrorDetails: sql.NullString{String: string(details), Valid: true},
		ID:              inventory[:],
	}))
}
