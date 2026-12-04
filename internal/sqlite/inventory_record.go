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

	return inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID)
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

	params := sqlcgen.ListInventoryPageParams{StoragePk: storagePK, Status: status, PageLimit: int64(limit)}
	if after != nil {
		params.AfterCreatedAt = formatTime(after.CreatedAt)
		params.AfterID = after.ID[:]
	}
	rows, err := queries.ListInventoryPage(ctx, params)
	if err != nil {
		return nil, 0, classify(err)
	}
	total, err := queries.CountInventoryPage(ctx, sqlcgen.CountInventoryPageParams{StoragePk: storagePK, Status: status})
	if err != nil {
		return nil, 0, classify(err)
	}

	records := make([]storage.InventoryRecord, len(rows))
	for index, row := range rows {
		if records[index], err = inventoryRecordOf(row.Inventory, row.ResourceKind, row.StorageID, row.InUseID); err != nil {
			return nil, 0, err
		}
	}
	return records, total, nil
}

// inventoryRecordOf maps a stored row, with its storage's kind and ID and
// the ID of the inventory that storage has in use. It keeps every column
// as stored; which members a reader is shown is the status's to say.
func inventoryRecordOf(row sqlcgen.Inventory, kind string, storagePayload, inUse []byte) (storage.InventoryRecord, error) {
	storageID, err := storageID(kind, storagePayload)
	if err != nil {
		return storage.InventoryRecord{}, err
	}
	if len(row.ID) != len(extid.Payload{}) {
		return storage.InventoryRecord{}, errors.New("database contains an invalid inventory ID")
	}

	record := storage.InventoryRecord{
		StorageID:          storageID,
		Ownership:          storage.InventoryOwnership(row.Ownership),
		Status:             storage.InventoryStatus(row.Status),
		InterruptionReason: storage.InterruptionReason(row.InterruptionReason.String),
		Stage:              storage.InventoryStage(row.EnginePhase.String),
		InUse:              string(inUse) == string(row.ID),
		Location:           optionalString(row.Location),
		ScopePrefix:        optionalString(row.ScopePrefix),
		Anonymous:          row.AuthMode.String == "anonymous",
		Attempt:            int64Pointer(row.Attempt),

		StorageMatch: storage.InventoryStorageMatch(row.StorageMatch.String),
	}
	copy(record.ID[:], row.ID)

	if err := readInventoryTimes(row, &record); err != nil {
		return storage.InventoryRecord{}, err
	}
	if record.Progress, err = progressOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	if record.Result, err = resultOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	if record.ListingError, err = listingErrorOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	if record.UseError, err = useErrorOf(row); err != nil {
		return storage.InventoryRecord{}, err
	}
	return record, nil
}

func readInventoryTimes(row sqlcgen.Inventory, record *storage.InventoryRecord) error {
	created := row.RequestedAt
	if !created.Valid {
		created = row.ImportedAt
	}
	createdAt, err := parseNullTime(created)
	if err != nil || createdAt == nil {
		return fmt.Errorf("database contains an inventory without a valid creation time: %v", err)
	}
	record.CreatedAt = *createdAt

	if record.AttemptStartedAt, err = parseNullTime(row.AttemptStartedAt); err != nil {
		return fmt.Errorf("parse inventory attempt start: %w", err)
	}
	if record.FinishedAt, err = parseNullTime(row.SettledAt); err != nil {
		return fmt.Errorf("parse inventory finish: %w", err)
	}
	if record.CancelRequestedAt, err = parseNullTime(row.CancelRequestedAt); err != nil {
		return fmt.Errorf("parse inventory cancel request: %w", err)
	}
	return nil
}

func progressOf(row sqlcgen.Inventory) (*storage.InventoryProgress, error) {
	updatedAt, err := parseNullTime(row.ProgressAsOf)
	if err != nil {
		return nil, fmt.Errorf("parse inventory progress time: %w", err)
	}
	if updatedAt == nil {
		return nil, nil
	}

	return &storage.InventoryProgress{
		EntryCount:     row.ProgressEntriesListed.Int64,
		SizeBytes:      int64Pointer(row.ProgressObjectBytesListed),
		AllocatedBytes: int64Pointer(row.ProgressAllocatedBytes),
		UpdatedAt:      *updatedAt,
	}, nil
}

func resultOf(row sqlcgen.Inventory) (*storage.InventoryResult, error) {
	if !row.Coverage.Valid {
		return nil, nil
	}

	started, err := parseNullTime(row.ObservedFrom)
	if err != nil {
		return nil, fmt.Errorf("parse inventory listing start: %w", err)
	}
	finished, err := parseNullTime(row.ObservedThrough)
	if err != nil || finished == nil {
		return nil, fmt.Errorf("database contains an inventory result without a valid listing end: %v", err)
	}

	return &storage.InventoryResult{
		Coverage:          storage.InventoryCoverage(row.Coverage.String),
		UnreadEntriesOnly: int64Pointer(row.UnreadEntriesOnly),
		FileCount:         int64Pointer(row.ObjectCount),
		SizeBytes:         int64Pointer(row.TotalBytes),
		AllocatedBytes:    int64Pointer(row.AllocatedBytes),
		LeftOut:           storage.LeftOut{UnsizedFiles: row.UnsizedFiles, UnmeasuredEntries: row.UnmeasuredEntries},
		ListingStartedAt:  started,
		ListingFinishedAt: *finished,
		ManifestSHA256:    row.ManifestSha256.String,
		VolumeID:          volumeIDFromColumns(row.VolumeIDKind, row.VolumeIDValue),
		ArtifactState:     storage.InventoryArtifactState(row.ArtifactState.String),
	}, nil
}

// storedError is the JSON of listing_error: an error's code and details.
type storedError struct {
	Code    string         `json:"code"`
	Details map[string]any `json:"details"`
}

// listingErrorOf is why the listing failed: listing_error, which holds an
// error's code and details. A failed inventory must hold one.
func listingErrorOf(row sqlcgen.Inventory) (*storage.InventoryError, error) {
	if !row.ListingError.Valid {
		if storage.InventoryStatus(row.Status) == storage.InventoryFailed {
			return nil, errors.New("database contains a failed inventory without a listing error")
		}
		return nil, nil
	}

	var stored storedError
	if err := json.Unmarshal([]byte(row.ListingError.String), &stored); err != nil || stored.Code == "" {
		return nil, fmt.Errorf("database contains an invalid inventory listing error: %v", err)
	}
	return &storage.InventoryError{Code: stored.Code, Details: stored.Details}, nil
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
