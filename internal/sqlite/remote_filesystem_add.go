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

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// AddRemoteFilesystem adds a remote or imported Filesystem, its binding and
// its root with the root's description and tags in one transaction, and
// answers it read back with true. When the record holds a remote Filesystem
// of the same (protocol, uri) already it adds nothing and answers that
// Filesystem with false, unless addition.Repeat refuses it.
func (store *Store) AddRemoteFilesystem(ctx context.Context, addition storage.RemoteFilesystemAddition) (storage.Resource, bool, error) {
	if addition.Record.Remote == nil {
		return storage.Resource{}, false, errors.New("sqlite: remote filesystem binding is required")
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	recorded, found, err := remoteFilesystemAtIdentity(ctx, queries, *addition.Record.Remote)
	if err != nil {
		return storage.Resource{}, false, err
	}
	if found {
		if addition.Repeat != nil {
			if err := addition.Repeat(recorded); err != nil {
				return storage.Resource{}, false, err
			}
		}
		return recorded, false, nil
	}
	if addition.Admit != nil {
		if err := addition.Admit(); err != nil {
			return storage.Resource{}, false, err
		}
	}

	if err := insertRemoteFilesystem(ctx, queries, addition); err != nil {
		return storage.Resource{}, false, err
	}
	added, found, err := remoteFilesystemAtIdentity(ctx, queries, *addition.Record.Remote)
	if err != nil {
		return storage.Resource{}, false, err
	}
	if !found {
		return storage.Resource{}, false, errors.New("the remote filesystem is not recorded after its insert")
	}

	if err := tx.Commit(); err != nil {
		return storage.Resource{}, false, classify(err)
	}

	return added, true, nil
}

func remoteFilesystemAtIdentity(ctx context.Context, queries *sqlcgen.Queries, binding storage.RemoteFilesystemBinding) (storage.Resource, bool, error) {
	row, err := queries.GetRemoteFilesystemByIdentity(ctx, sqlcgen.GetRemoteFilesystemByIdentityParams{
		Protocol: binding.Protocol,
		Uri:      binding.URI,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Resource{}, false, nil
	}
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}

	stored, err := filesystemRecord(filesystemRow(row))
	if err != nil {
		return storage.Resource{}, false, err
	}
	resource := storage.Resource{Filesystem: &stored, Tags: map[string]string{}, Attributes: stored.Attributes}
	if err := addRoot(ctx, queries, resource.ID(), &resource); err != nil {
		return storage.Resource{}, false, err
	}

	return resource, true, nil
}

func insertRemoteFilesystem(ctx context.Context, queries *sqlcgen.Queries, addition storage.RemoteFilesystemAddition) error {
	record := addition.Record
	if record.Slug == nil || *record.Slug == "" {
		return errors.New("sqlite: remote filesystem requires a slug")
	}
	slug := *record.Slug
	if conflict, ok := slugConflict(ctx, queries, slug); ok {
		return conflict
	}
	settings, err := storage.EncodeRemoteFilesystemSettings(record.Remote.Options)
	if err != nil {
		return err
	}

	attrs := addition.Attributes
	if attrs == nil {
		attrs = record.Attributes
	}
	encodedAttrs, err := encodeStorageAttributes(attrs)
	if err != nil {
		return err
	}

	result, err := queries.InsertRemoteFilesystemResource(ctx, sqlcgen.InsertRemoteFilesystemResourceParams{
		StorageID:          record.ID[:],
		Slug:               slug,
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		Attributes:         encodedAttrs,
		CreatedAt:          formatTime(record.CreatedAt),
		UpdatedAt:          formatTime(record.UpdatedAt),
	})
	if err != nil {
		return nameConflict(ctx, queries, slug, err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return classify(err)
	}
	if err := queries.InsertRemoteFilesystemBinding(ctx, sqlcgen.InsertRemoteFilesystemBindingParams{
		StoragePk: storagePK,
		Protocol:  record.Remote.Protocol,
		Uri:       record.Remote.URI,
		Settings:  settings,
		Reader:    string(record.Remote.Reader.OrServer()),
	}); err != nil {
		return classify(err)
	}

	var description any
	if addition.Description != nil {
		description = *addition.Description
	}
	if err := queries.InsertEmptyRegisteredPath(ctx, sqlcgen.InsertEmptyRegisteredPathParams{
		StoragePk:    storagePK,
		Description:  description,
		RegisteredAt: formatTime(record.CreatedAt),
		UpdatedAt:    formatTime(record.UpdatedAt),
	}); err != nil {
		return classify(err)
	}

	for _, key := range slices.Sorted(maps.Keys(addition.Tags)) {
		if err := queries.InsertStorageRootTag(ctx, sqlcgen.InsertStorageRootTagParams{
			StoragePk: storagePK,
			Key:       key,
			Value:     addition.Tags[key],
		}); err != nil {
			return classify(err)
		}
	}

	return nil
}

func changeRemoteFilesystemBinding(ctx context.Context, queries *sqlcgen.Queries, changed storage.FilesystemRecord, stamp string) error {
	settings, err := storage.EncodeRemoteFilesystemSettings(changed.Remote.Options)
	if err != nil {
		return err
	}
	written, err := queries.SetRemoteFilesystemBinding(ctx, sqlcgen.SetRemoteFilesystemBindingParams{
		Settings:  settings,
		Reader:    string(changed.Remote.Reader.OrServer()),
		StorageID: changed.ID[:],
	})
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return errors.New("update storage: the remote filesystem binding was not found")
	}
	return classify(queries.TouchFilesystem(ctx, sqlcgen.TouchFilesystemParams{
		UpdatedAt: stamp,
		StorageID: changed.ID[:],
	}))
}
