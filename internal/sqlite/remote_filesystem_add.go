// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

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
	recorded, found, err := store.remoteFilesystemAtIdentity(ctx, queries, *addition.Record.Remote)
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
	added, found, err := store.remoteFilesystemAtIdentity(ctx, queries, *addition.Record.Remote)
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

func (store *Store) remoteFilesystemAtIdentity(ctx context.Context, queries *sqlcgen.Queries, binding storage.RemoteFilesystemBinding) (storage.Resource, bool, error) {
	storageID, err := queries.GetRemoteFilesystemIDByIdentity(ctx, sqlcgen.GetRemoteFilesystemIDByIdentityParams{
		Protocol: binding.Protocol,
		Uri:      binding.URI,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Resource{}, false, nil
	}
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}

	row, err := queries.GetFilesystemByID(ctx, storageID)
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
	if err := store.addInventoryHandle(ctx, queries, &resource); err != nil {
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
	settings, err := encodeRemoteFilesystemSettings(record.Remote.Options)
	if err != nil {
		return err
	}
	encodedAttrs, err := storage.EncodeAttributesJSON(record.Attributes)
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

	return insertStorageRoot(ctx, queries, storagePK, addition.Description, addition.Tags, record.CreatedAt, record.UpdatedAt)
}

func changeRemoteFilesystemBinding(ctx context.Context, queries *sqlcgen.Queries, changed storage.FilesystemRecord, stamp string) error {
	settings, err := encodeRemoteFilesystemSettings(changed.Remote.Options)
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
	if written == 0 {
		return storage.ErrStorageNotFound
	}
	return classify(queries.TouchFilesystem(ctx, sqlcgen.TouchFilesystemParams{
		UpdatedAt: stamp,
		StorageID: changed.ID[:],
	}))
}

func encodeRemoteFilesystemSettings(options map[string]string) (string, error) {
	if len(options) == 0 {
		return "{}", nil
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return "", fmt.Errorf("encode remote filesystem settings: %w", err)
	}
	return string(encoded), nil
}

func decodeRemoteFilesystemSettings(raw []byte) (map[string]string, error) {
	if len(raw) == 0 || string(raw) == "{}" {
		return nil, nil
	}
	var options map[string]string
	if err := json.Unmarshal(raw, &options); err != nil {
		return nil, fmt.Errorf("decode remote filesystem settings: %w", err)
	}
	if len(options) == 0 {
		return nil, nil
	}
	return options, nil
}

func decodeRemoteFilesystemBinding(protocol, uri, settings, reader sql.NullString) (storage.RemoteFilesystemBinding, error) {
	if !uri.Valid || uri.String == "" {
		return storage.RemoteFilesystemBinding{}, errors.New("database contains a remote filesystem without a URI")
	}
	options, err := decodeRemoteFilesystemSettings([]byte(settings.String))
	if err != nil {
		return storage.RemoteFilesystemBinding{}, err
	}
	return storage.RemoteFilesystemBinding{
		Protocol: protocol.String,
		URI:      uri.String,
		Options:  options,
		Reader:   storage.BucketReader(reader.String).OrServer(),
	}, nil
}
