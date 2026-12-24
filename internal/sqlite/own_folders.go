// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// WriteOwnFolders registers, in one write transaction, the rows that are
// due when added holds the home, as the record stands in that transaction:
// a storage renamed, an inventory put in use or a description set by
// another writer is either committed before it, and seen, or waits for it.
func (store *Store) WriteOwnFolders(ctx context.Context, home storage.OwnHome, added extid.StorageID, now time.Time) (bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	place, found, err := ownFolderPlace(ctx, queries, home.Directory)
	if err != nil || !found || place.Filesystem != added {
		return false, err
	}
	storages, err := endedInventoryFolders(ctx, queries)
	if err != nil {
		return false, err
	}

	rows := storage.OwnFolderRows(ctx, home, place, storages)
	if _, err := writeOwnFolderRows(ctx, queries, place, rows, now); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}
	return true, nil
}

// ownFolderPlace is the Filesystem of the record's own machine whose
// registration locator, in its Data spelling, is the deepest that contains
// home by path components (storagepath.Machine.Resolve), and home's path in
// it. The home and locators are compared in machine-scope spelling.
func ownFolderPlace(ctx context.Context, queries *sqlcgen.Queries, home string) (storage.OwnFolderPlace, bool, error) {
	home = storagepath.NativeMachinePath(home)
	if !storagepath.ValidMachinePath(home) {
		return storage.OwnFolderPlace{}, false, nil
	}
	rows, err := queries.ListRecordMachineFilesystemPlaces(ctx)
	if err != nil {
		return storage.OwnFolderPlace{}, false, classify(err)
	}

	places := make([]storagepath.MachineFilesystem, len(rows))
	for index, row := range rows {
		group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
		if err != nil {
			return storage.OwnFolderPlace{}, false, err
		}
		places[index] = storage.MachineFilesystemFromLocator(row.CurrentLocator, storagepath.NativeWindows, group)
	}
	index, relative, ok := storagepath.NewMachine(places).Resolve(home)
	if !ok {
		return storage.OwnFolderPlace{}, false, nil
	}

	id, err := storage.StorageIDOfKind("filesystem", rows[index].StorageID)
	if err != nil {
		return storage.OwnFolderPlace{}, false, err
	}
	return storage.OwnFolderPlace{Filesystem: id, Home: relative}, true, nil
}

// endedInventoryFolders reads every storage that has a managed inventory
// that has ended, with those inventories.
func endedInventoryFolders(ctx context.Context, queries *sqlcgen.Queries) ([]storage.OwnStorageFolders, error) {
	rows, err := queries.ListEndedManagedInventories(ctx)
	if err != nil {
		return nil, classify(err)
	}

	var storages []storage.OwnStorageFolders
	var storagePK int64
	for _, row := range rows {
		if len(storages) == 0 || row.StoragePk != storagePK {
			own, err := ownStorage(ctx, queries, row.StoragePk)
			if err != nil {
				return nil, err
			}
			storages = append(storages, storage.OwnStorageFolders{Storage: own})
			storagePK = row.StoragePk
		}
		id, err := inventoryIDValue(row.ID)
		if err != nil {
			return nil, err
		}
		last := &storages[len(storages)-1]
		last.Inventories = append(last.Inventories, storage.OwnInventoryFolder{ID: id, Status: storage.InventoryStatus(row.Status)})
	}
	return storages, nil
}

// ownStorage reads what Varve writes on the storage's own folder, and the
// inventory it has in use.
func ownStorage(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) (storage.OwnStorage, error) {
	row, err := queries.GetOwnStorageFacts(ctx, storagePK)
	if err != nil {
		return storage.OwnStorage{}, classify(err)
	}
	id, err := storage.StorageIDOfKind(row.ResourceKind, row.StorageID)
	if err != nil {
		return storage.OwnStorage{}, err
	}

	own := storage.OwnStorage{
		ID:          id,
		Slug:        row.Slug,
		Provider:    storage.BucketProvider(row.Provider.String),
		MachineSlug: row.MachineSlug.String,
	}
	if row.InventoryID != nil {
		inUse, err := inventoryIDValue(row.InventoryID)
		if err != nil {
			return storage.OwnStorage{}, err
		}
		own.InUse = &inUse
	}
	return own, nil
}

func inventoryIDValue(payload []byte) (extid.Payload, error) {
	var value extid.Payload
	if len(payload) != len(value) {
		return value, errors.New("database contains invalid inventory ID")
	}
	copy(value[:], payload)
	return value, nil
}

// writeOwnFolderRows writes rows in the Filesystem that holds the home and
// returns the registrations this write made. A registered row whose direct
// attributes, read in this transaction, the write does not admit
// (OwnFolderRow.Admits) is left untouched.
func writeOwnFolderRows(ctx context.Context, queries *sqlcgen.Queries, place storage.OwnFolderPlace, rows []storage.OwnFolderRow, now time.Time) ([]storage.SettledRegistration, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	holderPK, err := getStoragePK(ctx, queries, place.Filesystem)
	if err != nil {
		return nil, err
	}

	var registered []storage.SettledRegistration
	for _, row := range rows {
		admitted, err := admitsOwnFolderRow(ctx, queries, holderPK, row)
		if err != nil {
			return nil, err
		}
		if !admitted {
			continue
		}

		created, err := writeOwnFolderRow(ctx, queries, holderPK, row, now)
		if err != nil {
			return nil, err
		}
		if !created {
			continue
		}
		written, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: holderPK, Path: row.Path})
		if err != nil {
			return nil, classify(err)
		}
		registered = append(registered, storage.SettledRegistration{Path: row.Path, Key: storage.RegistrationKey(written.RegistrationPk)})
	}
	return registered, nil
}

// admitsOwnFolderRow reports whether row may be written: a path with no row
// always, and a registered one only as row admits its direct attributes.
func admitsOwnFolderRow(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, row storage.OwnFolderRow) (bool, error) {
	if len(row.OnlyIfInventory) == 0 {
		return true, nil
	}
	_, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: row.Path})
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, classify(err)
	}

	attributes, err := listAttributes(ctx, queries, storagePK, row.Path)
	if err != nil {
		return false, err
	}
	return row.Admits(attributes), nil
}

// writeOwnFolderRow writes one of Varve's own rows with its direct tags and
// attributes, registering it unless the row says only if registered, and
// its description only when this write registered it. It reports whether
// it registered the row. The row with a description is the home's: the
// statement that writes the description also marks the row as the home
// Varve registered, so a row that was there already, a person's, never
// gets the mark.
func writeOwnFolderRow(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, row storage.OwnFolderRow, now time.Time) (bool, error) {
	write := storage.RegistrationWrite{Path: row.Path, Input: storage.RegisterPathInput{Tags: row.Tags, Attributes: row.Attributes, OnlyIfRegistered: row.OnlyIfRegistered}}
	result, err := registerPath(ctx, queries, storagePK, write, now)
	if err != nil || !result.Created || row.Description == nil {
		return result.Created, err
	}

	err = queries.SetVarveHomeDescription(ctx, sqlcgen.SetVarveHomeDescriptionParams{
		Description: *row.Description,
		UpdatedAt:   formatTime(now),
		StoragePk:   storagePK,
		Path:        row.Path,
	})
	return true, classify(err)
}

// windowsMachinePaths identifies the machine whose native path grammar the
// record knows. The record has no path flavor field for other machines.
func windowsMachinePaths(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (bool, error) {
	if !storagepath.NativeWindows {
		return false, nil
	}

	own, err := queries.GetRecordMachine(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, classify(err)
	}

	return bytes.Equal(own.MachineID, id[:]), nil
}
