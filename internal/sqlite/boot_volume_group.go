// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// encodeBootVolumeGroup is the column value of a group, NULL for none.
func encodeBootVolumeGroup(group *storage.BootVolumeGroup) (any, error) {
	if group == nil {
		return nil, nil
	}
	encoded, err := storage.EncodeBootVolumeGroup(*group)
	if err != nil {
		return nil, err
	}

	return string(encoded), nil
}

// decodeBootVolumeGroup reads a column value, nil for NULL.
func decodeBootVolumeGroup(value any) (*storage.BootVolumeGroup, error) {
	if value == nil {
		return nil, nil
	}
	text, ok := nullableString(value)
	if !ok {
		return nil, errors.New("database contains an invalid boot volume group")
	}

	return storage.DecodeBootVolumeGroup([]byte(text))
}

// checkPlacement runs a write's placement check over the Filesystems of the
// record's own machine other than written, as the transaction sees them.
func checkPlacement(ctx context.Context, queries *sqlcgen.Queries, written extid.Payload, check storage.PlacementCheck) error {
	if check == nil {
		return nil
	}

	rows, err := queries.ListOwnMachineFilesystemPlaces(ctx)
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
		others = append(others, storage.FilesystemPlace{ID: id, Locator: row.CurrentLocator, BootVolumeGroup: group})
	}

	return check(others)
}
