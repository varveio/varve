// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// GetInventoryRecord reads one inventory, with whether its storage has it
// in use, in one snapshot. An ID that names none is
// storage.ErrInventoryNotFound.
func (store *Store) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	row, err := sqlcgen.New(store.db).GetInventoryByID(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryRecord{}, storage.ErrInventoryNotFound
	}
	if err != nil {
		return storage.InventoryRecord{}, classify(err)
	}

	return inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0)
}

// ListInventoryRecords reads one page of the inventories filter selects,
// newest first, after the key after when it is not nil, and how many the
// filter selects on every page, in one snapshot. A storage the record does
// not have is storage.ErrStorageNotFound.
func (store *Store) ListInventoryRecords(ctx context.Context, filter storage.InventoryFilter, after *storage.InventoryKey, limit int) ([]storage.InventoryRecord, int64, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, classify(err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := sqlcgen.New(tx)

	var storagePK, status any
	if filter.Storage != nil {
		pk, err := getStoragePK(ctx, queries, *filter.Storage)
		if err != nil {
			return nil, 0, err
		}
		storagePK = pk
	}
	if filter.Status != "" {
		status = string(filter.Status)
	}

	rows, err := listInventoryPage(ctx, queries, storagePK, status, after, limit)
	if err != nil {
		return nil, 0, classify(err)
	}
	total, err := queries.CountInventoryPage(ctx, sqlcgen.CountInventoryPageParams{StoragePk: storagePK, Status: status})
	if err != nil {
		return nil, 0, classify(err)
	}

	records := make([]storage.InventoryRecord, len(rows))
	for index, row := range rows {
		if records[index], err = inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUse != 0); err != nil {
			return nil, 0, err
		}
	}
	return records, total, nil
}

// listInventoryPage reads a page of the inventories of one storage, or of
// every storage when storagePK is nil.
func listInventoryPage(ctx context.Context, queries *sqlcgen.Queries, storagePK, status any, after *storage.InventoryKey, limit int) ([]sqlcgen.ListInventoryPageRow, error) {
	params := sqlcgen.ListInventoryPageParams{Status: status, PageLimit: int64(limit)}
	if after != nil {
		params.AfterCreatedAt = storedTime(after.CreatedAt)
		params.AfterID = after.ID[:]
	}
	pk, one := storagePK.(int64)
	if !one {
		return queries.ListInventoryPage(ctx, params)
	}
	ofStorage, err := queries.ListStorageInventoryPage(ctx, sqlcgen.ListStorageInventoryPageParams{
		StoragePk:      pk,
		Status:         params.Status,
		AfterCreatedAt: params.AfterCreatedAt,
		AfterID:        params.AfterID,
		PageLimit:      params.PageLimit,
	})
	rows := make([]sqlcgen.ListInventoryPageRow, len(ofStorage))
	for index, row := range ofStorage {
		rows[index] = sqlcgen.ListInventoryPageRow(row)
	}
	return rows, err
}

// inventoryRecordOf maps a stored row, with its storage's kind and ID and
// whether that storage has it in use. It keeps every column as stored;
// which members a reader is shown is the status's to say.
func inventoryRecordOf(row sqlcgen.Inventory, kind string, storagePayload []byte, inUse bool) (storage.InventoryRecord, error) {
	storageID, err := storage.StorageIDOfKind(kind, storagePayload)
	if err != nil {
		return storage.InventoryRecord{}, err
	}
	if len(row.InventoryID) != len(extid.Payload{}) {
		return storage.InventoryRecord{}, errors.New("database contains an invalid inventory ID")
	}

	record := storage.InventoryRecord{
		StorageID:          storageID,
		Ownership:          storage.InventoryOwnership(row.Ownership),
		Origin:             storage.InventoryOrigin(row.Origin),
		Status:             storage.InventoryStatus(row.Status),
		InterruptionReason: storage.InterruptionReason(row.InterruptionReason.String),
		Stage:              storage.InventoryStage(row.Stage.String),
		InUse:              inUse,
		Location:           optionalString(row.Location),
		ScopePrefix:        optionalString(row.ScopePrefix),
		Anonymous:          row.AuthMode.String == "anonymous",
		Attempt:            int64Pointer(row.Attempt),
		ImportedFrom:       optionalString(row.ImportedFrom),

		CommittedManifestSHA256: digestOf(row.CommittedManifestSha256),
		CommitKey:               digestOf(row.CommitKey),

		StorageMatch:     storage.InventoryStorageMatch(row.StorageMatch.String),
		ReportFormat:     row.ReportFormat.String,
		ReportRequestKey: digestOf(row.ReportRequestKey),
	}
	copy(record.ID[:], row.InventoryID)

	readInventoryTimes(row, &record)
	if record.Result, err = resultOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	var listingError []byte
	if row.ListingError.Valid {
		listingError = []byte(row.ListingError.String)
	}
	if record.ListingError, err = storage.ListingErrorOf(record.Status, listingError); err != nil {
		return storage.InventoryRecord{}, err
	}
	if record.UseError, err = useErrorOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	return record, nil
}

func readInventoryTimes(row sqlcgen.Inventory, record *storage.InventoryRecord) {
	record.CreatedAt = timeOf(row.CreatedAt)
	record.AttemptStartedAt = nullTimeOf(row.AttemptStartedAt)
	record.FinishedAt = nullTimeOf(row.FinishedAt)
	record.CancelRequestedAt = nullTimeOf(row.CancelRequestedAt)
}

func resultOf(row sqlcgen.Inventory) (*storage.InventoryResult, error) {
	if !row.Coverage.Valid {
		return nil, nil
	}

	finished := nullTimeOf(row.ObservedAt)
	if finished == nil {
		return nil, errors.New("database contains an inventory result without a listing end")
	}

	return &storage.InventoryResult{
		Coverage:              storage.InventoryCoverage(row.Coverage.String),
		UnreadEntriesOnly:     int64Pointer(row.UnreadEntriesOnly),
		FileCount:             int64Pointer(row.FileCount),
		SizeBytes:             int64Pointer(row.SizeBytes),
		AllocatedBytes:        int64Pointer(row.AllocatedBytes),
		LeftOut:               storage.LeftOut{UnsizedFiles: row.UnsizedFiles, UnmeasuredEntries: row.UnmeasuredEntries},
		ListingStartedAt:      nullTimeOf(row.ObservedFrom),
		ListingFinishedAt:     *finished,
		ReportFormat:          row.ReportFormat.String,
		HierarchicalNamespace: boolOf(row.HierarchicalNamespace),
		ManifestSHA256:        digestOf(row.ManifestSha256),
		VolumeID:              volumeIDFromColumns(row.VolumeIDKind, row.VolumeIDValue),
	}, nil
}

// useErrorOf is why the inventory was not put in use: use_error holds the
// error's code, and use_error_details its details, a JSON object.
func useErrorOf(row sqlcgen.Inventory) (*storage.InventoryError, error) {
	if !row.UseError.Valid {
		return nil, nil
	}

	failure := &storage.InventoryError{Code: row.UseError.String}
	if row.UseErrorDetails.Valid {
		if err := json.Unmarshal([]byte(row.UseErrorDetails.String), &failure.Details); err != nil {
			return nil, fmt.Errorf("database contains invalid inventory use error details: %w", err)
		}
	}
	return failure, nil
}

func optionalString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}
