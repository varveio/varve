// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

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
	if key != 0 && storage.RegistrationKey(row.PathPk) != key {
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
		RegistrationKey: storage.RegistrationKey(row.PathPk),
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

// PublishRegistrationObservation publishes against the claimed registration,
// refresh generation, and inventory handle. With replace, publication also
// advances the refresh generation.
func (store *Store) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	return store.publishRegistrationObservation(ctx, id, path, claim, record, replace, true)
}

// PublishPassedOverObservation publishes against the claimed registration
// and refresh generation, whatever inventory is attached.
func (store *Store) PublishPassedOverObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	return store.publishRegistrationObservation(ctx, id, path, claim, record, replace, false)
}

// publishRegistrationObservation writes record to the claimed registration
// at the claimed generation in one transaction, and, with handle, only
// while the claimed inventory handle is still the one attached.
func (store *Store) publishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace, handle bool) (bool, error) {
	if err := storage.CheckRegistrationObservation(id.Type, record); err != nil {
		return false, err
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
	row, err := requireClaimedRegistration(ctx, queries, storagePK, path, claim)
	if err != nil {
		return false, err
	}
	if handle {
		if err := requireClaimedHandle(ctx, queries, id, storagePK, claim, store.listingHome); err != nil {
			return false, err
		}
	}

	existing, err := existingObservationFromRow(row)
	if err != nil {
		return false, err
	}
	candThrough := record.CurrentThrough()
	candidate := storage.CandidateObservation{
		ObservedFrom:   record.ObservedFrom,
		ObservedAt:     record.ObservedAt,
		CurrentThrough: &candThrough,
		FromReport:     record.FromReport,
		Kind:           record.Kind,
		Coverage:       record.Coverage,
		Source:         record.Source,
		InventoryID:    candidateInventoryID(record),
	}
	if !storage.RegistrationObservationReplaces(existing, candidate, replace) {
		return false, nil
	}

	lineage, err := readObservationLineage(ctx, queries, storagePK)
	if err != nil {
		return false, err
	}
	storedRecord := record
	if err := lineage.TranslateWriteObservation(&storedRecord); err != nil {
		return false, err
	}

	params, err := firstObservationParams(storagePK, path, claim.Generation, storedRecord)
	if err != nil {
		return false, err
	}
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

// existingObservationFromRow reads the settlement fields of a path row's
// current observation, with ObservedAt == nil when unobserved.
func existingObservationFromRow(row sqlcgen.GetRegisteredPathRow) (storage.ExistingObservation, error) {
	observedFrom, err := parseStoredTime(row.EvidenceStartedAt)
	if err != nil {
		return storage.ExistingObservation{}, fmt.Errorf("parse observation start time: %w", err)
	}
	observedAt, err := parseStoredTime(row.ObservedAt)
	if err != nil {
		return storage.ExistingObservation{}, fmt.Errorf("parse observation time: %w", err)
	}
	currentThrough, err := parseStoredTime(row.CurrentThrough)
	if err != nil {
		return storage.ExistingObservation{}, fmt.Errorf("parse observation current_through time: %w", err)
	}
	inventoryID, err := optionalInventoryIDAny(row.ObservationInventoryID)
	if err != nil {
		return storage.ExistingObservation{}, err
	}
	existing := storage.ExistingObservation{
		ObservedFrom:   observedFrom,
		ObservedAt:     observedAt,
		CurrentThrough: currentThrough,
		InventoryID:    inventoryID,
	}
	if kind, ok := nullableString(row.ObservedKind); ok {
		existing.Kind = observation.Kind(kind)
	}
	if coverage, ok := nullableString(row.ObservationCoverage); ok {
		existing.Coverage = observation.Coverage(coverage)
	}
	if source, ok := nullableString(row.ObservationSource); ok {
		existing.Source = storage.ObservationSource(source)
	}
	if existing.ObservedAt != nil {
		fromReport, err := fromReportFromDetails(row.ObservationDetails, existing.Coverage, kindHasSubtree(existing.Kind))
		if err != nil {
			return storage.ExistingObservation{}, err
		}
		existing.FromReport = fromReport
	}
	return existing, nil
}

func kindHasSubtree(kind observation.Kind) bool {
	return kind == observation.KindDirectory || kind == observation.KindPrefix || kind == observation.KindObjectAndPrefix
}

func fromReportFromDetails(raw any, cov observation.Coverage, hasSubtree bool) (bool, error) {
	var rawBytes []byte
	if text, ok := nullableString(raw); ok {
		rawBytes = []byte(text)
	} else if raw != nil {
		return false, errors.New("database contains invalid observation details")
	}
	details, err := storage.UnmarshalObservationDetails(rawBytes, cov, hasSubtree)
	if err != nil {
		return false, err
	}
	return details.FromReport, nil
}

// candidateInventoryID returns the inventory ID that record belongs to, if any.
func candidateInventoryID(record storage.ObservationRecord) *extid.Payload {
	if version, ok := record.FromVersion(); ok {
		id := version.InventoryID
		return &id
	}
	return record.InventoryID
}

// requireClaimedRegistration returns path's row, or storage.ErrRegistrationGone
// unless path still has the row found by the claim. SQLite assigns a new key
// on each insert, even when the registration timestamps tie.
func requireClaimedRegistration(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, claim storage.FirstObservationClaim) (sqlcgen.GetRegisteredPathRow, error) {
	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.GetRegisteredPathRow{}, storage.ErrRegistrationGone
	}
	if err != nil {
		return sqlcgen.GetRegisteredPathRow{}, classify(err)
	}
	if storage.RegistrationKey(row.PathPk) != claim.RegistrationKey {
		return sqlcgen.GetRegisteredPathRow{}, storage.ErrRegistrationGone
	}
	return row, nil
}

// requireClaimedHandle reports storage.ErrInventoryHandleChanged unless the
// attached inventory of resource id, as read in listingHome, is still the
// one claim selected against, or still none.
func requireClaimedHandle(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, storagePK int64, claim storage.FirstObservationClaim, listingHome string) error {
	row, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		if !claim.MatchesHandle(nil) {
			return storage.ErrInventoryHandleChanged
		}
		return nil
	}
	if err != nil {
		return classify(err)
	}
	if !claim.Attached {
		return storage.ErrInventoryHandleChanged
	}
	current, err := inventoryHandleRecord(ctx, queries, row, id, listingHome)
	if err != nil {
		return err
	}
	if !claim.MatchesHandle(&current) {
		return storage.ErrInventoryHandleChanged
	}
	return nil
}

// firstObservationParams is record's columns for one path.
func firstObservationParams(storagePK int64, path string, generation int64, record storage.ObservationRecord) (sqlcgen.PublishFirstObservationParams, error) {
	detailsBytes, err := storage.MarshalRecordObservationDetails(record)
	if err != nil {
		return sqlcgen.PublishFirstObservationParams{}, err
	}
	var details any
	if len(detailsBytes) > 0 {
		details = string(detailsBytes)
	}
	obsInvID, obsStamp := observationLineageColumns(record)

	params := sqlcgen.PublishFirstObservationParams{
		ObservedKind:                  string(record.Kind),
		ObservationCoverage:           string(record.Coverage),
		EvidenceStartedAt:             nullableObservedFrom(record.ObservedFrom),
		ObservedAt:                    formatTime(record.ObservedAt),
		CurrentThrough:                formatTime(record.CurrentThrough()),
		ObservationSource:             string(record.Source),
		ObservationInventoryID:        obsInvID,
		ObservationVersionStampSha256: obsStamp,
		ObservationDetails:            details,
		StoragePk:                     storagePK,
		Path:                          path,
		RefreshGeneration:             generation,
	}
	if record.Exact != nil {
		params.EntrySizeBytes = nullableInt64Value(record.Exact.SizeBytes)
		params.EntryAllocatedBytes = nullableInt64Value(record.Exact.AllocatedBytes)
		params.EntryModifiedAt = nullableFormattedTime(record.Exact.ModifiedAt)
	}
	if record.Stats != nil {
		params.SubtreeFileCount = record.Stats.Count
		params.SubtreeSizeBytes = nullableInt64Value(record.Stats.SizeBytes)
		params.SubtreeAllocatedBytes = nullableInt64Value(record.Stats.AllocatedBytes)
		params.SubtreeNewestModifiedAt = nullableFormattedTime(record.Stats.ModifiedAt)
	}
	return params, nil
}
