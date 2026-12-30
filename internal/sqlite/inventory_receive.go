// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// FindCommittedInventory finds an inventory by its commit
// (storage.InventoryReceiveStore).
func (store *Store) FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (storage.InventoryRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	return findCommittedInventory(ctx, sqlcgen.New(tx), id, commitKey)
}

// InsertReceivedInventory records a received listing
// (storage.InventoryReceiveStore). The unique index on the commit key is what
// refuses a repeat.
func (store *Store) InsertReceivedInventory(ctx context.Context, row storage.ExternalInventory) (storage.InventoryRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	storagePK, err := getStoragePK(ctx, queries, row.StorageID)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if row.Origin == storage.OriginClient {
		if err := requireClientRead(ctx, queries, row.StorageID); err != nil {
			return storage.InventoryRecord{}, false, err
		}
	}
	params, err := externalInventoryParams(storagePK, row)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	params.Ownership = string(storage.InventoryReceived)
	params.Origin = string(row.Origin)
	params.CommitKey = storedDigest(row.CommitKey)
	params.ImportedFrom = nullString(row.ImportedFrom)
	params.Location = sql.NullString{}
	inserted, err := queries.InsertImportedInventory(ctx, params)
	if isRecordedInventory(err) {
		recorded, found, findErr := findCommittedInventory(ctx, queries, row.StorageID, row.CommitKey)
		if findErr != nil || !found {
			return storage.InventoryRecord{}, false, errors.Join(classify(err), findErr)
		}
		return recorded, false, nil
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}

	// A row just inserted is in no storage's use.
	record, err := inventoryRecordOf(inserted, storage.OwnerKind(row.StorageID.Type), row.StorageID.Payload[:], false)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	return record, true, nil
}

func findCommittedInventory(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, commitKey string) (storage.InventoryRecord, bool, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	found, err := queries.GetCommittedInventory(ctx, sqlcgen.GetCommittedInventoryParams{
		StoragePk: storagePK,
		CommitKey: storedDigest(commitKey),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryRecord{}, false, nil
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}

	row, err := queries.GetInventoryByID(ctx, found.InventoryID)
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0)
	return record, err == nil, err
}

// PutReceivedInventoryInUse puts a received inventory in use and applies
// retention, in one transaction (storage.InventoryReceiveStore).
func (store *Store) PutReceivedInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time, home string) (storage.InventoryUseResult, []storage.ListingFiles, error) {
	var result storage.InventoryUseResult
	var dropped []storage.ListingFiles
	err := storage.RetryUse(ctx, &use, func(use *storage.InventoryUse) error {
		var err error
		result, dropped, err = store.putReceivedInventoryInUse(ctx, *use, now, home)
		return err
	})
	return result, dropped, err
}

func (store *Store) putReceivedInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time, home string) (storage.InventoryUseResult, []storage.ListingFiles, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryUseResult{}, nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(newPreparedTx(tx))
	if _, err := getStoragePK(ctx, queries, use.StorageID); err != nil {
		return storage.InventoryUseResult{}, nil, err
	}
	inventory, err := usableInventory(ctx, queries, use.InventoryID)
	if err != nil {
		return storage.InventoryUseResult{}, nil, err
	}
	fromClient := inventory.Record.Origin == storage.OriginClient
	if fromClient {
		if err := requireClientRead(ctx, queries, use.StorageID); err != nil {
			return storage.InventoryUseResult{}, nil, err
		}
	}
	result, err := UseInventoryAutomatically(ctx, queries, use, now)
	if err != nil {
		return storage.InventoryUseResult{}, nil, err
	}

	var dropped []storage.ListingFiles
	if result.Changed && fromClient && use.Handle.ScopePrefix == "" {
		settled := storage.SettledInventory{
			StorageID: use.StorageID,
			ID:        use.InventoryID,
			Status:    storage.InventoryCompleted,
			Use:       storage.ListingUsed,
			Replaced:  result.Previous,
			Received:  true,
		}
		if dropped, err = retainSettledListing(ctx, queries, home, settled); err != nil {
			return storage.InventoryUseResult{}, nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return storage.InventoryUseResult{}, nil, classify(err)
	}
	return result, dropped, nil
}

// DeleteSurplusReceivedInventories deletes the received inventories past the
// newest kept of each origin (storage.InventoryReceiveStore). A received
// inventory's folder is never registered, so no registration goes with it.
func (store *Store) DeleteSurplusReceivedInventories(ctx context.Context, id extid.StorageID, kept int) ([]storage.ListingFiles, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	rows, err := queries.DeleteSurplusReceivedInventories(ctx, sqlcgen.DeleteSurplusReceivedInventoriesParams{StoragePk: storagePK, Kept: int64(kept)})
	if err != nil {
		return nil, classify(err)
	}
	dropped := make([]storage.ListingFiles, 0, len(rows))
	for _, row := range rows {
		inventoryID, err := inventoryIDValue(row.InventoryID)
		if err != nil {
			return nil, err
		}
		deleted := storage.InventoryRecord{ID: inventoryID, StorageID: id, Ownership: storage.InventoryOwnership(row.Ownership), Attempt: int64Pointer(row.Attempt)}
		listing, _ := storage.ListingFilesOf(deleted)
		dropped = append(dropped, listing)
	}

	if err := tx.Commit(); err != nil {
		return nil, classify(err)
	}
	return dropped, nil
}

// requireClientRead refuses a storage that no client reads for whole-inventory
// listing (storage.CheckClientRead), as the caller's transaction finds it.
func requireClientRead(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) error {
	return checkClientAccess(ctx, queries, id, storage.CheckClientRead)
}

// requireClientLiveRead refuses a storage that no client reads live
// (storage.CheckClientLiveRead), as the caller's transaction finds it.
func requireClientLiveRead(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) error {
	return checkClientAccess(ctx, queries, id, storage.CheckClientLiveRead)
}

func checkClientAccess(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, check func(extid.StorageID, storage.FilesystemRecord, storage.BucketRecord) error) error {
	if id.Type == extid.Filesystem {
		row, err := queries.GetFilesystemByID(ctx, id.Payload[:])
		if err != nil {
			return recordError(err)
		}
		filesystem, err := filesystemRecord(filesystemRow(row))
		if err != nil {
			return err
		}
		return check(id, filesystem, storage.BucketRecord{})
	}
	row, err := queries.GetBucketByID(ctx, id.Payload[:])
	if err != nil {
		return bucketRecordError(err)
	}
	bucket, err := bucketRecord(bucketRow(row))
	if err != nil {
		return err
	}
	return check(id, storage.FilesystemRecord{}, bucket)
}
