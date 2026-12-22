// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// machineRoot presents the machine's own metadata to the current path API.
func machineRoot(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageOrMachineID) (storage.MetadataState, error) {
	machine, err := machineByID(ctx, queries, id.Payload[:])
	if errors.Is(err, storage.ErrMachineNotFound) {
		return storage.MetadataState{}, storage.ErrStorageNotFound
	}
	if err != nil {
		return storage.MetadataState{}, err
	}

	state := storage.MetadataState{
		Registration: &storage.PathRecord{
			StorageID:    id,
			Description:  machine.Description,
			Attributes:   map[string]storage.AttributeValue{},
			RegisteredAt: machine.CreatedAt,
			UpdatedAt:    machine.UpdatedAt,
		},
		Tags: make([]storage.TagRecord, 0, len(machine.Tags)),
	}
	for _, key := range slices.Sorted(maps.Keys(machine.Tags)) {
		state.Tags = append(state.Tags, storage.TagRecord{Key: key, Value: machine.Tags[key]})
	}
	return state, nil
}
