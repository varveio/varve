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

// ListFilesystemLocators returns canonical locators without exposing SQL rows.
func (store *Store) ListFilesystemLocators(ctx context.Context) ([]string, error) {
	values, err := sqlcgen.New(store.db).ListFilesystemURIs(ctx)
	return values, classify(err)
}

// GetFilesystemByLocator finds one Filesystem by its canonical registration locator.
func (store *Store) GetFilesystemByLocator(ctx context.Context, locator string) (storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	row, err := queries.GetFilesystemAtPlace(ctx, sqlcgen.GetFilesystemAtPlaceParams{FilesystemUri: locator})
	if err != nil {
		return storage.FilesystemRecord{}, recordError(err)
	}
	return filesystemRecord(filesystemRow(row))
}

// ListFilesystems returns Filesystems in stable slug order.
func (store *Store) ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	rows, err := queries.ListFilesystems(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := make([]storage.FilesystemRecord, 0, len(rows))
	for _, row := range rows {
		record, err := filesystemRecord(filesystemRow(row))
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, nil
}

// GetFilesystemBySlug finds one Filesystem by slug.
func (store *Store) GetFilesystemBySlug(ctx context.Context, slug string) (storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	row, err := queries.GetFilesystemBySlug(ctx, slug)
	if err != nil {
		return storage.FilesystemRecord{}, recordError(err)
	}
	return filesystemRecord(filesystemRow(row))
}

// GetFilesystemByID finds one Filesystem by its 12-byte ID payload.
func (store *Store) GetFilesystemByID(ctx context.Context, id extid.Payload) (storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	row, err := queries.GetFilesystemByID(ctx, id[:])
	if err != nil {
		return storage.FilesystemRecord{}, recordError(err)
	}
	return filesystemRecord(filesystemRow(row))
}

// filesystemRow is one Filesystem as every Filesystem query selects it.
type filesystemRow = sqlcgen.GetFilesystemByIDRow

func filesystemRecord(row filesystemRow) (storage.FilesystemRecord, error) {
	stored := row.Storage
	id, err := filesystemIDValue(stored.StorageID)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	record := storage.FilesystemRecord{
		ID:                 id,
		Slug:               optionalString(stored.Slug),
		LiveListing:        stored.LiveListing == 1,
		InventoryRetention: storage.InventoryRetention(stored.InventoryRetention),
		CreatedAt:          timeOf(stored.CreatedAt),
		UpdatedAt:          timeOf(stored.UpdatedAt),
	}

	if stored.Kind == kindRemoteFilesystem {
		remote, err := remoteFilesystemBinding(stored.Protocol, stored.FilesystemUri, stored.Options, stored.Reader)
		if err != nil {
			return storage.FilesystemRecord{}, err
		}
		record.Remote = &remote
	} else {
		if len(row.MachineID) != len(extid.Payload{}) {
			return storage.FilesystemRecord{}, errors.New("database contains a filesystem without a machine")
		}
		record.Machine.Name = row.MachineSlug.String
		copy(record.Machine.ID[:], row.MachineID)
		record.OnRecordMachine = row.OnRecordMachine == 1
		record.CurrentLocator = stored.FilesystemUri.String
		record.DeclaredLocator = record.CurrentLocator
		if stored.DisplayMountUri.Valid {
			record.DeclaredLocator = stored.DisplayMountUri.String
		}
		record.MarkerExpected = stored.MarkerRequired.Int64 == 1
		record.VolumeID = volumeIDFromColumns(stored.RegisteredVolumeIDKind, stored.RegisteredVolumeIDValue)
		if record.BootVolumeGroup, err = decodeBootVolumeGroup(stored.BootVolumeGroup); err != nil {
			return storage.FilesystemRecord{}, err
		}
	}

	if record.InventoryID, err = optionalInventoryID(row.InventoryID); err != nil {
		return storage.FilesystemRecord{}, err
	}
	if record.Attributes, err = decodeStorageAttributes(stored.Attributes); err != nil {
		return storage.FilesystemRecord{}, err
	}
	return record, nil
}

// displayMountURI is the column for how a Filesystem's place is shown: NULL
// unless the declared spelling differs from the one it is looked up by.
func displayMountURI(record storage.FilesystemRecord) sql.NullString {
	if record.DeclaredLocator == record.CurrentLocator {
		return sql.NullString{}
	}
	return storedText(record.DeclaredLocator)
}

func filesystemIDValue(payload []byte) (extid.Payload, error) {
	if len(payload) != len(extid.Payload{}) {
		return extid.Payload{}, errors.New("database contains invalid filesystem ID")
	}

	var id extid.Payload
	copy(id[:], payload)
	return id, nil
}

// filesystemRecordByID reloads one Filesystem through the same connection or
// transaction as the caller's queries.
func filesystemRecordByID(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storage.FilesystemRecord, error) {
	row, err := queries.GetFilesystemByID(ctx, id[:])
	if err != nil {
		return storage.FilesystemRecord{}, classify(err)
	}
	return filesystemRecord(filesystemRow(row))
}

func recordError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrFilesystemNotFound
	}
	return classify(err)
}
