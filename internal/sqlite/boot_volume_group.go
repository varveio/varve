// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// storedBootVolumeGroup is a boot volume group as the column holds it, the
// API's shape.
type storedBootVolumeGroup struct {
	Root      string           `json:"root"`
	Firmlinks []storedFirmlink `json:"firmlinks"`
}

type storedFirmlink struct {
	MachinePath    string `json:"machine_path"`
	FilesystemPath string `json:"filesystem_path"`
}

// encodeBootVolumeGroup is the column value of a group, NULL for none.
func encodeBootVolumeGroup(group *storage.BootVolumeGroup) (any, error) {
	if group == nil {
		return nil, nil
	}

	stored := storedBootVolumeGroup{Root: "/", Firmlinks: make([]storedFirmlink, len(group.Firmlinks))}
	for index, firmlink := range group.Firmlinks {
		stored.Firmlinks[index] = storedFirmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("encode boot volume group: %w", err)
	}

	return string(encoded), nil
}

// decodeBootVolumeGroup reads a column value, refusing one without the
// group's shape.
func decodeBootVolumeGroup(value any) (*storage.BootVolumeGroup, error) {
	if value == nil {
		return nil, nil
	}
	text, ok := nullableString(value)
	if !ok {
		return nil, errors.New("database contains an invalid boot volume group")
	}

	var stored storedBootVolumeGroup
	if err := json.Unmarshal([]byte(text), &stored); err != nil || stored.Root != "/" || stored.Firmlinks == nil {
		return nil, errors.New("database contains an invalid boot volume group")
	}
	group := &storage.BootVolumeGroup{Firmlinks: make([]storagepath.Firmlink, len(stored.Firmlinks))}
	for index, firmlink := range stored.Firmlinks {
		group.Firmlinks[index] = storagepath.Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}
	if !storage.ValidBootVolumeGroup(*group) {
		return nil, errors.New("database contains an invalid boot volume group")
	}

	return group, nil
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
