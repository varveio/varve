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

// PublishInventoryVersion publishes a new version of the storage's
// inventory in use in one write transaction: it checks that the inventory
// in use is still update.Expected, on the inventory's row and on its
// handle, or refuses with storage.ErrInventoryVersionChanged; settles the
// read of the path refreshed and the registered paths under it
// (storage.PathRead.Settle) and each registered path above it
// (storage.InventoryVersionUpdate.SettleAncestors), all as from the
// inventory at the new manifest; carries every other figure of the
// replaced version to the new one (carryFiguresForward); keeps the stored
// figures complete with those update counted (keepVersionFigures), or
// clears those the new version may have changed (clearVersionFigures);
// and sets the new manifest, coverage, with the unread entries that alone
// truncate it, and totals on the inventory and the new manifest, with its
// publication time, on its handle. A refusal writes nothing. The result is the read's
// settlement, a live read's; the paths above it are not counted.
func (store *Store) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	if update.Read.StorageID != id {
		return storage.PathRefreshResult{}, errors.New("inventory version: the read is of another storage")
	}
	if update.PublishedAt.IsZero() {
		return storage.PathRefreshResult{}, errors.New("inventory version: the manifest has no publication time")
	}
	if update.Coverage != storage.InventoryCoverageFull && update.Coverage != storage.InventoryCoverageTruncated {
		return storage.PathRefreshResult{}, errors.New("inventory version: the inventory's coverage is not stated")
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	read := update.VersionRead()
	if !read.UnregisteredTarget {
		if err := requireInventoryVersion(ctx, queries, storagePK, update.Expected); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}
	settled, err := settlePathRead(ctx, queries, id, read, !read.UnregisteredTarget)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	if read.UnregisteredTarget {
		err := requireInventoryVersion(ctx, queries, storagePK, update.Expected)
		if errors.Is(err, storage.ErrInventoryVersionChanged) {
			return storage.PathRefreshResult{}, versionConflict(ctx, queries, storagePK, id, update.Expected.InventoryID)
		}
		if err != nil {
			return storage.PathRefreshResult{}, err
		}
	}

	if err := writePathPublications(ctx, queries, storagePK, settled.Publications); err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := writeVersionAncestors(ctx, queries, storagePK, update); err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := carryFiguresForward(ctx, queries, storagePK, update); err != nil {
		return storage.PathRefreshResult{}, err
	}
	before, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	kept, err := keepVersionFigures(ctx, queries, storagePK, before, update)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	if !kept {
		if err := clearVersionFigures(ctx, queries, storagePK, update); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}
	if err := writeInventoryVersion(ctx, queries, storagePK, update); err != nil {
		return storage.PathRefreshResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.PathRefreshResult{}, classify(err)
	}
	result := settled.Result
	if read.UnregisteredTarget {
		result.Subtree = update.Subtree
	}
	result.Source = storage.EntrySourceLive
	result.InventoryID = &update.Expected.InventoryID
	return result, nil
}

// versionConflict reads the ID for the conflict from the publication snapshot.
func versionConflict(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, id extid.StorageID, expected extid.Payload) error {
	current, err := storageSelection(ctx, queries, storagePK)
	if err != nil {
		return err
	}
	return storage.InventoryConflict(id, expected, current)
}

// requireInventoryVersion reports storage.ErrInventoryVersionChanged
// unless the storage's inventory in use is expected's inventory and both
// its row and its handle name expected's manifest.
func requireInventoryVersion(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, expected storage.InventoryVersion) error {
	row, err := queries.GetInventoryVersionInUse(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrInventoryVersionChanged
	}
	if err != nil {
		return classify(err)
	}

	sameInventory := string(row.ID) == string(expected.InventoryID[:])
	sameManifest := row.ManifestSha256.Valid && row.ManifestSha256.String == expected.ManifestSHA256 && row.HandleManifestSha256 == expected.ManifestSHA256
	if !sameInventory || !sameManifest {
		return storage.ErrInventoryVersionChanged
	}
	return nil
}

// writeVersionAncestors settles and writes each registered path above the
// path update refreshes, as the transaction reads them.
func writeVersionAncestors(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) error {
	var rows []storage.AncestorState
	for _, path := range storage.PathAndAbove(update.Read.StorageID, update.Read.Path)[1:] {
		row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return classify(err)
		}
		state, err := ancestorState(update.Read.StorageID, path, row)
		if err != nil {
			return err
		}
		rows = append(rows, state)
	}

	publications, err := update.SettleAncestors(rows)
	if err != nil {
		return err
	}
	for _, publication := range publications {
		if err := queries.PublishPathObservation(ctx, pathObservationParams(storagePK, publication)); err != nil {
			return classify(err)
		}
	}
	return nil
}

// ancestorState is a registered path's row as SettleAncestors reads it:
// the version its observation belongs to is FromVersion's.
func ancestorState(id extid.StorageID, path string, row sqlcgen.GetRegisteredPathRow) (storage.AncestorState, error) {
	record, err := pathRecordFromRow(id.Owner(), path, row)
	if err != nil {
		return storage.AncestorState{}, err
	}
	state := storage.AncestorState{Path: path}
	if observation := record.Observation; observation != nil {
		observedAt := observation.ObservedAt
		state.ObservedAt = &observedAt
		if version, ok := observation.FromVersion(); ok {
			state.Version = &version
		}
	}
	return state, nil
}

// carryFiguresForward keeps the invariant of a saved figure's version: a
// figure that names the current version of the inventory in use equals
// what a read of that version gives. (One figure differs in its coverage
// alone: a live figure written into a listing that does not place the
// entries it could not read is full where a reader of the listing
// truncates every path, and no other figure is settled from it.)
//
// The new version differs from the replaced one only in the keys at or
// under update.ReplacedPath and in the rows of the directories above it,
// so a registered path that is neither at, under nor above that path
// reads the same rows in both, and its figure, when it names the replaced
// version, is the new version's too. The one statement names the new
// version on each such row of the storage, whether the figure was read
// from the inventory (its run) or is a live figure a refresh wrote into it
// (its version), and changes nothing else of the row. A path at, under or
// above the replaced path is never carried: it is settled or measured
// again, or keeps the version it names. Nothing is carried to a version
// that does not read other paths as the replaced one did
// (update.KeepsOthers).
func carryFiguresForward(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) error {
	if !update.KeepsOthers {
		return nil
	}

	err := queries.CarryPathFiguresToVersion(ctx, sqlcgen.CarryPathFiguresToVersionParams{
		ManifestSha256:         update.ManifestSHA256,
		StoragePk:              storagePK,
		InventoryID:            update.Expected.InventoryID[:],
		ExpectedManifestSha256: update.Expected.ManifestSHA256,
		ReplacedPath:           update.ReplacedPath(),
		ResourceKind:           resourceKind(update.Read.StorageID),
	})
	return classify(err)
}

// writeInventoryVersion sets update's manifest, coverage, unread entries
// and totals on the inventory and its manifest, with when that manifest was
// published, on the storage's handle, which reads the unread entries from
// the inventory.
func writeInventoryVersion(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) error {
	totals := update.Totals
	err := queries.SetInventoryVersion(ctx, sqlcgen.SetInventoryVersionParams{
		ManifestSha256:    sql.NullString{String: update.ManifestSHA256, Valid: true},
		Coverage:          nullString(string(update.Coverage)),
		UnreadEntriesOnly: nullInt64(update.UnreadEntriesOnly),
		ObjectCount:       nullInt64(totals.ObjectCount),
		TotalBytes:        nullInt64(totals.TotalBytes),
		AllocatedBytes:    nullInt64(totals.AllocatedBytes),
		DatasetBytes:      nullInt64(totals.DatasetBytes),
		UnsizedFiles:      totals.UnsizedFiles,
		UnmeasuredEntries: totals.UnmeasuredEntries,
		StoragePk:         storagePK,
		ID:                update.Expected.InventoryID[:],
	})
	if err != nil {
		return classify(err)
	}

	err = queries.SetInventoryHandleVersion(ctx, sqlcgen.SetInventoryHandleVersionParams{
		ManifestSha256: update.ManifestSHA256,
		PublishedAt:    formatTime(update.PublishedAt),
		StoragePk:      storagePK,
	})
	return classify(err)
}
