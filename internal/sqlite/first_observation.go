// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// ClaimFirstObservation reads, in one transaction, an unobserved registered
// path's registration, refresh generation and the inventory handle
// attached then. A nonzero key requires the path to still have that
// registration. It fences nothing.
func (store *Store) ClaimFirstObservation(ctx context.Context, id extid.StorageID, path string, key storage.RegistrationKey) (storage.FirstObservationClaim, error) {
	return store.ClaimRegistrationObservation(ctx, id, path, key, false)
}

// ClaimRegistrationObservation claims a registration at its current generation
// and inventory handle. A nonzero key is the registration_pk the row must
// have. With replace, an existing observation can be replaced.
func (store *Store) ClaimRegistrationObservation(ctx context.Context, id extid.StorageID, path string, key storage.RegistrationKey, replace bool) (storage.FirstObservationClaim, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.FirstObservationClaim{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.FirstObservationClaim{}, err
	}
	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) && key != 0 {
		return storage.FirstObservationClaim{}, storage.ErrRegistrationGone
	}
	if errors.Is(err, sql.ErrNoRows) {
		return storage.FirstObservationClaim{}, storage.ErrPathRecordNotFound
	}
	if err != nil {
		return storage.FirstObservationClaim{}, classify(err)
	}
	if key != 0 && storage.RegistrationKey(row.RegistrationPk) != key {
		return storage.FirstObservationClaim{}, storage.ErrRegistrationGone
	}
	if row.ObservedAt != nil && !replace {
		return storage.FirstObservationClaim{}, storage.ErrAlreadyObserved
	}
	// The key identifies the registration; a malformed registered_at still
	// makes the row one the claim refuses, as every reader of it does.
	if _, valid := nullableTime(row.RegisteredAt); !valid {
		return storage.FirstObservationClaim{}, errors.New("stored registration time is invalid")
	}

	claim := storage.FirstObservationClaim{
		RegistrationKey: storage.RegistrationKey(row.RegistrationPk),
		Generation:      row.RefreshGeneration,
	}
	handle, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return claim, nil
	}
	if err != nil {
		return storage.FirstObservationClaim{}, classify(err)
	}
	if claim.Handle, err = inventoryHandleRecord(ctx, queries, handle, id, store.listingHome); err != nil {
		return storage.FirstObservationClaim{}, err
	}
	claim.Attached = true
	return claim, nil
}

// PublishFirstObservation writes record to path while the path is still
// the claimed registration, unobserved at the claimed generation, and the
// attached inventory is still the claimed one, or still none. A
// registration removed, or removed and made again, since the claim is
// storage.ErrRegistrationGone.
func (store *Store) PublishFirstObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, _ time.Time) (bool, error) {
	return store.PublishRegistrationObservation(ctx, id, path, claim, record, false)
}

// PublishRegistrationObservation publishes against the claimed registration,
// refresh generation, and inventory handle. With replace, publication also
// advances the refresh generation.
func (store *Store) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	if !observation.KindValidFor(id.Type, record.Kind) {
		return false, errors.New("observation kind is invalid for storage resource")
	}
	if record.Source != storage.ObservationSourceLive && record.Source != storage.ObservationSourceInventory {
		return false, errors.New("observation source is invalid")
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return false, err
	}
	if err := requireClaimedRegistration(ctx, queries, storagePK, path, claim); err != nil {
		return false, err
	}
	if err := requireClaimedHandle(ctx, queries, id, storagePK, claim, store.listingHome); err != nil {
		return false, err
	}

	params := firstObservationParams(storagePK, path, claim.Generation, record)
	params.ReplaceObservation = replace
	result, err := queries.PublishFirstObservation(ctx, params)
	if err != nil {
		return false, classify(err)
	}
	published, err := rowsChanged(result)
	if err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}
	return published, nil
}

// requireClaimedRegistration reports storage.ErrRegistrationGone unless
// path still has the row found by the claim. SQLite assigns a new key
// on each insert, even when the registration timestamps tie.
func requireClaimedRegistration(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, claim storage.FirstObservationClaim) error {
	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrRegistrationGone
	}
	if err != nil {
		return classify(err)
	}
	if storage.RegistrationKey(row.RegistrationPk) != claim.RegistrationKey {
		return storage.ErrRegistrationGone
	}
	return nil
}

// requireClaimedHandle reports storage.ErrInventoryHandleChanged unless the
// attached inventory of resource id, as read in listingHome, is still the
// one claim selected against, or still none.
func requireClaimedHandle(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, storagePK int64, claim storage.FirstObservationClaim, listingHome string) error {
	if claim.Attached {
		_, err := attachedDataset(ctx, queries, id, storagePK, claim.Handle, listingHome)
		return err
	}

	_, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return classify(err)
	}
	return storage.ErrInventoryHandleChanged
}

// firstObservationParams is record's columns for one path.
func firstObservationParams(storagePK int64, path string, generation int64, record storage.ObservationRecord) sqlcgen.PublishFirstObservationParams {
	params := sqlcgen.PublishFirstObservationParams{
		Kind:                   string(record.Kind),
		Coverage:               string(record.Coverage),
		ObservedAt:             formatTime(record.ObservedAt),
		PermissionDeniedCount:  record.PermissionDeniedCount,
		NestedMountCount:       record.NestedMountCount,
		SymlinkCount:           record.SymlinkCount,
		OverBudgetCount:        record.BudgetCount,
		IoErrorCount:           record.IOErrorCount,
		UnreadEntriesOnly:      nullInt64(record.UnreadEntriesOnly),
		ObservationSource:      nullableText(string(record.Source)),
		ObservationRun:         nullableText(record.Run),
		ObservationInventoryID: inventoryIDBytes(record.InventoryID),
		StoragePk:              storagePK,
		Path:                   path,
		RefreshGeneration:      generation,
	}
	params.VersionInventoryID, params.VersionManifestSha256 = versionColumns(record.WrittenInto)
	if record.Exact != nil {
		params.EntrySizeBytes = nullableInt64Value(record.Exact.SizeBytes)
		params.EntryAllocatedBytes = nullableInt64Value(record.Exact.AllocatedBytes)
		params.EntryLastModifiedAt = nullableFormattedTime(record.Exact.ModifiedAt)
	}
	if record.Stats != nil {
		params.SubtreeFileCount = record.Stats.Count
		params.SubtreeSizeBytes = nullableInt64Value(record.Stats.SizeBytes)
		params.SubtreeAllocatedBytes = nullableInt64Value(record.Stats.AllocatedBytes)
		params.SubtreeLastModifiedAt = nullableFormattedTime(record.Stats.ModifiedAt)
		params.SubtreeUnsizedFiles = record.Stats.UnsizedFiles
		params.SubtreeUnmeasuredEntries = record.Stats.UnmeasuredEntries
	}
	return params
}
