// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/varveio/varve/internal/apierr"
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

// InsertCommit records an inventory a client commits, running
// (storage.InventoryReceiveStore). The unique indexes on the storage's active
// inventory and on the commit key are what refuse another.
func (store *Store) InsertCommit(ctx context.Context, row storage.PendingCommit) (storage.InventoryRecord, bool, error) {
	if err := row.Check(); err != nil {
		return storage.InventoryRecord{}, false, err
	}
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
	if row.Location != "" && row.ManifestSHA256 != "" {
		// No index holds an active row's location and manifest.
		recorded, found, err := findExternalInventory(ctx, queries, row.StorageID, row.Location, row.ManifestSHA256)
		if err != nil || found {
			return recorded, false, err
		}
	}
	inserted, err := queries.InsertCommittedInventory(ctx, sqlcgen.InsertCommittedInventoryParams{
		InventoryID:             row.ID[:],
		StoragePk:               storagePK,
		CreatedAt:               storedTime(row.RequestedAt),
		Ownership:               string(row.Ownership()),
		Origin:                  string(row.Origin),
		CommitKey:               storedDigest(row.CommitKey),
		CommittedManifestSha256: storedDigest(row.ManifestSHA256),
		ImportedFrom:            nullString(row.ImportedFrom),
		Location:                nullString(row.Location),
	})
	if isRecordedInventory(err) {
		return recordedBefore(ctx, queries, row, storagePK, err)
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

// recordedBefore is the inventory that kept row from being inserted, which
// failed with cause, and false: the one of its commit key, or else the
// storage's active one.
func recordedBefore(ctx context.Context, queries *sqlcgen.Queries, row storage.PendingCommit, storagePK int64, cause error) (storage.InventoryRecord, bool, error) {
	if row.CommitKey != "" {
		recorded, found, err := findCommittedInventory(ctx, queries, row.StorageID, row.CommitKey)
		if err != nil || found {
			return recorded, false, err
		}
	}
	active, found, err := activeInventory(ctx, queries, storagePK)
	if err != nil || !found {
		return storage.InventoryRecord{}, false, errors.Join(classify(cause), err)
	}
	return active, false, nil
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

// SettleCommit writes how the commit of an active inventory ended, in one
// transaction with its use or the refusal of it, retention and the cap on
// copies not in use (storage.InventoryReceiveStore).
func (store *Store) SettleCommit(ctx context.Context, settlement storage.CommitSettlement, home string) (bool, []storage.ListingFiles, error) {
	if err := settlement.Check(); err != nil {
		return false, nil, err
	}

	var settled bool
	var dropped []storage.ListingFiles
	err := storage.RetryUse(ctx, settlement.Use, func(use *storage.InventoryUse) error {
		settlement.Use = use
		var err error
		settled, dropped, err = store.settleCommit(ctx, settlement, home)
		return err
	})
	return settled, dropped, err
}

func (store *Store) settleCommit(ctx context.Context, settlement storage.CommitSettlement, home string) (bool, []storage.ListingFiles, error) {
	params, err := settleCommitParams(settlement)
	if err != nil {
		return false, nil, err
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(newPreparedTx(tx))

	changed, err := queries.SettleCommittedInventory(ctx, params)
	if err != nil {
		return false, nil, classify(err)
	}
	if changed != 1 {
		return false, nil, nil
	}
	dropped, err := useCommittedListing(ctx, queries, settlement, home)
	if err != nil {
		return false, nil, err
	}
	if settlement.KeptUnused > 0 {
		surplus, err := deleteSurplusReceived(ctx, queries, settlement.StorageID, settlement.KeptUnused)
		if err != nil {
			return false, nil, err
		}
		dropped = append(dropped, surplus...)
	}

	if err := tx.Commit(); err != nil {
		return false, nil, classify(err)
	}
	return true, dropped, nil
}

// useCommittedListing puts the completed inventory of settlement in use, or
// records why it is not, and applies retention to those a client listed. It
// returns the files of each inventory retention deleted. A listing a client
// made of a storage whose reader has changed since is not put in use.
func useCommittedListing(ctx context.Context, queries *sqlcgen.Queries, settlement storage.CommitSettlement, home string) ([]storage.ListingFiles, error) {
	if settlement.UseRefusal != nil {
		return nil, recordUseRefusal(ctx, queries, settlement.ID, *settlement.UseRefusal)
	}
	if settlement.Use == nil {
		return nil, nil
	}
	recorded, err := inventoryInTx(ctx, queries, settlement.ID)
	if err != nil {
		return nil, err
	}
	fromClient := recorded.Origin == storage.OriginClient
	if fromClient {
		err := requireClientRead(ctx, queries, settlement.StorageID)
		if _, refused := errors.AsType[*apierr.Error](err); refused {
			return nil, recordUseRefusal(ctx, queries, settlement.ID, *storage.UseNotFinished())
		}
		if err != nil {
			return nil, err
		}
	}
	result, err := UseInventoryAutomatically(ctx, queries, *settlement.Use, settlement.FinishedAt)
	if err != nil || !result.Changed || !fromClient || recorded.ScopePrefix != nil {
		return nil, err
	}
	return retainSettledListing(ctx, queries, home, storage.SettledInventory{
		StorageID: settlement.StorageID,
		ID:        settlement.ID,
		Status:    storage.InventoryCompleted,
		Use:       storage.ListingUsed,
		Replaced:  result.Previous,
		Received:  true,
	})
}

// settleCommitParams are the columns of settlement. Each status holds what it
// shows and nothing else.
func settleCommitParams(settlement storage.CommitSettlement) (sqlcgen.SettleCommittedInventoryParams, error) {
	params := sqlcgen.SettleCommittedInventoryParams{
		Status:             string(settlement.Status),
		FinishedAt:         sql.NullInt64{Int64: storedTime(settlement.FinishedAt), Valid: true},
		InterruptionReason: nullString(string(settlement.InterruptionReason)),
		Snapshot:           []byte{},
		InventoryID:        settlement.ID[:],
	}
	if settlement.CancelSeen {
		params.CancelSeen = 1
	}
	if settlement.Status == storage.InventoryFailed {
		stored, err := storage.StoredInventoryFailure(settlement.ListingError)
		if err != nil {
			return sqlcgen.SettleCommittedInventoryParams{}, err
		}
		params.ListingError = nullString(string(stored))
	}
	if listing := settlement.Listing; listing != nil {
		result := listing.Result
		params.ScopePrefix = nullString(listing.ScopePrefix)
		params.Snapshot = append(params.Snapshot, listing.Snapshot...)
		params.StorageMatch = nullString(string(listing.StorageMatch))
		params.ManifestSha256 = storedDigest(result.ManifestSHA256)
		params.Coverage = nullString(string(result.Coverage))
		params.UnreadEntriesOnly = nullInt64(result.UnreadEntriesOnly)
		params.FileCount = nullInt64(result.FileCount)
		params.SizeBytes = nullInt64(result.SizeBytes)
		params.AllocatedBytes = nullInt64(result.AllocatedBytes)
		params.UnsizedFiles = result.UnsizedFiles
		params.UnmeasuredEntries = result.UnmeasuredEntries
		params.ObservedFrom = storedNullTime(result.ListingStartedAt)
		params.ObservedAt = storedNullTime(&result.ListingFinishedAt)
		params.ReportFormat = nullString(result.ReportFormat)
		params.HierarchicalNamespace = nullBool(result.HierarchicalNamespace)
	}
	return params, nil
}

// deleteSurplusReceived deletes the received inventories of the storage id not
// in use past the newest kept of each origin (DeleteSurplusReceivedInventories).
// A received inventory's folder is never registered, so no registration goes
// with it.
func deleteSurplusReceived(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, kept int) ([]storage.ListingFiles, error) {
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
