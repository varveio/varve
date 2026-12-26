// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// observationLineage maps between the logical manifest of a storage's
// inventory in use and the stored observation stamp
// (inventory_handles.observation_lineage_sha256) written on paths rows
// that belong to that version.
type observationLineage struct {
	inventoryID extid.Payload
	manifest    string
	lineage     string
	active      bool
}

// readObservationLineage returns the active observation lineage of storagePK,
// or an inactive zero value when the storage has no inventory handle in use.
func readObservationLineage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (observationLineage, error) {
	row, err := queries.GetObservationLineage(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return observationLineage{}, nil
	}
	if err != nil {
		return observationLineage{}, classify(err)
	}
	id, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return observationLineage{}, err
	}
	if id == nil {
		return observationLineage{}, nil
	}
	return observationLineage{
		inventoryID: *id,
		manifest:    row.ManifestSha256,
		lineage:     row.ObservationLineageSha256,
		active:      true,
	}, nil
}

// readStamp translates a stored observation stamp of inventoryID back to
// the handle's current manifest when it names the active lineage.
func (l observationLineage) readStamp(inventoryID extid.Payload, stored string) string {
	if l.active && inventoryID == l.inventoryID && stored == l.lineage {
		return l.manifest
	}
	return stored
}

// translateObservation translates any stored lineage stamp on obs to the
// handle's current manifest.
func (l observationLineage) translateObservation(obs *storage.ObservationRecord) {
	if obs == nil || !l.active {
		return
	}
	if obs.Source == storage.ObservationSourceInventory && obs.InventoryID != nil && obs.Run != "" {
		obs.Run = l.readStamp(*obs.InventoryID, obs.Run)
	}
	if obs.WrittenInto != nil {
		obs.WrittenInto.ManifestSHA256 = l.readStamp(obs.WrittenInto.InventoryID, obs.WrittenInto.ManifestSHA256)
	}
}

// writeStamp maps a logical manifest stamp being written for inventoryID
// to the stored stamp for paths. A write naming the current version of the
// inventory in use stores the active lineage stamp so future carrying
// versions advance it in O(1). A write naming a replaced version that
// collides with the active lineage stamp is refused with
// storage.ErrInventoryVersionChanged so a late writer cannot spoof the
// current version.
func (l observationLineage) writeStamp(inventoryID extid.Payload, manifest string) (string, error) {
	if !l.active || inventoryID != l.inventoryID {
		return manifest, nil
	}
	if manifest == l.manifest {
		return l.lineage, nil
	}
	if manifest == l.lineage {
		return "", storage.ErrInventoryVersionChanged
	}
	return manifest, nil
}

// translateWriteObservation returns a copy of record whose version stamp
// is translated for storage under l.
func translateWriteObservation(record storage.ObservationRecord, l observationLineage) (storage.ObservationRecord, error) {
	if !l.active {
		return record, nil
	}
	if record.Source == storage.ObservationSourceInventory && record.InventoryID != nil && record.Run != "" {
		stamp, err := l.writeStamp(*record.InventoryID, record.Run)
		if err != nil {
			return storage.ObservationRecord{}, err
		}
		record.Run = stamp
	}
	if record.WrittenInto != nil {
		stamp, err := l.writeStamp(record.WrittenInto.InventoryID, record.WrittenInto.ManifestSHA256)
		if err != nil {
			return storage.ObservationRecord{}, err
		}
		written := *record.WrittenInto
		written.ManifestSHA256 = stamp
		record.WrittenInto = &written
	}
	return record, nil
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

// materializeLineage writes l.manifest onto every path row of storagePK
// naming l.inventoryID at l.lineage when l is active and l.lineage differs
// from l.manifest.
func materializeLineage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, l observationLineage) error {
	if !l.active || l.lineage == l.manifest {
		return nil
	}
	err := queries.MaterializeObservationLineage(ctx, sqlcgen.MaterializeObservationLineageParams{
		ManifestSha256: l.manifest,
		StoragePk:      storagePK,
		InventoryID:    l.inventoryID[:],
		LineageSha256:  l.lineage,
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
	writeLineage := observationLineage{
		inventoryID: update.Expected.InventoryID,
		manifest:    update.ManifestSHA256,
		lineage:     targetLineage,
		active:      true,
	}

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
	if observation := record.Observation; observation != nil {
		observedAt := observation.ObservedAt
		state.ObservedFrom = observation.ObservedFrom
		state.ObservedAt = &observedAt
		state.FromReport = observation.FromReport
		state.Kind = observation.Kind
		state.Coverage = observation.Coverage
		state.Source = observation.Source
		if version, ok := observation.FromVersion(); ok {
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
	current observationLineage,
	readPubs []storage.PathPublication,
	ancestorPubs []storage.PathPublication,
) (string, error) {
	replaced := update.ReplacedPath()
	if !update.KeepsOthers || replaced == "" || !current.active {
		if err := materializeLineage(ctx, queries, storagePK, current); err != nil {
			return "", err
		}
		return update.ManifestSHA256, nil
	}

	written := make(map[string]bool, len(readPubs)+len(ancestorPubs))
	for _, pub := range readPubs {
		written[pub.Path] = true
	}
	for _, pub := range ancestorPubs {
		written[pub.Path] = true
	}

	unupdated, err := unupdatedAroundReplaced(ctx, queries, id, storagePK, update.Expected.InventoryID, current.lineage, replaced, written)
	if err != nil {
		return "", err
	}
	if len(unupdated) == 0 {
		return current.lineage, nil
	}
	if current.lineage != update.Expected.ManifestSHA256 {
		if err := queries.PinPathFiguresToVersion(ctx, sqlcgen.PinPathFiguresToVersionParams{
			ManifestSha256: update.Expected.ManifestSHA256,
			StoragePk:      storagePK,
			PathsJson:      jsonArgument(unupdated),
			InventoryID:    update.Expected.InventoryID[:],
			LineageSha256:  current.lineage,
		}); err != nil {
			return "", classify(err)
		}
		return current.lineage, nil
	}

	if err := queries.RebasePathFiguresOutsideReplaced(ctx, sqlcgen.RebasePathFiguresOutsideReplacedParams{
		ManifestSha256:         update.ManifestSHA256,
		StoragePk:              storagePK,
		InventoryID:            update.Expected.InventoryID[:],
		ExpectedManifestSha256: update.Expected.ManifestSHA256,
		ReplacedPath:           replaced,
		ResourceKind:           resourceKind(id),
	}); err != nil {
		return "", classify(err)
	}
	return update.ManifestSHA256, nil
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
		LineageSha256: lineage,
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
	var lower, upper string
	switch id.Type {
	case extid.Filesystem:
		lower = replaced + "/"
		upper = replaced + "0"
	case extid.Bucket:
		if strings.HasSuffix(replaced, "/") {
			lower, upper = prefixRange(replaced)
		}
	}
	if lower != "" {
		under, err := queries.ListVersionedPathsInRange(ctx, sqlcgen.ListVersionedPathsInRangeParams{
			StoragePk:     storagePK,
			LowerPath:     lower,
			UpperPath:     upper,
			InventoryID:   inventoryID[:],
			LineageSha256: lineage,
		})
		if err != nil {
			return nil, classify(err)
		}
		add(under)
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
		ManifestSha256:           update.ManifestSHA256,
		ObservationLineageSha256: nullString(lineage),
		PublishedAt:              formatTime(update.PublishedAt),
		StoragePk:                storagePK,
	})
	return classify(err)
}
