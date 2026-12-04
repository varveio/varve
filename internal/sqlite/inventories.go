// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/swathrun"
	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// GetInventory returns one inventory of the resource, or
// swathrun.ErrNotFound.
func (store *Store) GetInventory(ctx context.Context, ref swathrun.Ref) (swathrun.Inventory, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return swathrun.Inventory{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, ref.StorageID)
	if err != nil {
		return swathrun.Inventory{}, err
	}
	row, err := queries.GetInventory(ctx, sqlcgen.GetInventoryParams{StoragePk: storagePK, ID: ref.ID[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return swathrun.Inventory{}, swathrun.ErrNotFound
	}
	if err != nil {
		return swathrun.Inventory{}, classify(err)
	}
	return inventoryRecord(ref.StorageID, row)
}

// ListAllInventories returns one page of every resource's inventories in
// the given statuses, newest request first, and the count of all that
// match, from one read snapshot.
func (store *Store) ListAllInventories(ctx context.Context, query swathrun.AllListQuery) ([]swathrun.Inventory, int64, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	before := query.AfterSequence
	if before <= 0 {
		before = math.MaxInt64
	}
	statuses := statusNames(query.Statuses)
	rows, err := queries.ListAllInventories(ctx, sqlcgen.ListAllInventoriesParams{
		Statuses:    statuses,
		InventoryPk: before,
		Limit:       int64(query.Limit),
	})
	if err != nil {
		return nil, 0, classify(err)
	}
	total, err := queries.CountAllInventories(ctx, statuses)
	if err != nil {
		return nil, 0, classify(err)
	}

	records := make([]swathrun.Inventory, 0, len(rows))
	for _, row := range rows {
		record, err := ownedInventoryRecord(row.ResourceKind, row.StorageID, row.Inventory)
		if err != nil {
			return nil, 0, err
		}
		records = append(records, record)
	}
	return records, total, nil
}

// ownedInventoryRecord maps a stored row read with the resource that owns
// it.
func ownedInventoryRecord(kind string, payload []byte, row sqlcgen.Inventory) (swathrun.Inventory, error) {
	owner, err := storageID(kind, payload)
	if err != nil {
		return swathrun.Inventory{}, err
	}
	return inventoryRecord(owner, row)
}

// inventoryRecord maps a stored row; the record's CHECK constraints keep
// its enumerations valid.
func inventoryRecord(storageID extid.StorageID, row sqlcgen.Inventory) (swathrun.Inventory, error) {
	var id extid.Payload
	if len(row.ID) != len(id) {
		return swathrun.Inventory{}, errors.New("database contains an invalid inventory ID")
	}
	copy(id[:], row.ID)

	record := swathrun.Inventory{
		Ref:         swathrun.Ref{StorageID: storageID, ID: id},
		Sequence:    row.InventoryPk,
		Status:      swathrun.Status(row.EngineStatus),
		Attempt:     row.Attempt.Int64,
		AuthMode:    swathrun.AuthMode(row.AuthMode.String),
		Ownership:   swathrun.DatasetOwnership(row.Ownership),
		Location:    row.Location.String,
		Snapshot:    row.Snapshot,
		ScopePrefix: row.ScopePrefix.String,
		UseError:    row.UseError.String,
	}
	if err := decodeInventoryTimes(row, &record); err != nil {
		return swathrun.Inventory{}, err
	}
	if err := json.Unmarshal([]byte(row.LaunchOptions), &record.LaunchOptions); err != nil {
		return swathrun.Inventory{}, fmt.Errorf("decode inventory launch options: %w", err)
	}
	if err := json.Unmarshal([]byte(row.Resupply), &record.Resupply); err != nil {
		return swathrun.Inventory{}, fmt.Errorf("decode inventory resupply names: %w", err)
	}

	var err error
	if record.Progress, err = inventoryProgress(row); err != nil {
		return swathrun.Inventory{}, err
	}
	if record.Result, err = inventoryResult(row); err != nil {
		return swathrun.Inventory{}, err
	}
	return record, nil
}

func decodeInventoryTimes(row sqlcgen.Inventory, record *swathrun.Inventory) error {
	var err error
	if record.RequestedAt, err = parseNullTime(row.RequestedAt); err != nil {
		return fmt.Errorf("parse inventory request time: %w", err)
	}
	if record.ImportedAt, err = parseNullTime(row.ImportedAt); err != nil {
		return fmt.Errorf("parse inventory import time: %w", err)
	}
	if record.SettledAt, err = parseNullTime(row.SettledAt); err != nil {
		return fmt.Errorf("parse inventory settlement time: %w", err)
	}
	if record.CancelRequestedAt, err = parseNullTime(row.CancelRequestedAt); err != nil {
		return fmt.Errorf("parse inventory cancellation time: %w", err)
	}
	return nil
}

func inventoryProgress(row sqlcgen.Inventory) (*swathrun.Progress, error) {
	if !row.ProgressPhase.Valid {
		return nil, nil
	}

	asOf, err := parseNullTime(row.ProgressAsOf)
	if err != nil {
		return nil, fmt.Errorf("parse inventory progress time: %w", err)
	}
	if asOf == nil {
		return nil, errors.New("database contains inventory progress without a time")
	}
	return &swathrun.Progress{
		Phase:             swathrun.Phase(row.ProgressPhase.String),
		EntriesListed:     row.ProgressEntriesListed.Int64,
		EntriesRetained:   int64Pointer(row.ProgressEntriesRetained),
		ObjectBytesListed: int64Pointer(row.ProgressObjectBytesListed),
		AsOf:              *asOf,
	}, nil
}

func inventoryResult(row sqlcgen.Inventory) (*swathrun.Result, error) {
	if !row.Coverage.Valid {
		return nil, nil
	}

	observedFrom, err := parseNullTime(row.ObservedFrom)
	if err != nil {
		return nil, fmt.Errorf("parse inventory observation start: %w", err)
	}
	observedThrough, err := parseNullTime(row.ObservedThrough)
	if err != nil {
		return nil, fmt.Errorf("parse inventory observation end: %w", err)
	}
	if observedThrough == nil {
		return nil, errors.New("database contains an inventory result without an observation end")
	}
	return &swathrun.Result{
		Coverage:        swathrun.Coverage(row.Coverage.String),
		ObjectCount:     int64Pointer(row.ObjectCount),
		TotalBytes:      int64Pointer(row.TotalBytes),
		ObservedFrom:    observedFrom,
		ObservedThrough: *observedThrough,
		ManifestSHA256:  row.ManifestSha256.String,
		DatasetBytes:    int64Pointer(row.DatasetBytes),
		ArtifactState:   swathrun.ArtifactState(row.ArtifactState.String),
	}, nil
}

func statusNames(statuses []swathrun.Status) []string {
	names := make([]string, len(statuses))
	for index, status := range statuses {
		names[index] = string(status)
	}
	return names
}

func nullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

func nullInt64(value *int64) sql.NullInt64 {
	if value == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *value, Valid: true}
}

func nullTime(value *time.Time) sql.NullString {
	if value == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: formatTime(*value), Valid: true}
}

func parseNullTime(value sql.NullString) (*time.Time, error) {
	if !value.Valid {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func int64Pointer(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

func isUniqueViolation(err error) bool {
	var sqliteError *sqliteDriver.Error
	return errors.As(err, &sqliteError) && sqliteError.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}
