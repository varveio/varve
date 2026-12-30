// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// InventoryInUse reads the inventory a storage has in use
// (storage_resources.inventory_id) with what a refresh from it needs: its
// listing's times and coverage, and the handle of its listing, all in one
// read snapshot. It reports false when none is in use.
func (store *Store) InventoryInUse(ctx context.Context, id extid.StorageID) (storage.InventoryInUse, bool, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.InventoryInUse{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryInUse{}, false, err
	}
	row, err := queries.GetRefreshInventory(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryInUse{}, false, nil
	}
	if err != nil {
		return storage.InventoryInUse{}, false, classify(err)
	}
	inUse, err := refreshInventory(row)
	if err != nil {
		return storage.InventoryInUse{}, false, err
	}

	handle, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return inUse, true, nil
	}
	if err != nil {
		return storage.InventoryInUse{}, false, classify(err)
	}
	record, err := inventoryHandleRecord(ctx, queries, handle, id, store.listingHome)
	if err != nil {
		return storage.InventoryInUse{}, false, err
	}
	inUse.Handle = &record
	return inUse, true, nil
}

func refreshInventory(row sqlcgen.GetRefreshInventoryRow) (storage.InventoryInUse, error) {
	if len(row.InventoryID) != len(extid.Payload{}) {
		return storage.InventoryInUse{}, errors.New("stored inventory ID has the wrong length")
	}

	inUse := storage.InventoryInUse{
		ID:         extid.Payload(row.InventoryID),
		Completed:  row.Status == "completed",
		Truncated:  !row.Coverage.Valid || row.Coverage.String != "full",
		FromReport: row.ReportFormat.Valid,
		Totals: storage.InventoryTotals{
			ObjectCount:    int64Pointer(row.ObjectCount),
			TotalBytes:     int64Pointer(row.TotalBytes),
			AllocatedBytes: int64Pointer(row.AllocatedBytes),
			LeftOut:        storage.LeftOut{UnsizedFiles: row.UnsizedFiles, UnmeasuredEntries: row.UnmeasuredEntries},
		},
	}
	var err error
	if inUse.ListingStartedAt, err = parseStoredTime(nullStringValue(row.ObservedFrom)); err != nil {
		return storage.InventoryInUse{}, fmt.Errorf("parse listing start: %w", err)
	}
	if inUse.ListingFinishedAt, err = parseStoredTime(nullStringValue(row.ObservedThrough)); err != nil {
		return storage.InventoryInUse{}, fmt.Errorf("parse listing end: %w", err)
	}
	return inUse, nil
}

// nullStringValue is a nullable text column as parseStoredTime reads it.
func nullStringValue(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

// RegisteredPathsUnder lists the path and every registered path it is
// above, in byte order, each with the clocks and the observation's
// coverage its row holds now.
func (store *Store) RegisteredPathsUnder(ctx context.Context, id extid.StorageID, path string) ([]storage.RegisteredPathState, error) {
	return registeredPathsUnder(ctx, sqlcgen.New(store.db), id, path)
}

func registeredPathsUnder(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, path string) ([]storage.RegisteredPathState, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}

	rows, err := queries.ListRefreshTargetPaths(ctx, sqlcgen.ListRefreshTargetPathsParams{
		StoragePk:    storagePK,
		Path:         path,
		ResourceKind: resourceKind(id),
	})
	if err != nil {
		return nil, classify(err)
	}

	states := make([]storage.RegisteredPathState, 0, len(rows))
	for _, row := range rows {
		state, err := refreshTargetTimes(row)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

// PublishPathRefresh settles read against the path and the registered paths
// under it as their rows are inside one write transaction, and writes every
// observation the settlement gives, or none when it refuses. A read from the
// inventory in use publishes only while that inventory, at the manifest it
// read, is still in use, and is otherwise storage.ErrInventoryVersionChanged.
// A client's read publishes only while a client reads the storage
// (storage.PathRead.ClientRead). Each write moves the row's refresh
// generation, so a refresh allocated before it cannot publish over it.
func (store *Store) PublishPathRefresh(ctx context.Context, id extid.StorageID, read storage.PathRead) (storage.PathRefreshResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	if read.ClientRead {
		if err := requireClientLiveRead(ctx, queries, id); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}
	if version, fromInventory := read.Version(); fromInventory {
		storagePK, err := getStoragePK(ctx, queries, id)
		if err != nil {
			return storage.PathRefreshResult{}, err
		}
		if err := requireInventoryVersion(ctx, queries, storagePK, version); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}

	result, err := writePathRefresh(ctx, queries, id, read)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	return result, nil
}

// writePathRefresh settles read against read.Path and the registered paths
// under it as the caller's transaction sees them, and writes what the
// settlement gives through queries. It is the publication of any read,
// and the one that putting an inventory in use makes inside its own
// transaction, with the read storage.Refresher.ReadInventory gives for
// the root.
func writePathRefresh(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, read storage.PathRead) (storage.PathRefreshResult, error) {
	return writePathRead(ctx, queries, id, read, true)
}

func writePathRead(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, read storage.PathRead, requireAnchor bool) (storage.PathRefreshResult, error) {
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	settled, err := settlePathRead(ctx, queries, id, read, requireAnchor)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	return settled.Result, writePathPublications(ctx, queries, id.Type, storagePK, settled.Publications)
}

func settlePathRead(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, read storage.PathRead, requireAnchor bool) (storage.SettledRead, error) {
	rows, err := registeredPathsUnder(ctx, queries, id, read.Path)
	if err != nil {
		return storage.SettledRead{}, err
	}
	if requireAnchor {
		return read.SettleRegistered(rows)
	}
	return read.Settle(rows)
}

// writePathPublications writes each of publications to a path of the
// storage storagePK names, of type resource, through queries, mapping any
// stamp naming the current version of the storage's inventory in use to
// its active observation lineage stamp. A publication of a kind the
// storage cannot hold refuses them all with storage.ErrObservationKindInvalid
// before any is written.
func writePathPublications(ctx context.Context, queries *sqlcgen.Queries, resource extid.Type, storagePK int64, publications []storage.PathPublication) error {
	lineage, err := readObservationLineage(ctx, queries, storagePK)
	if err != nil {
		return err
	}
	return writePathPublicationsWithLineage(ctx, queries, resource, storagePK, publications, lineage)
}

// writePathPublicationsWithLineage writes publications under lineage,
// validating and translating every publication before writing any row.
func writePathPublicationsWithLineage(ctx context.Context, queries *sqlcgen.Queries, resource extid.Type, storagePK int64, publications []storage.PathPublication, lineage storage.ObservationLineage) error {
	if err := storage.CheckPublications(resource, publications); err != nil {
		return err
	}

	params := make([]sqlcgen.PublishPathObservationParams, len(publications))
	for index, publication := range publications {
		if err := lineage.TranslateWriteObservation(&publication.Record); err != nil {
			return err
		}
		var err error
		params[index], err = pathObservationParams(storagePK, publication)
		if err != nil {
			return err
		}
	}

	for _, param := range params {
		if err := queries.PublishPathObservation(ctx, param); err != nil {
			return classify(err)
		}
	}
	return nil
}

// observationLineageColumns returns the unified (observation_inventory_id,
// observation_version_stamp_sha256) column values for record according to its
// source.
func observationLineageColumns(record storage.ObservationRecord) (inventoryID, stamp any) {
	if record.Source == storage.ObservationSourceInventory {
		if record.InventoryID != nil {
			inventoryID = record.InventoryID[:]
		}
		return inventoryID, nullableText(record.Run)
	}
	return versionColumns(record.WrittenInto)
}

// versionColumns are the columns of the inventory version an observation
// was written into, both null for none.
func versionColumns(version *storage.InventoryVersion) (inventoryID, manifest any) {
	if version == nil {
		return nil, nil
	}
	return version.InventoryID[:], version.ManifestSHA256
}

// pathObservationParams is one publication's columns.
func pathObservationParams(storagePK int64, publication storage.PathPublication) (sqlcgen.PublishPathObservationParams, error) {
	record := publication.Record
	detailsBytes, err := storage.MarshalRecordObservationDetails(record)
	if err != nil {
		return sqlcgen.PublishPathObservationParams{}, err
	}
	var details any
	if len(detailsBytes) > 0 {
		details = string(detailsBytes)
	}
	obsInvID, obsStamp := observationLineageColumns(record)

	params := sqlcgen.PublishPathObservationParams{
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
		Path:                          publication.Path,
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
