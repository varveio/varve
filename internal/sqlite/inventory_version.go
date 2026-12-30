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

// readObservationLineage returns the active observation lineage of storagePK,
// or an inactive zero value when the storage has no inventory handle in use.
func readObservationLineage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (storage.ObservationLineage, error) {
	row, err := queries.GetObservationLineage(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ObservationLineage{}, nil
	}
	if err != nil {
		return storage.ObservationLineage{}, classify(err)
	}
	id, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.ObservationLineage{}, err
	}
	if id == nil {
		return storage.ObservationLineage{}, nil
	}
	return storage.NewObservationLineage(*id, digestOf(row.ManifestSha256), digestOf(row.ObservationLineageSha256)), nil
}

// materializeObservationLineage writes the active handle's current
// manifest onto every path row still stamped with a carried lineage
// (lineage != manifest), inside the caller's write transaction, before
// that handle or lineage is replaced or detached. When no handle is
// active or lineage == manifest, it writes nothing.
func materializeObservationLineage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) error {
	lineage, err := readObservationLineage(ctx, queries, storagePK)
	if err != nil {
		return err
	}
	return materializeLineage(ctx, queries, storagePK, lineage)
}

// materializeLineage writes l.Manifest() onto every path row of storagePK
// naming l.InventoryID() at l.Lineage() when l needs materialization.
func materializeLineage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, l storage.ObservationLineage) error {
	if !l.NeedsMaterialize() {
		return nil
	}
	invID := l.InventoryID()
	err := queries.MaterializeObservationLineage(ctx, sqlcgen.MaterializeObservationLineageParams{
		ManifestSha256: storedDigest(l.Manifest()),
		StoragePk:      storagePK,
		InventoryID:    invID[:],
		LineageSha256:  storedDigest(l.Lineage()),
	})
	return classify(err)
}

// PublishInventoryVersion publishes a new version of the storage's
// inventory in use in one write transaction: it checks that the inventory
// in use is still update.Expected, on the inventory's row and on its
// handle, or refuses with storage.ErrInventoryVersionChanged; settles the
// read of the path refreshed and the registered paths under it
// (storage.PathRead.Settle) and each registered path above it
// (storage.InventoryVersionUpdate.SettleAncestors), all as from the
// inventory at the new manifest; carries every other figure of the
// replaced version to the new one in O(1) via inventory_handles's
// observation_lineage_sha256 (prepareObservationLineage); keeps the stored
// totals complete with those update counted (keepVersionFigures), or
// clears those the new version may have changed (clearReplacedRange), or
// every one, as update.FiguresAction decides;
// and sets the new manifest, coverage, with the unread entries that alone
// truncate it, and totals on the inventory and the new manifest, with its
// lineage and publication time, on its handle. A client's read publishes
// only while a client reads the storage (storage.PathRead.ClientRead).
// A refusal writes nothing. The result is the read's
// settlement, a live read's; the paths above it are not counted.
func (store *Store) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	if err := update.Check(id); err != nil {
		return storage.PathRefreshResult{}, err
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
	if read.ClientRead {
		if err := requireClientRead(ctx, queries, id); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}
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
		if err := requireInventoryVersion(ctx, queries, storagePK, update.Expected); err != nil {
			return storage.PathRefreshResult{}, err
		}
	}
	ancestorPublications, err := settleVersionAncestors(ctx, queries, storagePK, update)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := storage.CheckPublications(id.Type, settled.Publications); err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := storage.CheckPublications(id.Type, ancestorPublications); err != nil {
		return storage.PathRefreshResult{}, err
	}

	currentLineage, err := readObservationLineage(ctx, queries, storagePK)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	targetLineage, err := prepareObservationLineage(ctx, queries, id, storagePK, update, currentLineage, settled.Publications, ancestorPublications)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	writeLineage := storage.NewObservationLineage(update.Expected.InventoryID, update.ManifestSHA256, targetLineage)

	if err := writePathPublicationsWithLineage(ctx, queries, id.Type, storagePK, settled.Publications, writeLineage); err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := writePathPublicationsWithLineage(ctx, queries, id.Type, storagePK, ancestorPublications, writeLineage); err != nil {
		return storage.PathRefreshResult{}, err
	}
	before, err := readFiguresStamp(ctx, queries, storagePK)
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	switch update.FiguresAction(before) {
	case storage.VersionKeepsFigures:
		var kept bool
		if kept, err = keepVersionFigures(ctx, queries, storagePK, before, update); err == nil && !kept {
			err = clearReplacedRange(ctx, queries, storagePK, update)
		}
	case storage.VersionClearsReplacedRange:
		err = clearReplacedRange(ctx, queries, storagePK, update)
	default: // storage.VersionClearsAllFigures
		err = clearStorageFigures(ctx, queries, storagePK)
	}
	if err != nil {
		return storage.PathRefreshResult{}, err
	}
	if err := writeInventoryVersion(ctx, queries, storagePK, update, targetLineage); err != nil {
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

// requireInventoryVersion reports storage.ErrInventoryVersionChanged
// unless expected is the version in use (storage.FiguresStamp.InUse).
func requireInventoryVersion(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, expected storage.InventoryVersion) error {
	stamp, err := readFiguresStamp(ctx, queries, storagePK)
	if err != nil {
		return err
	}
	if !stamp.InUse(expected) {
		return storage.ErrInventoryVersionChanged
	}
	return nil
}

// settleVersionAncestors settles each registered path above the path
// update refreshes, as the transaction reads them.
func settleVersionAncestors(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) ([]storage.PathPublication, error) {
	var rows []storage.AncestorState
	for _, path := range storage.PathAndAbove(update.Read.StorageID, update.Read.Path)[1:] {
		row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, classify(err)
		}
		state, err := ancestorState(update.Read.StorageID, path, row)
		if err != nil {
			return nil, err
		}
		rows = append(rows, state)
	}

	return update.SettleAncestors(rows)
}

// ancestorState is a registered path's row as SettleAncestors reads it:
// the version its observation belongs to is FromVersion's.
func ancestorState(id extid.StorageID, path string, row sqlcgen.GetRegisteredPathRow) (storage.AncestorState, error) {
	record, err := pathRecordFromRow(id.Owner(), path, row)
	if err != nil {
		return storage.AncestorState{}, err
	}
	state := storage.AncestorState{Path: path}
	if obs := record.Observation; obs != nil {
		observedAt := obs.ObservedAt
		currentThrough := obs.CurrentThrough()
		state.ObservedFrom = obs.ObservedFrom
		state.ObservedAt = &observedAt
		state.CurrentThrough = &currentThrough
		state.FromReport = obs.FromReport
		state.Kind = obs.Kind
		state.Coverage = obs.Coverage
		state.Source = obs.Source
		if version, ok := obs.FromVersion(); ok {
			state.Version = &version
		}
	}
	return state, nil
}

// prepareObservationLineage determines the observation_lineage_sha256 that
// inventory_handles will hold after publishing update, and keeps the
// invariant of a saved figure's version: a figure that names the current
// version of the inventory in use equals what a read of that version gives.
//
// When update does not keep other paths (KeepsOthers == false) or replaces
// the root (no path is outside ReplacedPath), any carried lineage
// (current.lineage != current.manifest) is materialized to current.manifest
// before the handle's lineage advances to update.ManifestSHA256, so rows
// written at current.manifest keep naming current.manifest rather than
// reverting to the older lineage stamp. When current.lineage == current.manifest,
// zero untouched rows are written (O(1)).
//
// When update keeps other paths (KeepsOthers == true) and replaces a
// non-root path:
//   - In the common case where no un-updated path at, under, or above
//     ReplacedPath still holds the active lineage stamp, the handle keeps
//     its current observation_lineage_sha256 and zero untouched path rows
//     are written (O(1)).
//   - If some un-updated paths around ReplacedPath still hold the active
//     lineage stamp and the lineage stamp already differs from the replaced
//     manifest (hop 2+), only those O(k) un-updated rows are pinned to the
//     replaced manifest so they stay at Expected while untouched paths
//     outside ReplacedPath advance in O(1).
//   - Only on the first carrying hop of a lineage (when the lineage stamp
//     still equals the replaced manifest) with an un-updated path around
//     ReplacedPath, unaffected rows outside ReplacedPath are rebased to
//     update.ManifestSHA256 and the handle's lineage advances to it so the
//     un-updated rows keep naming the replaced manifest verbatim.
func prepareObservationLineage(
	ctx context.Context,
	queries *sqlcgen.Queries,
	id extid.StorageID,
	storagePK int64,
	update storage.InventoryVersionUpdate,
	current storage.ObservationLineage,
	readPubs []storage.PathPublication,
	ancestorPubs []storage.PathPublication,
) (string, error) {
	if action, target := storage.PlanLineageUpdate(current, update, 0); action == storage.LineageMaterialize {
		if err := materializeLineage(ctx, queries, storagePK, current); err != nil {
			return "", err
		}
		return target, nil
	}

	written := make(map[string]bool, len(readPubs)+len(ancestorPubs))
	for _, pub := range readPubs {
		written[pub.Path] = true
	}
	for _, pub := range ancestorPubs {
		written[pub.Path] = true
	}

	replaced := update.ReplacedPath()
	unupdated, err := unupdatedAroundReplaced(ctx, queries, id, storagePK, update.Expected.InventoryID, current.Lineage(), replaced, written)
	if err != nil {
		return "", err
	}
	action, target := storage.PlanLineageUpdate(current, update, len(unupdated))
	switch action {
	case storage.LineageCarry:
		return target, nil
	case storage.LineagePinUnupdated:
		if err := queries.PinPathFiguresToVersion(ctx, sqlcgen.PinPathFiguresToVersionParams{
			ManifestSha256: storedDigest(update.Expected.ManifestSHA256),
			StoragePk:      storagePK,
			PathsJson:      jsonArgument(unupdated),
			InventoryID:    update.Expected.InventoryID[:],
			LineageSha256:  storedDigest(current.Lineage()),
		}); err != nil {
			return "", classify(err)
		}
		return target, nil
	case storage.LineageRebaseOutside:
		if err := queries.RebasePathFiguresOutsideReplaced(ctx, sqlcgen.RebasePathFiguresOutsideReplacedParams{
			ManifestSha256:         storedDigest(update.ManifestSHA256),
			StoragePk:              storagePK,
			InventoryID:            update.Expected.InventoryID[:],
			ExpectedManifestSha256: storedDigest(update.Expected.ManifestSHA256),
			ReplacedPath:           replaced,
			ResourceKind:           resourceKind(id),
		}); err != nil {
			return "", classify(err)
		}
		return target, nil
	default: // storage.LineageMaterialize
		if err := materializeLineage(ctx, queries, storagePK, current); err != nil {
			return "", err
		}
		return target, nil
	}
}

// unupdatedAroundReplaced lists registered paths at, under, or above
// replaced that belong to inventoryID at lineage and are not in written.
// Every lookup uses the (storage_pk, path) unique index.
func unupdatedAroundReplaced(
	ctx context.Context,
	queries *sqlcgen.Queries,
	id extid.StorageID,
	storagePK int64,
	inventoryID extid.Payload,
	lineage string,
	replaced string,
	written map[string]bool,
) ([]string, error) {
	// Point lookups for replaced itself and every ancestor above it.
	exact := storage.PathAndAbove(id, replaced)
	atAndAbove, err := queries.ListVersionedPathsIn(ctx, sqlcgen.ListVersionedPathsInParams{
		StoragePk:     storagePK,
		PathsJson:     jsonArgument(exact),
		InventoryID:   inventoryID[:],
		LineageSha256: storedDigest(lineage),
	})
	if err != nil {
		return nil, classify(err)
	}

	var unupdated []string
	seen := make(map[string]bool, len(atAndAbove))
	add := func(paths []string) {
		for _, path := range paths {
			if written[path] || seen[path] {
				continue
			}
			seen[path] = true
			unupdated = append(unupdated, path)
		}
	}
	add(atAndAbove)

	// Indexed range scan strictly under replaced.
	if under := storage.PrefixUnder(id.Type, replaced); under != nil {
		lower, upper := prefixRange(*under)
		underPaths, err := queries.ListVersionedPathsInRange(ctx, sqlcgen.ListVersionedPathsInRangeParams{
			StoragePk:     storagePK,
			LowerPath:     lower,
			UpperPath:     upper,
			InventoryID:   inventoryID[:],
			LineageSha256: storedDigest(lineage),
		})
		if err != nil {
			return nil, classify(err)
		}
		add(underPaths)
	}
	return unupdated, nil
}

// writeInventoryVersion sets update's manifest, coverage, unread entries
// and totals on the inventory and its manifest, with its observation
// lineage and when that manifest was published, on the storage's handle,
// which reads the unread entries from the inventory.
func writeInventoryVersion(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate, lineage string) error {
	totals := update.Totals
	err := queries.SetInventoryVersion(ctx, sqlcgen.SetInventoryVersionParams{
		ManifestSha256:    storedDigest(update.ManifestSHA256),
		Coverage:          nullString(string(update.Coverage)),
		UnreadEntriesOnly: nullInt64(update.UnreadEntriesOnly),
		ObjectCount:       nullInt64(totals.ObjectCount),
		TotalBytes:        nullInt64(totals.TotalBytes),
		AllocatedBytes:    nullInt64(totals.AllocatedBytes),
		UnsizedFiles:      totals.UnsizedFiles,
		UnmeasuredEntries: totals.UnmeasuredEntries,
		StoragePk:         storagePK,
		InventoryID:       update.Expected.InventoryID[:],
	})
	if err != nil {
		return classify(err)
	}

	err = queries.SetInventoryHandleVersion(ctx, sqlcgen.SetInventoryHandleVersionParams{
		ManifestSha256:           storedDigest(update.ManifestSHA256),
		ObservationLineageSha256: storedDigest(lineage),
		PublishedAt:              storedTime(update.PublishedAt),
		StoragePk:                storagePK,
	})
	return classify(err)
}
