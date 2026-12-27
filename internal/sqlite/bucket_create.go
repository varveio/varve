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

// AddBucket adds a Bucket, its binding and its root with the root's
// description and tags in one transaction, and answers it read back with
// true. When the record holds a Bucket of the same provider, namespace and
// name it adds nothing and answers that Bucket with false, unless
// addition.Repeat refuses it. A slug another machine, Filesystem or Bucket
// has is a *storage.SlugConflictError.
func (store *Store) AddBucket(ctx context.Context, addition storage.BucketAddition) (storage.Resource, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	recorded, found, err := bucketAtIdentity(ctx, queries, addition.Record)
	if err != nil {
		return storage.Resource{}, false, err
	}
	if found {
		if err := addition.Repeat(recorded); err != nil {
			return storage.Resource{}, false, err
		}
		return recorded, false, nil
	}
	if err := addition.Admit(); err != nil {
		return storage.Resource{}, false, err
	}

	if err := insertBucket(ctx, queries, addition); err != nil {
		return storage.Resource{}, false, err
	}
	added, found, err := bucketAtIdentity(ctx, queries, addition.Record)
	if err != nil {
		return storage.Resource{}, false, err
	}
	if !found {
		return storage.Resource{}, false, errors.New("the bucket is not recorded after its insert")
	}

	if err := tx.Commit(); err != nil {
		return storage.Resource{}, false, classify(err)
	}

	return added, true, nil
}

// bucketAtIdentity reads the Bucket recorded at record's provider, namespace
// and name with its root, reporting false when there is none.
func bucketAtIdentity(ctx context.Context, queries *sqlcgen.Queries, record storage.BucketRecord) (storage.Resource, bool, error) {
	row, err := queries.GetBucketByIdentity(ctx, sqlcgen.GetBucketByIdentityParams{
		Provider:   string(record.Provider),
		Namespace:  record.Namespace,
		BucketName: record.Name,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Resource{}, false, nil
	}
	if err != nil {
		return storage.Resource{}, false, classify(err)
	}

	stored, err := bucketRecord(bucketRow(row))
	if err != nil {
		return storage.Resource{}, false, err
	}
	resource := storage.Resource{Bucket: &stored, Tags: map[string]string{}, Attributes: stored.Attributes}
	if err := addRoot(ctx, queries, resource.ID(), &resource); err != nil {
		return storage.Resource{}, false, err
	}

	return resource, true, nil
}

// insertBucket writes a new Bucket's resource row, binding and root.
func insertBucket(ctx context.Context, queries *sqlcgen.Queries, addition storage.BucketAddition) error {
	record := addition.Record
	if conflict, ok := slugConflict(ctx, queries, record.Slug); ok {
		return conflict
	}
	settings, err := storage.EncodeBucketSettings(record)
	if err != nil {
		return err
	}
	account, err := cloudAccountOf(ctx, queries, record)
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

	result, err := queries.InsertBucketResource(ctx, sqlcgen.InsertBucketResourceParams{
		StorageID:          record.ID[:],
		Slug:               record.Slug,
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		Attributes:         encodedAttrs,
		CreatedAt:          formatTime(record.CreatedAt),
		UpdatedAt:          formatTime(record.UpdatedAt),
	})
	if err != nil {
		return classify(err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return classify(err)
	}
	if err := queries.InsertBucketBinding(ctx, sqlcgen.InsertBucketBindingParams{
		StoragePk:      storagePK,
		Provider:       string(record.Provider),
		Namespace:      record.Namespace,
		BucketName:     record.Name,
		CloudAccountPk: account.pk,
		Settings:       string(settings),
		Reader:         string(record.Reader.OrServer()),
	}); err != nil {
		return classify(err)
	}

	return insertBucketRoot(ctx, queries, storagePK, addition)
}

// insertBucketRoot writes a new Bucket's root with its description and tags.
func insertBucketRoot(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, addition storage.BucketAddition) error {
	var description any
	if addition.Description != nil {
		description = *addition.Description
	}
	if err := queries.InsertEmptyRegisteredPath(ctx, sqlcgen.InsertEmptyRegisteredPathParams{
		StoragePk:    storagePK,
		Description:  description,
		RegisteredAt: formatTime(addition.Record.CreatedAt),
		UpdatedAt:    formatTime(addition.Record.UpdatedAt),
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
