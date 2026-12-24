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

// FindExternalInventory reads the inventory of the storage id recorded from
// location with the manifest manifestSHA256, and whether there is one.
func (store *Store) FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (storage.InventoryRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	return findExternalInventory(ctx, sqlcgen.New(tx), id, location, manifestSHA256)
}

// InsertExternalInventory records an imported listing as a completed
// external inventory, in one transaction that writes that row alone: no
// handle, no selection and no path. When the storage records the same
// location and manifest already, the unique index refuses the row; nothing
// is written, and the recorded inventory is returned with false.
func (store *Store) InsertExternalInventory(ctx context.Context, row storage.ExternalInventory) (storage.InventoryRecord, bool, error) {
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
	inserted, err := queries.InsertImportedInventory(ctx, externalInventoryParams(storagePK, row))
	if isUniqueViolation(err) {
		recorded, found, findErr := findExternalInventory(ctx, queries, row.StorageID, row.Location, row.Result.ManifestSHA256)
		if findErr != nil || !found {
			return storage.InventoryRecord{}, false, errors.Join(classify(err), findErr)
		}
		return recorded, false, nil
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}

	// A row just inserted is in no storage's use.
	record, err := inventoryRecordOf(inserted, storage.OwnerKind(row.StorageID.Type), row.StorageID.Payload[:], nil)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	return record, true, nil
}

func findExternalInventory(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, location, manifestSHA256 string) (storage.InventoryRecord, bool, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}
	found, err := queries.GetImportedInventory(ctx, sqlcgen.GetImportedInventoryParams{
		StoragePk:      storagePK,
		Location:       nullString(location),
		ManifestSha256: nullString(manifestSHA256),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryRecord{}, false, nil
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}

	row, err := queries.GetInventoryByID(ctx, found.ID)
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}
	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID)
	return record, err == nil, err
}

// externalInventoryParams is the row of an import: completed and settled
// when it was imported, with its result, its pins, and no request,
// attempt, access mode or use error.
func externalInventoryParams(storagePK int64, row storage.ExternalInventory) sqlcgen.InsertImportedInventoryParams {
	result := row.Result
	return sqlcgen.InsertImportedInventoryParams{
		ID:                row.ID[:],
		StoragePk:         storagePK,
		ImportedAt:        nullTime(&row.ImportedAt),
		Ownership:         string(storage.InventoryExternal),
		Location:          nullString(row.Location),
		ScopePrefix:       nullString(row.ScopePrefix),
		Snapshot:          append([]byte{}, row.Snapshot...),
		StorageMatch:      nullString(string(row.StorageMatch)),
		SettledAt:         nullTime(&row.ImportedAt),
		UnreadEntriesOnly: nullInt64(result.UnreadEntriesOnly),
		Coverage:          nullString(string(result.Coverage)),
		ObjectCount:       nullInt64(result.FileCount),
		TotalBytes:        nullInt64(result.SizeBytes),
		AllocatedBytes:    nullInt64(result.AllocatedBytes),
		UnsizedFiles:      result.UnsizedFiles,
		UnmeasuredEntries: result.UnmeasuredEntries,
		ObservedFrom:      nullTime(result.ListingStartedAt),
		ObservedThrough:   nullTime(&result.ListingFinishedAt),
		ManifestSha256:    nullString(result.ManifestSHA256),
		ArtifactState:     nullString("available"),
	}
}
