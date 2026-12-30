// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// encodeBootVolumeGroup is the column value of a group, NULL for none.
func encodeBootVolumeGroup(group *storage.BootVolumeGroup) (sql.NullString, error) {
	if group == nil {
		return sql.NullString{}, nil
	}
	encoded, err := storage.EncodeBootVolumeGroup(*group)
	if err != nil {
		return sql.NullString{}, err
	}

	return storedText(string(encoded)), nil
}

// decodeBootVolumeGroup reads a column value, nil for NULL.
func decodeBootVolumeGroup(value sql.NullString) (*storage.BootVolumeGroup, error) {
	if !value.Valid {
		return nil, nil
	}

	return storage.DecodeBootVolumeGroup([]byte(value.String))
}

// checkPlacement runs a write's placement check over the machine's
// Filesystems but written, as the transaction sees them. A nil machinePK is
// the record's own machine.
func checkPlacement(ctx context.Context, queries *sqlcgen.Queries, machinePK *int64, written extid.Payload, check storage.PlacementCheck) error {
	if check == nil {
		return nil
	}

	var machine sql.NullInt64
	if machinePK != nil {
		machine = sql.NullInt64{Int64: *machinePK, Valid: true}
	}
	rows, err := queries.ListFilesystemPlaces(ctx, machine)
	if err != nil {
		return classify(err)
	}
	others := make([]storage.FilesystemPlace, 0, len(rows))
	for _, row := range rows {
		id, err := filesystemIDValue(row.StorageID)
		if err != nil {
			return err
		}
		if id == written {
			continue
		}
		group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
		if err != nil {
			return err
		}
		others = append(others, storage.FilesystemPlace{ID: id, Locator: row.FilesystemUri, BootVolumeGroup: group})
	}

	return check(others)
}
