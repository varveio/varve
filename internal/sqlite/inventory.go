// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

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

// AttachInventoryHandle replaces the resource's inventory run columns. A nil
// refreshFrom keeps an existing handle's preference, or stores the default for
// a new one. Concurrent attachments to one resource resolve by commit order.
func (store *Store) AttachInventoryHandle(ctx context.Context, id extid.StorageID, handle storage.InventoryHandleRecord, refreshFrom *storage.RefreshFrom) (storage.InventoryHandleRecord, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	result, err := writeInventoryHandle(ctx, queries, id, storagePK, handle, refreshFrom)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	return result, nil
}

// writeInventoryHandle replaces the handle of resource id inside the
// caller's transaction, clearing the stored figures counted from the one
// it replaces, and returns it with its stored refresh preference,
// which storage.PublishedRefreshFrom decides from refreshFrom and the
// resource. It refuses a managed listing's handle whose location is not
// storage.ManagedListingLocation, the only one a read accepts.
func writeInventoryHandle(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, storagePK int64, handle storage.InventoryHandleRecord, refreshFrom *storage.RefreshFrom) (storage.InventoryHandleRecord, error) {
	owner, err := inventoryHandleOwner(ctx, queries, storagePK)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	refreshFrom = storage.PublishedRefreshFrom(owner, refreshFrom)

	params := sqlcgen.UpsertInventoryHandleParams{

		StoragePk:      storagePK,
		Location:       handle.Location,
		PublishedAt:    formatTime(handle.PublishedAt),
		ManifestSha256: handle.ManifestSHA256,
		AttachedAt:     formatTime(handle.AttachedAt),
		Snapshot:       append([]byte{}, handle.Snapshot...),
	}
	if space := handle.Space; space != nil {
		params.FilesystemTotalBytes = sql.NullInt64{Int64: space.TotalBytes, Valid: true}
		params.FilesystemFreeBytes = sql.NullInt64{Int64: space.FreeBytes, Valid: true}
		params.FilesystemAvailableBytes = sql.NullInt64{Int64: space.AvailableBytes, Valid: true}
		params.FilesystemMeasuredAt = sql.NullString{String: formatTime(space.MeasuredAt), Valid: true}
	}
	if err := queries.SetStorageInventory(ctx, sqlcgen.SetStorageInventoryParams{StoragePk: storagePK, InventoryID: inventoryIDBytes(handle.InventoryID)}); err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	stored, err := queries.UpsertInventoryHandle(ctx, params)
	if err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if err := requireManagedLocation(ctx, queries, id, storagePK, handle.InventoryID); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if refreshFrom != nil {
		row, err := queries.SetInventoryRefreshFrom(ctx, sqlcgen.SetInventoryRefreshFromParams{RefreshFrom: string(*refreshFrom), StoragePk: storagePK})
		if err != nil {
			return storage.InventoryHandleRecord{}, classify(err)
		}
		stored = row.RefreshFrom
	}

	result := handle
	result.Snapshot = append([]byte{}, handle.Snapshot...)
	result.RefreshFrom = storage.RefreshFrom(stored)
	return result, nil
}

// requireManagedLocation reads back the handle just written for resource
// id and refuses it when it is a managed listing's and its location is not
// storage.ManagedListingLocation of id and inventoryID.
func requireManagedLocation(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, storagePK int64, inventoryID *extid.Payload) error {
	written, err := queries.GetInventoryHandle(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	if written.Managed && !isManagedLocation(written.Location, id, inventoryID) {
		return errors.New("managed inventory handle location must be its folder relative to the home")
	}
	return nil
}

// inventoryHandleOwner reads what decides the refresh preference a
// publication of the resource's handle stores.
func inventoryHandleOwner(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (storage.InventoryHandleOwner, error) {
	row, err := queries.GetInventoryHandleOwner(ctx, storagePK)
	if err != nil {
		return storage.InventoryHandleOwner{}, classify(err)
	}

	owner := storage.InventoryHandleOwner{Filesystem: row.ResourceKind == "filesystem", Attached: row.Attached}
	if machine, ok := nullableString(row.Machine); ok {
		owner.Machine = &machine
	} else if row.Machine != nil {
		return storage.InventoryHandleOwner{}, errors.New("database contains invalid filesystem machine")
	}
	return owner, nil
}

// SetInventoryRefreshFrom changes the attached handle's refresh preference and
// returns the handle. It fails with storage.ErrInventoryNotAttached when the
// resource has no handle, and with *storage.OtherMachineError when the
// preference is live for a Filesystem on another machine, whose tree this
// record never reads.
func (store *Store) SetInventoryRefreshFrom(ctx context.Context, id extid.StorageID, refreshFrom storage.RefreshFrom) (storage.InventoryHandleRecord, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	owner, err := inventoryHandleOwner(ctx, queries, storagePK)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if owner.Machine != nil && refreshFrom == storage.RefreshFromLive {
		return storage.InventoryHandleRecord{}, &storage.OtherMachineError{FilesystemID: id.Payload, Machine: *owner.Machine}
	}

	// The handle is the row the update itself left, so that no later
	// writer's change is reported as this one's.
	row, err := queries.SetInventoryRefreshFrom(ctx, sqlcgen.SetInventoryRefreshFromParams{RefreshFrom: string(refreshFrom), StoragePk: storagePK})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryHandleRecord{}, storage.ErrInventoryNotAttached
	}
	if err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	return inventoryHandleRecord(ctx, queries, sqlcgen.GetInventoryHandleRow(row), id, store.listingHome)
}

// GetInventoryHandle returns the resource's inventory handle and whether one
// exists.
func (store *Store) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, false, err
	}

	row, err := queries.GetInventoryHandle(ctx, storagePK)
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
// with a managed listing's location, stored relative to the home, read in
// listingHome (handleLocation).
func inventoryHandleRecord(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.GetInventoryHandleRow, storageID extid.StorageID, listingHome string) (storage.InventoryHandleRecord, error) {
	id, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	location, err := handleLocation(row, storageID, id, listingHome)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}

	publishedAt, err := time.Parse(time.RFC3339Nano, row.PublishedAt)
	if err != nil {
		return storage.InventoryHandleRecord{}, fmt.Errorf("parse inventory publication time: %w", err)
	}
	attachedAt, err := time.Parse(time.RFC3339Nano, row.AttachedAt)
	if err != nil {
		return storage.InventoryHandleRecord{}, fmt.Errorf("parse inventory attachment time: %w", err)
	}
	refreshFrom := storage.RefreshFrom(row.RefreshFrom)
	if refreshFrom != storage.RefreshFromInventory && refreshFrom != storage.RefreshFromLive {
		return storage.InventoryHandleRecord{}, errors.New("database contains invalid inventory refresh preference")
	}

	space, err := inventorySpace(row)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	finishedAt, err := parseNullTime(row.ListingFinishedAt)
	if err != nil {
		return storage.InventoryHandleRecord{}, fmt.Errorf("parse inventory listing end: %w", err)
	}
	var scope string
	var volumeID *storage.VolumeID
	if id != nil && (!row.Managed || storageID.Type == extid.Filesystem) {
		inventory, err := queries.GetInventoryByID(ctx, id[:])
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return storage.InventoryHandleRecord{}, classify(err)
		}
		if !row.Managed {
			scope = inventory.Inventory.ScopePrefix.String
		}
		volumeID = volumeIDFromColumns(inventory.Inventory.VolumeIDKind, inventory.Inventory.VolumeIDValue)
	}

	return storage.InventoryHandleRecord{
		VolumeID:          volumeID,
		InventoryID:       id,
		ScopePrefix:       scope,
		Location:          location,
		PublishedAt:       publishedAt,
		ManifestSHA256:    row.ManifestSha256,
		AttachedAt:        attachedAt,
		Snapshot:          row.Snapshot,
		RefreshFrom:       refreshFrom,
		Space:             space,
		Managed:           row.Managed,
		ListingFinishedAt: finishedAt,
		UnreadEntriesOnly: int64Pointer(row.UnreadEntriesOnly),
	}, nil
}

// handleLocation is the location of the handle row holds for resource
// storageID and inventory id. A managed listing's is accepted only when it
// is storage.ManagedListingLocation of both, which keeps it inside the
// home's inventories folder, and is read in listingHome, which must be
// absolute. Any other location is returned as stored.
func handleLocation(row sqlcgen.GetInventoryHandleRow, storageID extid.StorageID, id *extid.Payload, listingHome string) (string, error) {
	if !row.Managed {
		return row.Location, nil
	}
	if !isManagedLocation(row.Location, storageID, id) {
		return "", errors.New("database contains invalid managed inventory location")
	}
	if !filepath.IsAbs(listingHome) {
		return "", errors.New("managed inventory location needs an absolute listing home")
	}
	return filepath.Join(listingHome, row.Location), nil
}

// isManagedLocation reports whether location is the one a managed listing
// of resource storageID and inventory id is stored at.
func isManagedLocation(location string, storageID extid.StorageID, id *extid.Payload) bool {
	return id != nil && location == storage.ManagedListingLocation(storageID, *id)
}

// inventorySpace is the filesystem space stored with a handle: nil when
// none was, an error when only some of its columns are set.
func inventorySpace(row sqlcgen.GetInventoryHandleRow) (*usage.FilesystemSpace, error) {
	set := []bool{row.FilesystemTotalBytes.Valid, row.FilesystemFreeBytes.Valid, row.FilesystemAvailableBytes.Valid, row.FilesystemMeasuredAt.Valid}
	if !slices.Contains(set, true) {
		return nil, nil
	}
	if slices.Contains(set, false) {
		return nil, errors.New("database contains a partial inventory filesystem space")
	}

	measuredAt, err := time.Parse(time.RFC3339Nano, row.FilesystemMeasuredAt.String)
	if err != nil {
		return nil, fmt.Errorf("parse inventory filesystem measurement time: %w", err)
	}
	return &usage.FilesystemSpace{
		TotalBytes:     row.FilesystemTotalBytes.Int64,
		FreeBytes:      row.FilesystemFreeBytes.Int64,
		AvailableBytes: row.FilesystemAvailableBytes.Int64,
		MeasuredAt:     measuredAt,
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
