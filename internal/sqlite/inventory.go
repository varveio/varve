// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// InventoryAttachmentBinding returns the Filesystem or Bucket binding an
// attached inventory must describe. It allocates no refresh generation, so
// attachment never supersedes an in-flight refresh. A Filesystem on another
// machine binds by the locator recorded for it there: its inventory is
// browsed, never its tree.
func (store *Store) InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (storage.RefreshBinding, error) {
	binding, err := inventoryRefreshTarget(ctx, sqlcgen.New(store.db), id)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.RefreshBinding{}, storage.ErrStorageNotFound
	}
	if err != nil {
		return storage.RefreshBinding{}, classify(err)
	}
	return binding, nil
}

// InventoryListingBinding returns the binding a listing made by this server
// reads. It is InventoryAttachmentBinding's, except that a Filesystem on
// another machine fails with *storage.OtherMachineError: its tree is not on
// this machine; and a Bucket with a setting this binary does not know fails
// with storage.ProviderNotListable: a listing asks its provider.
func (store *Store) InventoryListingBinding(ctx context.Context, id extid.StorageID) (storage.RefreshBinding, error) {
	binding, err := refreshTarget(ctx, sqlcgen.New(store.db), id, true)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.RefreshBinding{}, storage.ErrStorageNotFound
	}
	var otherMachine *storage.OtherMachineError
	if errors.As(err, &otherMachine) {
		return storage.RefreshBinding{}, err
	}
	if err != nil {
		return storage.RefreshBinding{}, classify(err)
	}
	return binding, nil
}

// SetListingHome makes the store read a managed listing in use in home,
// the folder its stored location is relative to. The record names no
// home, so a home moved or restored to another folder reads its own
// listings. Call it before any other use of the store.
func (store *Store) SetListingHome(home string) {
	store.listingHome = home
}

// writeInventoryHandle replaces the handle of the resource storagePK
// names, inside the caller's transaction, clearing the stored totals
// counted from the one it replaces. What the handle read from the listing,
// its publication time and space, is written on the inventory; the rest
// the inventory's row already holds. The schema refuses an inventory that is
// not of the storage or is at another manifest.
func writeInventoryHandle(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, handle storage.InventoryHandleRecord) error {
	published := sqlcgen.SetInventoryPublicationParams{
		PublishedAt:    sql.NullInt64{Int64: storedTime(handle.PublishedAt), Valid: true},
		StoragePk:      storagePK,
		InventoryID:    inventoryIDBytes(handle.InventoryID),
		ManifestSha256: storedDigest(handle.ManifestSHA256),
	}
	if space := handle.Space; space != nil {
		published.FilesystemTotalBytes = sql.NullInt64{Int64: space.TotalBytes, Valid: true}
		published.FilesystemFreeBytes = sql.NullInt64{Int64: space.FreeBytes, Valid: true}
		published.FilesystemAvailableBytes = sql.NullInt64{Int64: space.AvailableBytes, Valid: true}
		published.FilesystemMeasuredAt = sql.NullInt64{Int64: storedTime(space.MeasuredAt), Valid: true}
	}
	if err := materializeObservationLineage(ctx, queries, storagePK); err != nil {
		return err
	}
	if err := queries.SetInventoryPublication(ctx, published); err != nil {
		return classify(err)
	}
	err := queries.UpsertInventorySelection(ctx, sqlcgen.UpsertInventorySelectionParams{
		StoragePk:      storagePK,
		InventoryID:    published.InventoryID,
		ManifestSha256: published.ManifestSha256,
		PutInUseAt:     storedTime(handle.AttachedAt),
	})
	if err != nil {
		return classify(err)
	}
	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return err
	}
	return nil
}

// GetInventoryHandle returns the resource's inventory handle and whether one
// exists, reading handle and inventory columns in one read-only snapshot.
func (store *Store) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.InventoryHandleRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, false, err
	}

	row, err := queries.GetInventorySelection(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryHandleRecord{}, false, nil
	}
	if err != nil {
		return storage.InventoryHandleRecord{}, false, classify(err)
	}

	record, err := inventoryHandleRecord(ctx, queries, row, id, store.listingHome)
	if err != nil {
		return storage.InventoryHandleRecord{}, false, err
	}
	return record, true, nil
}

// inventoryHandleRecord is the handle row holds for resource storageID,
// with the location of a listing in the home read in listingHome
// (handleLocation).
func inventoryHandleRecord(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.GetInventorySelectionRow, storageID extid.StorageID, listingHome string) (storage.InventoryHandleRecord, error) {
	id, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	location, err := handleLocation(row, storageID, id, listingHome)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}

	published := nullTimeOf(row.PublishedAt)
	if published == nil {
		return storage.InventoryHandleRecord{}, errors.New("database contains an inventory in use without a publication time")
	}
	space, err := inventorySpace(row)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	managed := row.Managed != 0
	received := row.Received != 0
	var scope string
	var volumeID *storage.VolumeID
	if id != nil && (!managed || storageID.Type == extid.Filesystem) {
		inventory, err := queries.GetInventoryByID(ctx, id[:])
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return storage.InventoryHandleRecord{}, classify(err)
		}
		if !managed {
			scope = inventory.Inventory.ScopePrefix.String
		}
		volumeID = volumeIDFromColumns(inventory.Inventory.VolumeIDKind, inventory.Inventory.VolumeIDValue)
	}

	return storage.InventoryHandleRecord{
		VolumeID:              volumeID,
		InventoryID:           id,
		ScopePrefix:           scope,
		Location:              location,
		PublishedAt:           *published,
		ManifestSHA256:        digestOf(row.ManifestSha256),
		AttachedAt:            timeOf(row.PutInUseAt),
		Snapshot:              row.Snapshot,
		Space:                 space,
		Managed:               managed,
		Received:              received,
		ListingFinishedAt:     nullTimeOf(row.ListingFinishedAt),
		FromReport:            row.FromReport != 0,
		HierarchicalNamespace: boolOf(row.HierarchicalNamespace),
		UnreadEntriesOnly:     int64Pointer(row.UnreadEntriesOnly),
		Coverage:              storage.InventoryCoverage(row.Coverage.String),
	}, nil
}

// handleLocation is the location of the handle row holds for resource
// storageID and inventory id. A managed or received listing's is
// storage.ManagedListingLocation of both, in listingHome, which must be
// absolute. An external one's is as its inventory records it.
func handleLocation(row sqlcgen.GetInventorySelectionRow, storageID extid.StorageID, id *extid.Payload, listingHome string) (string, error) {
	if row.Managed == 0 && row.Received == 0 {
		if !row.Location.Valid {
			return "", errors.New("database contains an external inventory without a location")
		}
		return row.Location.String, nil
	}
	if id == nil {
		return "", errors.New("database contains an inventory in use without an ID")
	}
	if !filepath.IsAbs(listingHome) {
		return "", errors.New("managed inventory location needs an absolute listing home")
	}
	return filepath.Join(listingHome, storage.ManagedListingLocation(storageID, *id)), nil
}

// inventorySpace is the filesystem space stored with the inventory in use: nil when
// none was, an error when only some of its columns are set.
func inventorySpace(row sqlcgen.GetInventorySelectionRow) (*usage.FilesystemSpace, error) {
	set := []bool{row.FilesystemTotalBytes.Valid, row.FilesystemFreeBytes.Valid, row.FilesystemAvailableBytes.Valid, row.FilesystemMeasuredAt.Valid}
	if !slices.Contains(set, true) {
		return nil, nil
	}
	if slices.Contains(set, false) {
		return nil, errors.New("database contains a partial inventory filesystem space")
	}

	return &usage.FilesystemSpace{
		TotalBytes:     row.FilesystemTotalBytes.Int64,
		FreeBytes:      row.FilesystemFreeBytes.Int64,
		AvailableBytes: row.FilesystemAvailableBytes.Int64,
		MeasuredAt:     timeOf(row.FilesystemMeasuredAt.Int64),
	}, nil
}

func inventoryIDBytes(id *extid.Payload) []byte {
	if id == nil {
		return nil
	}
	return id[:]
}

func optionalInventoryID(raw []byte) (*extid.Payload, error) {
	if raw == nil {
		return nil, nil
	}
	if len(raw) != len(extid.Payload{}) {
		return nil, errors.New("database contains invalid inventory ID")
	}
	return new(extid.Payload(raw)), nil
}
