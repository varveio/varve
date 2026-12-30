// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// AddFilesystem adds or finds a Filesystem as storage.FilesystemRepository
// says. Its answer is read back in the same transaction.
func (store *Store) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.FilesystemAdded{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	var other *int64
	if addition.Machine != nil {
		machinePK, err := otherMachineKey(ctx, queries, *addition.Machine)
		if err != nil {
			return storage.FilesystemAdded{}, err
		}
		other = &machinePK
	}
	var recorded storage.Resource
	found := false
	for _, place := range addition.Places() {
		if recorded, found, err = filesystemAtPlace(ctx, queries, other, place); err != nil {
			return storage.FilesystemAdded{}, err
		}
		if found {
			break
		}
	}
	var at *storage.Resource
	if found {
		at = &recorded
	}
	ownMarker, err := addition.Judge(at, func(id extid.Payload) (storage.FilesystemRecord, error) {
		return filesystemByID(ctx, queries, id)
	})
	if err != nil {
		return storage.FilesystemAdded{}, err
	}
	if err := addition.Recheck(ctx); err != nil {
		return storage.FilesystemAdded{}, err
	}

	id := addition.Record.ID
	var storagePK int64
	if found {
		id = recorded.Filesystem.ID
		storagePK, err = recordRepeatedFilesystem(ctx, queries, other, recorded, ownMarker, addition)
	} else {
		storagePK, err = insertNewFilesystem(ctx, queries, other, addition)
	}
	if err != nil {
		return storage.FilesystemAdded{}, err
	}

	folderCreated := false
	var folderState storage.MetadataState
	if addition.Folder != "" {
		registered, err := registerPath(ctx, queries, storagePK, storage.RegistrationWrite{Path: addition.Folder}, addition.Now)
		if err != nil {
			return storage.FilesystemAdded{}, err
		}
		folderCreated = registered.Created
		if folderState, err = metadataState(ctx, queries, filesystemID(id).Owner(), addition.Folder); err != nil {
			return storage.FilesystemAdded{}, err
		}
	}
	resource, err := readResource(ctx, queries, filesystemID(id))
	if err != nil {
		return storage.FilesystemAdded{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.FilesystemAdded{}, classify(err)
	}

	return storage.FilesystemAdded{Resource: resource, Created: !found, FolderCreated: folderCreated, FolderState: folderState}, nil
}

// filesystemAtPlace reads the machine's Filesystem at locator with its root,
// and whether there is one. A nil machinePK is the record's own machine.
func filesystemAtPlace(ctx context.Context, queries *sqlcgen.Queries, machinePK *int64, locator string) (storage.Resource, bool, error) {
	place := sqlcgen.GetFilesystemAtPlaceParams{FilesystemUri: locator}
	if machinePK != nil {
		place.MachinePk = storedInt(*machinePK)
	}
	row, err := queries.GetFilesystemAtPlace(ctx, place)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Resource{}, false, nil
	}
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}

	record, err := filesystemRecord(filesystemRow(row))
	if err != nil {
		return storage.Resource{}, false, err
	}
	resource := storage.Resource{Filesystem: &record, Tags: map[string]string{}, Attributes: record.Attributes}
	if err := addRoot(ctx, queries, resource.ID(), &resource); err != nil {
		return storage.Resource{}, false, err
	}

	return resource, true, nil
}

// filesystemByID reads one Filesystem of any machine; one the record does
// not hold is storage.ErrFilesystemNotFound.
func filesystemByID(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storage.FilesystemRecord, error) {
	row, err := queries.GetFilesystemByID(ctx, id[:])
	if err != nil {
		return storage.FilesystemRecord{}, recordError(err)
	}

	return filesystemRecord(filesystemRow(row))
}

// recordRepeatedFilesystem writes what a repeat verified on the Filesystem it
// found, its group, its marker and the volume the marker is on, and returns
// its storage key. An addition
// with no group clears the recorded one on the record's own machine and keeps
// it on another (storage.FilesystemAddition). An unchanged Filesystem keeps
// its update time. A repeat with no group on another machine, the one with the
// key other, writes no place, so its placement check does not run.
func recordRepeatedFilesystem(ctx context.Context, queries *sqlcgen.Queries, other *int64, recorded storage.Resource, ownMarker bool, addition storage.FilesystemAddition) (int64, error) {
	id := recorded.ID()
	verified := addition.Record.BootVolumeGroup
	if recorded.Filesystem.OnRecordMachine || verified != nil {
		if err := checkPlacement(ctx, queries, other, id.Payload, addition.Check); err != nil {
			return 0, err
		}
	}
	if verified == nil && !recorded.Filesystem.OnRecordMachine {
		verified = recorded.Filesystem.BootVolumeGroup
	}
	group, err := encodeBootVolumeGroup(verified)
	if err != nil {
		return 0, err
	}

	// The Filesystem's own marker says that the volume now there is its volume.
	volume := recorded.Filesystem.VolumeID
	if ownMarker && addition.Record.VolumeID != nil {
		volume = addition.Record.VolumeID
	}
	volumeKind, volumeValue := volumeIDColumns(volume)
	_, err = queries.RecordRepeatedFilesystemAdd(ctx, sqlcgen.RecordRepeatedFilesystemAddParams{
		BootVolumeGroup:         group,
		MarkerRequired:          sqliteBool(ownMarker),
		RegisteredVolumeIDKind:  volumeKind,
		RegisteredVolumeIDValue: volumeValue,
		UpdatedAt:               storedTime(addition.Now),
		StorageID:               id.Payload[:],
		FilesystemUri:           recorded.Filesystem.CurrentLocator,
	})
	if err != nil {
		return 0, classify(err)
	}

	return getStoragePK(ctx, queries, id)
}

// insertNewFilesystem writes a new Filesystem with its root and returns its
// storage key. A nil other is the record's own machine, created when the
// record has none.
func insertNewFilesystem(ctx context.Context, queries *sqlcgen.Queries, other *int64, addition storage.FilesystemAddition) (int64, error) {
	record := addition.Record
	var machinePK int64
	var err error
	if other != nil {
		machinePK = *other
	} else {
		machinePK, err = ensureRecordMachine(ctx, queries, addition.Own, record.Slug, record.CreatedAt)
	}
	if err != nil {
		return 0, err
	}
	if err := checkPlacement(ctx, queries, other, record.ID, addition.Check); err != nil {
		return 0, err
	}
	if record.Slug != nil {
		if conflict, ok := slugConflict(ctx, queries, *record.Slug); ok {
			return 0, conflict
		}
	}
	group, err := encodeBootVolumeGroup(record.BootVolumeGroup)
	if err != nil {
		return 0, err
	}

	attrs := addition.Attributes
	if attrs == nil {
		attrs = record.Attributes
	}
	encodedAttrs, err := storage.EncodeAttributesJSON(attrs)
	if err != nil {
		return 0, err
	}

	volumeKind, volumeValue := volumeIDColumns(record.VolumeID)
	result, err := queries.InsertStorage(ctx, sqlcgen.InsertStorageParams{
		StorageID:               record.ID[:],
		Slug:                    optionalText(record.Slug),
		Kind:                    kindMachineFilesystem,
		CreatedAt:               storedTime(record.CreatedAt),
		UpdatedAt:               storedTime(record.UpdatedAt),
		LiveListing:             sqliteBool(record.LiveListing),
		InventoryRetention:      string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		Attributes:              encodedAttrs,
		FilesystemUri:           storedText(record.CurrentLocator),
		MachinePk:               storedInt(machinePK),
		DisplayMountUri:         displayMountURI(record),
		MarkerRequired:          storedInt(sqliteBool(record.MarkerExpected)),
		BootVolumeGroup:         group,
		RegisteredVolumeIDKind:  volumeKind,
		RegisteredVolumeIDValue: volumeValue,
	})
	if err != nil && record.Slug == nil {
		return 0, classify(err)
	}
	if err != nil {
		return 0, nameConflict(ctx, queries, *record.Slug, err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return 0, classify(err)
	}

	return storagePK, insertFilesystemRoot(ctx, queries, storagePK, addition)
}

// insertFilesystemRoot writes a new Filesystem's root with its description
// and tags.
func insertFilesystemRoot(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, addition storage.FilesystemAddition) error {
	var description any
	if addition.Description != nil {
		description = *addition.Description
	}
	err := queries.InsertEmptyRegisteredPath(ctx, sqlcgen.InsertEmptyRegisteredPathParams{
		StoragePk:    storagePK,
		Description:  description,
		RegisteredAt: storedTime(addition.Record.CreatedAt),
		UpdatedAt:    storedTime(addition.Record.UpdatedAt),
	})
	if err != nil {
		return classify(err)
	}

	for _, key := range slices.Sorted(maps.Keys(addition.Tags)) {
		err := queries.InsertStorageRootTag(ctx, sqlcgen.InsertStorageRootTagParams{
			StoragePk: storagePK,
			Key:       key,
			Value:     addition.Tags[key],
		})
		if err != nil {
			return classify(err)
		}
	}

	return nil
}

func filesystemID(value extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: value}}
}

// otherMachineKey is the key of the machine id, which must not be the
// record's own: one the record does not hold is storage.ErrMachineNotFound.
func otherMachineKey(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (int64, error) {
	key, err := queries.GetMachineKey(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrMachineNotFound
	}
	if err != nil {
		return 0, classify(err)
	}

	own, err := queries.GetRecordMachine(ctx)
	if err == nil && own.MachinePk == key.MachinePk {
		return 0, errors.New("add a Filesystem of another machine: the machine is the record's own")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, classify(err)
	}

	return key.MachinePk, nil
}
