// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// ListBuckets returns Buckets in stable slug order.
func (store *Store) ListBuckets(ctx context.Context) ([]storage.BucketRecord, error) {
	rows, err := sqlcgen.New(store.db).ListBuckets(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := make([]storage.BucketRecord, 0, len(rows))
	for _, row := range rows {
		record, err := bucketRecord(bucketRow(row))
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, nil
}

// GetBucketBySlug finds one Bucket by slug.
func (store *Store) GetBucketBySlug(ctx context.Context, slug string) (storage.BucketRecord, error) {
	row, err := sqlcgen.New(store.db).GetBucketBySlug(ctx, slug)
	if err != nil {
		return storage.BucketRecord{}, bucketRecordError(err)
	}
	return bucketRecord(bucketRow(row))
}

// GetBucketByID finds one Bucket by its 12-byte ID payload.
func (store *Store) GetBucketByID(ctx context.Context, id extid.Payload) (storage.BucketRecord, error) {
	row, err := sqlcgen.New(store.db).GetBucketByID(ctx, id[:])
	if err != nil {
		return storage.BucketRecord{}, bucketRecordError(err)
	}
	return bucketRecord(bucketRow(row))
}

// bucketRow is one Bucket and its binding as every Bucket query selects them.
type bucketRow = sqlcgen.GetBucketByIDRow

func bucketRecord(row bucketRow) (storage.BucketRecord, error) {
	if len(row.StorageID) != len(extid.Payload{}) {
		return storage.BucketRecord{}, errors.New("database contains invalid bucket ID")
	}
	bucketProvider := storage.BucketProvider(row.Provider)
	createdAt, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil {
		return storage.BucketRecord{}, fmt.Errorf("parse bucket creation time: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, row.UpdatedAt)
	if err != nil {
		return storage.BucketRecord{}, fmt.Errorf("parse bucket update time: %w", err)
	}

	record := storage.BucketRecord{Provider: bucketProvider, Namespace: row.Namespace, Name: row.BucketName}
	if err := storage.DecodeBucketSettings(&record, []byte(row.Settings)); err != nil {
		return storage.BucketRecord{}, err
	}

	account, err := joinedCloudAccount(row.CloudAccountID, row.CloudAccountSettings, bucketProvider)
	if err != nil {
		return storage.BucketRecord{}, err
	}
	inventoryID, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.BucketRecord{}, err
	}
	attributes, err := decodeStorageAttributes(row.Attributes)
	if err != nil {
		return storage.BucketRecord{}, err
	}

	copy(record.ID[:], row.StorageID)
	record.InventoryID = inventoryID
	record.HierarchicalNamespace = boolOf(row.HierarchicalNamespace)
	record.Slug = row.Slug
	record.CloudAccount, record.CloudAccountAWSProfile = account.id, account.awsProfile
	record.LiveListing = row.LiveListing == 1
	record.Reader = storage.BucketReader(row.Reader)
	record.InventoryRetention = storage.InventoryRetention(row.InventoryRetention)
	record.Attributes = attributes
	record.CreatedAt, record.UpdatedAt = createdAt, updatedAt

	return record, nil
}

// changeBucketBinding writes the Bucket's settings and advances its update time.
func changeBucketBinding(ctx context.Context, queries *sqlcgen.Queries, changed storage.BucketRecord, stamp string) error {
	if err := setBucketBinding(ctx, queries, changed); err != nil {
		return err
	}

	return classify(queries.TouchBucket(ctx, sqlcgen.TouchBucketParams{UpdatedAt: stamp, StorageID: changed.ID[:]}))
}

// setBucketBinding replaces a Bucket's settings and cloud account.
func setBucketBinding(ctx context.Context, queries *sqlcgen.Queries, record storage.BucketRecord) error {
	account, err := cloudAccountOf(ctx, queries, record)
	if err != nil {
		return err
	}
	settings, err := storage.EncodeBucketSettings(record)
	if err != nil {
		return err
	}

	written, err := queries.SetBucketBinding(ctx, sqlcgen.SetBucketBindingParams{
		CloudAccountPk: account.pk,
		Settings:       string(settings),
		Reader:         string(record.Reader.OrServer()),
		StorageID:      record.ID[:],
	})
	if err != nil {
		return classify(err)
	}
	if written == 0 {
		return storage.ErrBucketNotFound
	}

	return nil
}

func bucketRecordError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrBucketNotFound
	}
	return classify(err)
}

// sqliteBool is a non-null boolean column's stored integer.
func sqliteBool(value bool) int64 {
	if value {
		return 1
	}

	return 0
}

func equalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}
