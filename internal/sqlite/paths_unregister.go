// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// UnregisterPath deletes the row of one registered path in one write
// transaction: the storage is resolved, the path read and the refusals
// checked on the snapshot the delete then applies to. The path's tags,
// attributes and stored figures go with its row by the schema's cascade;
// where the stored figures of a Bucket are complete, its own objects join
// those of the nearest registered path above it that has own figures,
// and they stay complete (unregisterFigures). No other row is touched but
// for that path's own figures. A storage that is not recorded, or whose
// slug no longer is the one named, is storage.ErrStorageNotFound; the
// root is storage.ErrPathIsRoot; a path with no row, or an automatic
// registration, which is taken as a folder that is not registered, is
// storage.ErrPathRecordNotFound;
// a path with a description, tags or attributes, unless force, is
// storage.ErrPathHasMetadata, returned with the path's state. answer is
// called with the state on that snapshot before the delete: an error from
// it rolls the transaction back and is returned unwrapped.
func (store *Store) UnregisterPath(ctx context.Context, named storage.NamedStorage, path string, force bool, answer func(storage.MetadataState) error) (storage.MetadataState, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.MetadataState{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := namedStoragePK(ctx, queries, named)
	if err != nil {
		return storage.MetadataState{}, err
	}
	if path == "" {
		return storage.MetadataState{}, storage.ErrPathIsRoot
	}

	state, err := metadataState(ctx, queries, named.ID.Owner(), path)
	if err != nil {
		return storage.MetadataState{}, err
	}
	if state.Registration == nil || state.Registration.RegistrationMethod.Automatic() {
		return storage.MetadataState{}, storage.ErrPathRecordNotFound
	}
	if !force && hasMetadata(state, path) {
		return state, storage.ErrPathHasMetadata
	}
	if err := answer(state); err != nil {
		return storage.MetadataState{}, err
	}

	before, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.MetadataState{}, classify(err)
	}
	var own *usage.OwnFigures
	if figuresComplete(before) {
		figures, counted, err := readOwnFigures(ctx, queries, storagePK, path)
		if err != nil {
			return storage.MetadataState{}, err
		}
		if counted {
			own = &figures
		}
	}

	deleted, err := queries.DeleteRegisteredPath(ctx, sqlcgen.DeleteRegisteredPathParams{StoragePk: storagePK, Path: path})
	if err != nil {
		return storage.MetadataState{}, classify(err)
	}
	if deleted != 1 {
		return storage.MetadataState{}, fmt.Errorf("sqlite: unregistering a path deleted %d rows", deleted)
	}
	if figuresComplete(before) {
		if err := unregisterFigures(ctx, queries, storagePK, path, before, own); err != nil {
			return storage.MetadataState{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return storage.MetadataState{}, classify(err)
	}
	return state, nil
}

// namedStoragePK resolves a storage by its ID and, when the request named
// it by slug, only while that slug is still the storage's.
func namedStoragePK(ctx context.Context, queries *sqlcgen.Queries, named storage.NamedStorage) (int64, error) {
	if named.Slug == "" {
		return getStoragePK(ctx, queries, named.ID)
	}

	storagePK, err := queries.GetStoragePKWithSlug(ctx, sqlcgen.GetStoragePKWithSlugParams{
		ResourceKind: ownerKind(named.ID.Owner()),
		StorageID:    named.ID.Payload[:],
		Slug:         named.Slug,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrStorageNotFound
	}
	return storagePK, classify(err)
}

// hasMetadata reports whether a registered path holds a description, a
// direct tag or an attribute.
func hasMetadata(state storage.MetadataState, path string) bool {
	if state.Registration.Description != nil || len(state.Registration.Attributes) > 0 {
		return true
	}
	for _, tag := range state.Tags {
		if tag.Path == path {
			return true
		}
	}

	return false
}
