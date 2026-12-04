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

// CreateFilesystem adds record on the record's own machine through
// AddFilesystem, with no folder, placement check or marker, its root
// described by record.RootDescription. A Filesystem already at the record's
// locator is a repeat that answers false, unless it has a slug other than
// the record's, which is storage.ErrLocatorConflict. Only tests call it, to
// set a record up.
func (store *Store) CreateFilesystem(ctx context.Context, record storage.FilesystemRecord, own storage.OwnMachine) (storage.FilesystemRecord, bool, error) {
	added, err := store.AddFilesystem(ctx, storage.FilesystemAddition{
		Record:      record,
		Own:         own,
		Description: record.RootDescription,
		Now:         record.UpdatedAt,
		Judge: func(recorded *storage.Resource, _ storage.FilesystemByID) (bool, error) {
			if recorded != nil && record.Slug != nil {
				if slug, _ := recorded.Slug(); slug != *record.Slug {
					return false, storage.ErrLocatorConflict
				}
			}
			return false, nil
		},
		Recheck: func(context.Context) error { return nil },
	})
	if err != nil {
		return storage.FilesystemRecord{}, false, err
	}

	return *added.Resource.Filesystem, added.Created, nil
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

// SetFilesystemMarkerExpected records that a Filesystem expects its marker.
// Nothing makes it false again.
func (store *Store) SetFilesystemMarkerExpected(ctx context.Context, id extid.Payload, now time.Time) (storage.FilesystemRecord, error) {
	queries := sqlcgen.New(store.db)
	if err := queries.SetFilesystemMarkerExpected(ctx, sqlcgen.SetFilesystemMarkerExpectedParams{
		UpdatedAt: formatTime(now),
		StorageID: id[:],
	}); err != nil {
		return storage.FilesystemRecord{}, classify(err)
	}

	return filesystemRecordByID(ctx, queries, id)
}

// filesystemRow is the column set every Filesystem query selects.
type filesystemRow struct {
	StorageID          []byte      `db:"storage_id"`
	InventoryID        []byte      `db:"inventory_id"`
	Slug               interface{} `db:"slug"`
	DeclaredLocator    string      `db:"declared_locator"`
	CurrentLocator     string      `db:"current_locator"`
	MachineID          []byte      `db:"machine_id"`
	MachineName        string      `db:"machine_name"`
	OnRecordMachine    int64       `db:"on_record_machine"`
	LiveListing        int64       `db:"live_listing"`
	InventoryRetention string      `db:"inventory_retention"`
	MarkerExpected     int64       `db:"marker_expected"`
	BootVolumeGroup    interface{} `db:"boot_volume_group"`
	VolumeIDKind       interface{} `db:"volume_id_kind"`
	VolumeIDValue      interface{} `db:"volume_id_value"`
	CreatedAt          string      `db:"created_at"`
	UpdatedAt          string      `db:"updated_at"`
}

func filesystemRecord(row filesystemRow) (storage.FilesystemRecord, error) {
	id, err := filesystemIDValue(row.StorageID)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	var slug *string
	if value, ok := nullableString(row.Slug); ok {
		slug = &value
	} else if row.Slug != nil {
		return storage.FilesystemRecord{}, errors.New("database contains invalid filesystem slug")
	}
	if len(row.MachineID) != len(extid.Payload{}) {
		return storage.FilesystemRecord{}, errors.New("database contains a filesystem without a machine")
	}
	var machineID extid.Payload
	copy(machineID[:], row.MachineID)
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
	return storage.FilesystemRecord{
		InventoryID:        inventoryID,
		ID:                 id,
		Slug:               slug,
		DeclaredLocator:    row.DeclaredLocator,
		CurrentLocator:     row.CurrentLocator,
		Machine:            storage.MachineRef{ID: machineID, Name: row.MachineName},
		OnRecordMachine:    row.OnRecordMachine == 1,
		LiveListing:        row.LiveListing == 1,
		InventoryRetention: storage.InventoryRetention(row.InventoryRetention),
		MarkerExpected:     row.MarkerExpected == 1,
		BootVolumeGroup:    group,
		VolumeID:           volumeIDFromColumns(row.VolumeIDKind, row.VolumeIDValue),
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
