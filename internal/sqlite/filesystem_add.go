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

// AddFilesystem finds the Filesystem of the record's own machine at the
// addition's place, lets the addition judge it and recheck the mount, and
// then adds a new one there or records on the one found that it requires
// its marker, and registers the addition's folder, all in one write
// transaction; a refusal writes nothing. It answers the Filesystem and the
// folder's state read back in that transaction.
func (store *Store) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.FilesystemAdded{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	recorded, found, err := filesystemAtPlace(ctx, queries, addition.Record.CurrentLocator)
	if err != nil {
		return storage.FilesystemAdded{}, err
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
		storagePK, err = recordRepeatedFilesystem(ctx, queries, recorded, ownMarker, addition)
	} else {
		storagePK, err = insertNewFilesystem(ctx, queries, addition)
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

// filesystemAtPlace reads the Filesystem of the record's own machine at
// locator with its root, reporting false when there is none.
func filesystemAtPlace(ctx context.Context, queries *sqlcgen.Queries, locator string) (storage.Resource, bool, error) {
	row, err := queries.GetFilesystemByLocator(ctx, locator)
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
	resource := storage.Resource{Filesystem: &record, Tags: map[string]string{}}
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

// recordRepeatedFilesystem writes what a repeat verified on the Filesystem
// it found, after the placement check: the boot volume group the mount
// table now gives, which replaces or clears the recorded one, and that it
// requires the marker found in place. An unchanged Filesystem changes
// nothing, not even its update time. It returns the Filesystem's storage
// key.
func recordRepeatedFilesystem(ctx context.Context, queries *sqlcgen.Queries, recorded storage.Resource, ownMarker bool, addition storage.FilesystemAddition) (int64, error) {
	id := recorded.ID()
	if err := checkPlacement(ctx, queries, id.Payload, addition.Check); err != nil {
		return 0, err
	}
	group, err := encodeBootVolumeGroup(addition.Record.BootVolumeGroup)
	if err != nil {
		return 0, err
	}

	_, err = queries.RecordRepeatedFilesystemAdd(ctx, sqlcgen.RecordRepeatedFilesystemAddParams{
		BootVolumeGroup: group,
		MarkerExpected:  sqliteBool(ownMarker),
		UpdatedAt:       formatTime(addition.Now),
		StorageID:       id.Payload[:],
		CurrentLocator:  recorded.Filesystem.CurrentLocator,
	})
	if err != nil {
		return 0, classify(err)
	}

	return getStoragePK(ctx, queries, id)
}

// insertNewFilesystem writes a new Filesystem on the record's own machine,
// creating that machine when the record has none, with its root, its
// description and its tags. A Filesystem added without a slug has no slug
// to conflict. It returns the Filesystem's storage key.
func insertNewFilesystem(ctx context.Context, queries *sqlcgen.Queries, addition storage.FilesystemAddition) (int64, error) {
	record := addition.Record
	machinePK, err := ensureRecordMachine(ctx, queries, addition.Own, record.Slug, record.CreatedAt)
	if err != nil {
		return 0, err
	}
	if err := checkPlacement(ctx, queries, record.ID, addition.Check); err != nil {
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

	kind, value := volumeIDColumns(record.VolumeID)
	result, err := queries.InsertFilesystem(ctx, sqlcgen.InsertFilesystemParams{
		StorageID:          record.ID[:],
		Slug:               optionalText(record.Slug),
		DeclaredLocator:    record.DeclaredLocator,
		CurrentLocator:     record.CurrentLocator,
		MachinePk:          sql.NullInt64{Int64: machinePK, Valid: true},
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		MarkerExpected:     sqliteBool(record.MarkerExpected),
		BootVolumeGroup:    group,
		VolumeIDKind:       kind,
		VolumeIDValue:      value,
		CreatedAt:          formatTime(record.CreatedAt),
		UpdatedAt:          formatTime(record.UpdatedAt),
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
		RegisteredAt: formatTime(addition.Record.CreatedAt),
		UpdatedAt:    formatTime(addition.Record.UpdatedAt),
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
