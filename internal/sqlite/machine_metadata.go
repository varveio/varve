// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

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

func (store *Store) setMachineDescription(ctx context.Context, id extid.StorageOrMachineID, description *string, now time.Time) (bool, error) {
	queries := sqlcgen.New(store.db)
	params := sqlcgen.SetMachineDescriptionParams{MachineID: id.Payload[:], UpdatedAt: formatTime(now)}
	if description != nil {
		params.Description = sql.NullString{String: *description, Valid: true}
	}
	count, err := queries.SetMachineDescription(ctx, params)
	return machineMetadataChanged(ctx, queries, id, count, err)
}

func (store *Store) patchMachineTags(ctx context.Context, id extid.StorageOrMachineID, patch map[string]*string, now time.Time) (bool, error) {
	encoded, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	queries := sqlcgen.New(store.db)
	count, err := queries.PatchMachineTags(ctx, sqlcgen.PatchMachineTagsParams{
		MachineID: id.Payload[:], UpdatedAt: formatTime(now), Patch: string(encoded),
	})
	return machineMetadataChanged(ctx, queries, id, count, err)
}

// machineMetadataChanged distinguishes an equal write from a missing machine.
func machineMetadataChanged(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageOrMachineID, count int64, err error) (bool, error) {
	if err != nil || count > 0 {
		return count > 0, classify(err)
	}
	_, err = queries.GetMachineByID(ctx, id.Payload[:])
	if errors.Is(err, sql.ErrNoRows) {
		return false, storage.ErrStorageNotFound
	}
	return false, classify(err)
}
