// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// ListFilesystemLocators returns canonical locators without exposing SQL rows.
func (store *Store) ListFilesystemLocators(ctx context.Context) ([]string, error) {
	values, err := sqlcgen.New(store.db).ListFilesystemLocators(ctx)
	return values, classify(err)
}

// GetFilesystemByLocator finds one Filesystem by its canonical registration locator.
func (store *Store) GetFilesystemByLocator(ctx context.Context, locator string) (storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	row, err := queries.GetFilesystemByLocator(ctx, locator)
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

// filesystemRow is the column set every Filesystem query selects.
type filesystemRow struct {
	StorageID          []byte         `db:"storage_id"`
	InventoryID        []byte         `db:"inventory_id"`
	Slug               interface{}    `db:"slug"`
	DeclaredLocator    interface{}    `db:"declared_locator"`
	CurrentLocator     interface{}    `db:"current_locator"`
	MachineID          []byte         `db:"machine_id"`
	MachineName        sql.NullString `db:"machine_name"`
	OnRecordMachine    int64          `db:"on_record_machine"`
	RemoteProtocol     sql.NullString `db:"remote_protocol"`
	RemoteUri          sql.NullString `db:"remote_uri"`
	RemoteSettings     sql.NullString `db:"remote_settings"`
	RemoteReader       sql.NullString `db:"remote_reader"`
	LiveListing        int64          `db:"live_listing"`
	InventoryRetention string         `db:"inventory_retention"`
	MarkerExpected     int64          `db:"marker_expected"`
	BootVolumeGroup    interface{}    `db:"boot_volume_group"`
	VolumeIDKind       interface{}    `db:"volume_id_kind"`
	VolumeIDValue      interface{}    `db:"volume_id_value"`
	Attributes         string         `db:"attributes"`
	CreatedAt          string         `db:"created_at"`
	UpdatedAt          string         `db:"updated_at"`
}

func filesystemRecord(row filesystemRow) (storage.FilesystemRecord, error) {
	id, err := filesystemIDValue(row.StorageID)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	var slug *string
	if value, ok := nullableString(row.Slug); ok {
		// An empty slug was stored for one removed, and reads as none.
		if value != "" {
			slug = &value
		}
	} else if row.Slug != nil {
		return storage.FilesystemRecord{}, errors.New("database contains invalid filesystem slug")
	}

	var machine storage.MachineRef
	var declaredLocator, currentLocator string
	var remote *storage.RemoteFilesystemBinding
	if row.RemoteProtocol.Valid {
		if !row.RemoteUri.Valid || row.RemoteUri.String == "" {
			return storage.FilesystemRecord{}, errors.New("database contains a remote filesystem without a URI")
		}
		options, err := storage.DecodeRemoteFilesystemSettings([]byte(row.RemoteSettings.String))
		if err != nil {
			return storage.FilesystemRecord{}, err
		}
		remote = &storage.RemoteFilesystemBinding{
			Protocol: row.RemoteProtocol.String,
			URI:      row.RemoteUri.String,
			Options:  options,
			Reader:   storage.BucketReader(row.RemoteReader.String).OrServer(),
		}
	} else {
		if len(row.MachineID) != len(extid.Payload{}) {
			return storage.FilesystemRecord{}, errors.New("database contains a filesystem without a machine")
		}
		var machineID extid.Payload
		copy(machineID[:], row.MachineID)
		machine = storage.MachineRef{ID: machineID, Name: row.MachineName.String}
		declaredLocator, _ = nullableString(row.DeclaredLocator)
		currentLocator, _ = nullableString(row.CurrentLocator)
	}

	createdAt, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil {
		return storage.FilesystemRecord{}, fmt.Errorf("parse filesystem creation time: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, row.UpdatedAt)
	if err != nil {
		return storage.FilesystemRecord{}, fmt.Errorf("parse filesystem update time: %w", err)
	}
	group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}

	inventoryID, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	attributes, err := decodeStorageAttributes(row.Attributes)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	return storage.FilesystemRecord{
		InventoryID:        inventoryID,
		ID:                 id,
		Slug:               slug,
		DeclaredLocator:    declaredLocator,
		CurrentLocator:     currentLocator,
		Machine:            machine,
		OnRecordMachine:    remote == nil && row.OnRecordMachine == 1,
		Remote:             remote,
		LiveListing:        row.LiveListing == 1,
		InventoryRetention: storage.InventoryRetention(row.InventoryRetention),
		MarkerExpected:     row.MarkerExpected == 1,
		BootVolumeGroup:    group,
		VolumeID:           volumeIDFromColumns(row.VolumeIDKind, row.VolumeIDValue),
		Attributes:         attributes,
		CreatedAt:          createdAt,
		UpdatedAt:          updatedAt,
	}, nil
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
