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

// ActiveInventory reads the storage's inventory that is pending, running
// or canceling, and false when it has none.
func (store *Store) ActiveInventory(ctx context.Context, id extid.StorageID) (storage.InventoryRecord, bool, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryRecord{}, false, err
	}

	return activeInventory(ctx, queries, storagePK)
}

func activeInventory(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (storage.InventoryRecord, bool, error) {
	row, err := queries.GetActiveInventoryOfStorage(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryRecord{}, false, nil
	}
	if err != nil {
		return storage.InventoryRecord{}, false, classify(err)
	}

	record, err := inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0)
	return record, err == nil, err
}

// ActiveManagedInventories reads every managed inventory that is pending,
// running or canceling.
func (store *Store) ActiveManagedInventories(ctx context.Context) ([]storage.InventoryRecord, error) {
	rows, err := sqlcgen.New(store.db).ListActiveManagedInventories(ctx)
	if err != nil {
		return nil, classify(err)
	}

	records := make([]storage.InventoryRecord, len(rows))
	for index, row := range rows {
		if records[index], err = inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// InsertPendingInventory records a managed inventory pending at its first
// attempt, listed with credentials. When the storage has an active
// inventory, which the insert finds by the unique index on active rows,
// it records nothing and returns that one with false.
func (store *Store) InsertPendingInventory(ctx context.Context, row storage.PendingInventory) (storage.InventoryRecord, bool, error) {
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
	inserted, err := queries.InsertInventory(ctx, sqlcgen.InsertInventoryParams{
		InventoryID:      row.ID[:],
		StoragePk:        storagePK,
		Status:           string(storage.InventoryPending),
		Attempt:          sql.NullInt64{Int64: 1, Valid: true},
		RequestedAt:      sql.NullString{String: formatTime(row.RequestedAt), Valid: true},
		AuthMode:         sql.NullString{String: storage.InventoryAuthMode(row.Anonymous), Valid: true},
		ReportFormat:     nullString(row.ReportFormat),
		ReportRequestKey: nullString(row.ReportRequestKey),
		LaunchOptions:    "[]",
		Resupply:         "[]",
	})
	if isUniqueViolation(err) {
		active, found, findErr := activeInventory(ctx, queries, storagePK)
		if findErr != nil || !found {
			return storage.InventoryRecord{}, false, errors.Join(classify(err), findErr)
		}
		return active, false, nil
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

// MarkInventoryStarting records that the pending attempt is being started.
func (store *Store) MarkInventoryStarting(ctx context.Context, id extid.Payload, attempt int64) (bool, error) {
	changed, err := sqlcgen.New(store.db).MarkInventoryStarting(ctx, sqlcgen.MarkInventoryStartingParams{
		InventoryID: id[:],
		Attempt:     attempt,
	})
	if err != nil {
		return false, classify(err)
	}
	return changed == 1, nil
}

// StartInventoryAttempt makes a pending inventory running at attempt, and
// its registered folder's varve.inventory_status with it.
func (store *Store) StartInventoryAttempt(ctx context.Context, id extid.Payload, attempt int64, at time.Time) (bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	changed, err := queries.StartInventoryAttempt(ctx, sqlcgen.StartInventoryAttemptParams{
		AttemptStartedAt: sql.NullString{String: formatTime(at), Valid: true},
		InventoryID:      id[:],
		Attempt:          attempt,
	})
	if err != nil {
		return false, classify(err)
	}
	if changed != 1 {
		return false, nil
	}

	if err := setInventoryFolderStatus(ctx, queries, id, storage.InventoryRunning); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}
	return true, nil
}

// SettleListing writes, in one transaction, how an active managed
// inventory ended and the registration of Varve's own folders that plan
// returns for the Filesystem that holds home and the storage listed, read
// in that transaction, none while no Filesystem holds home; then the
// settlement's use or its refusal (useCompletedListing); then, when it put
// the listing in use and a write settles it (storage.SettledByWrite),
// retention (retainSettledListing): a read deletes nothing. It returns, for
// the caller to do after the commit, the paths it registered in the
// Filesystem that holds home, for their first observation, and what the
// lister wrote for each inventory retention deleted, to remove. An
// inventory that is no longer active at its attempt, or whose cancel
// request is not as settlement.CancelSeen says, is left as it is, with
// nothing written, and false. A use is tried again as storage.RetryUse says:
// the folders it registers are registered since the use's read, and read
// from the listing before the next try.
// A settlement ListingSettlement.Check refuses writes nothing.
func (store *Store) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	if err := settlement.Check(); err != nil {
		return false, storage.SettledFolders{}, err
	}

	var settled bool
	var folders storage.SettledFolders
	err := storage.RetryUse(ctx, settlement.Use, func(use *storage.InventoryUse) error {
		settlement.Use = use
		var err error
		settled, folders, err = store.settleListing(ctx, settlement, home, plan)
		return err
	})
	return settled, folders, err
}

func (store *Store) settleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	params, err := settleListingParams(settlement)
	if err != nil {
		return false, storage.SettledFolders{}, err
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, storage.SettledFolders{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	changed, err := queries.SettleListing(ctx, params)
	if err != nil {
		return false, storage.SettledFolders{}, classify(err)
	}
	if changed != 1 {
		return false, storage.SettledFolders{}, nil
	}
	folders, err := registerListingFolders(ctx, queries, home, settlement.StorageID, plan, settlement.FinishedAt)
	if err != nil {
		return false, storage.SettledFolders{}, err
	}
	settled, err := useCompletedListing(ctx, queries, settlement)
	if err != nil {
		return false, storage.SettledFolders{}, err
	}
	if settlement.By == storage.SettledByWrite {
		if folders.Dropped, err = retainSettledListing(ctx, queries, home, settled); err != nil {
			return false, storage.SettledFolders{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, storage.SettledFolders{}, classify(err)
	}
	return true, folders, nil
}

// useCompletedListing puts a completed listing of the whole storage in use
// inside the settling transaction, as updateStorage would put it
// (createInventory, One transaction settles it, step 2), after the
// inventory's folder is registered, so that its varve.in_use moves with
// the others. A refusal, found before the transaction or in it, is
// recorded as the inventory's use_error, and the storage keeps the
// inventory it had. It returns the inventory as retention (step 3) takes
// it: put in use by this write, with the one step 2 took out of use, or
// not, which retains nothing.
func useCompletedListing(ctx context.Context, queries *sqlcgen.Queries, settlement storage.ListingSettlement) (storage.SettledInventory, error) {
	settled := storage.SettledInventory{ID: settlement.ID, StorageID: settlement.StorageID, Status: settlement.Status}
	switch {
	case settlement.UseRefusal != nil:
		return settled, recordUseRefusal(ctx, queries, settlement.ID, *settlement.UseRefusal)
	case settlement.Use != nil:
		result, err := UseInventoryAutomatically(ctx, queries, *settlement.Use, settlement.FinishedAt)
		if err != nil {
			return storage.SettledInventory{}, err
		}
		if result.Changed {
			settled.Use = storage.ListingUsed
			settled.Replaced = result.Previous
		}
	}
	return settled, nil
}

// registerListingFolders registers the rows plan returns in the Filesystem
// that holds home, when one does, for the storage listed as queries read
// it, leaving a registered row a row does not admit (writeOwnFolderRows),
// and returns that Filesystem and the paths it registered that had no row.
func registerListingFolders(ctx context.Context, queries *sqlcgen.Queries, home string, listedID extid.StorageID, plan storage.ListingFolderPlan, now time.Time) (storage.SettledFolders, error) {
	place, found, err := ownFolderPlace(ctx, queries, home)
	if err != nil || !found {
		return storage.SettledFolders{}, err
	}
	listed, err := listedStorage(ctx, queries, listedID)
	if err != nil {
		return storage.SettledFolders{}, err
	}
	rows := plan(place, listed)
	if len(rows) == 0 {
		return storage.SettledFolders{}, nil
	}

	registered, err := writeOwnFolderRows(ctx, queries, place, rows, now)
	if err != nil {
		return storage.SettledFolders{}, err
	}
	return storage.SettledFolders{Holder: place.Filesystem, Registered: registered}, nil
}

// listedStorage reads the Filesystem or Bucket id.
func listedStorage(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (storage.ListedStorage, error) {
	if id.Type == extid.Bucket {
		row, err := queries.GetBucketByID(ctx, id.Payload[:])
		if err != nil {
			return storage.ListedStorage{}, bucketRecordError(err)
		}
		bucket, err := bucketRecord(bucketRow(row))
		return storage.ListedStorage{Bucket: &bucket}, err
	}

	filesystem, err := filesystemRecordByID(ctx, queries, id.Payload)
	return storage.ListedStorage{Filesystem: &filesystem}, err
}

// settleListingParams are the columns of a settlement. Each status holds
// what it shows and nothing else: a result only when completed, a listing
// error only when failed. It refuses a failed settlement without a listing
// error and its code, which the record's readers would refuse.
func settleListingParams(settlement storage.ListingSettlement) (sqlcgen.SettleListingParams, error) {
	listingError, err := settlement.StoredListingError()
	if err != nil {
		return sqlcgen.SettleListingParams{}, err
	}

	params := sqlcgen.SettleListingParams{
		InterruptionReason: sql.NullString{String: string(settlement.InterruptionReason), Valid: settlement.InterruptionReason != ""},
		Status:             string(settlement.Status),
		SettledAt:          sql.NullString{String: formatTime(settlement.FinishedAt), Valid: true},
		InventoryID:        settlement.ID[:],
		Attempt:            settlement.Attempt,
	}
	if settlement.CancelSeen {
		params.CancelSeen = 1
	}
	if result := settlement.Result; settlement.Status == storage.InventoryCompleted && result != nil {
		params.Coverage = sql.NullString{String: string(result.Coverage), Valid: true}
		params.ObjectCount = nullInt64(result.FileCount)
		params.TotalBytes = nullInt64(result.SizeBytes)
		params.AllocatedBytes = nullInt64(result.AllocatedBytes)
		params.UnsizedFiles = result.UnsizedFiles
		params.UnmeasuredEntries = result.UnmeasuredEntries
		params.ObservedThrough = sql.NullString{String: formatTime(result.ListingFinishedAt), Valid: true}
		params.ReportFormat = nullString(result.ReportFormat)
		params.StorageMatch = nullString(string(settlement.StorageMatch))
		params.UnreadEntriesOnly = nullInt64(result.UnreadEntriesOnly)
		params.ManifestSha256 = sql.NullString{String: result.ManifestSHA256, Valid: true}
		params.HierarchicalNamespace = nullBool(result.HierarchicalNamespace)
		params.VolumeIDKind, params.VolumeIDValue = volumeIDColumns(result.VolumeID)
		if result.ListingStartedAt != nil {
			params.ObservedFrom = sql.NullString{String: formatTime(*result.ListingStartedAt), Valid: true}
		}
	}
	if listingError != nil {
		params.ListingError = sql.NullString{String: string(listingError), Valid: true}
	}
	return params, nil
}
