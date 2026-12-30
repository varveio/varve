// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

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
	recorded, found, err := store.remoteFilesystemAtPlace(ctx, queries, addition.Record.Remote.URI)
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
	added, found, err := store.remoteFilesystemAtPlace(ctx, queries, addition.Record.Remote.URI)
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

func (store *Store) remoteFilesystemAtPlace(ctx context.Context, queries *sqlcgen.Queries, uri string) (storage.Resource, bool, error) {
	row, err := queries.GetRemoteFilesystemAtPlace(ctx, uri)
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
	options, err := storage.EncodeStoredOptions(record.Remote.Options)
	if err != nil {
		return err
	}
	encodedAttrs, err := storage.EncodeAttributesJSON(record.Attributes)
	if err != nil {
		return err
	}

	result, err := queries.InsertStorage(ctx, sqlcgen.InsertStorageParams{
		StorageID:          record.ID[:],
		Slug:               storedText(slug),
		Kind:               kindRemoteFilesystem,
		CreatedAt:          storedTime(record.CreatedAt),
		UpdatedAt:          storedTime(record.UpdatedAt),
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		Attributes:         encodedAttrs,
		FilesystemUri:      storedText(record.Remote.URI),
		Protocol:           storedText(record.Remote.Protocol),
		Options:            storedText(string(options)),
		Reader:             remoteReader(*record.Remote),
	})
	if err != nil {
		return nameConflict(ctx, queries, slug, err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return classify(err)
	}

	return insertStorageRoot(ctx, queries, storagePK, addition.Description, addition.Tags, record.CreatedAt, record.UpdatedAt)
}

// remoteReader is the column for who reads a remote Filesystem: NULL for an
// import-only one, which nobody reads.
func remoteReader(remote storage.RemoteFilesystemBinding) sql.NullString {
	if remote.Protocol == storage.ExternalFilesystemProtocolName {
		return sql.NullString{}
	}
	return storedText(string(remote.Reader.OrServer()))
}

// changeRemoteFilesystem writes a remote Filesystem's options and reader and
// moves its update time.
func changeRemoteFilesystem(ctx context.Context, queries *sqlcgen.Queries, changed storage.FilesystemRecord, stamp int64) error {
	options, err := storage.EncodeStoredOptions(changed.Remote.Options)
	if err != nil {
		return err
	}
	written, err := queries.SetRemoteFilesystemOptions(ctx, sqlcgen.SetRemoteFilesystemOptionsParams{
		Options:   storedText(string(options)),
		Reader:    remoteReader(*changed.Remote),
		UpdatedAt: stamp,
		StorageID: changed.ID[:],
	})
	if err != nil {
		return classify(err)
	}
	if written == 0 {
		return storage.ErrStorageNotFound
	}
	return nil
}

func remoteFilesystemBinding(protocol, uri, options, reader sql.NullString) (storage.RemoteFilesystemBinding, error) {
	decoded, err := storage.DecodeStoredOptions([]byte(options.String))
	if err != nil {
		return storage.RemoteFilesystemBinding{}, err
	}
	return storage.RemoteFilesystemBinding{
		Protocol: protocol.String,
		URI:      uri.String,
		Options:  decoded,
		Reader:   storage.BucketReader(reader.String).OrServer(),
	}, nil
}
