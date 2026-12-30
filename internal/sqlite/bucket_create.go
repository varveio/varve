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
	"time"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// AddBucket adds a Bucket and its root with the root's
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
		Protocol:        storedProtocol(record.Provider),
		BucketNamespace: record.Namespace,
		BucketName:      record.Name,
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

// insertBucket writes a new Bucket's row and root.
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
	encodedAttrs, err := storage.EncodeAttributesJSON(attrs)
	if err != nil {
		return err
	}

	result, err := queries.InsertStorage(ctx, sqlcgen.InsertStorageParams{
		StorageID:          record.ID[:],
		Slug:               storedText(record.Slug),
		Kind:               kindBucket,
		CreatedAt:          storedTime(record.CreatedAt),
		UpdatedAt:          storedTime(record.UpdatedAt),
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		Attributes:         encodedAttrs,
		Protocol:           storedText(storedProtocol(record.Provider)),
		Options:            storedText(string(settings.Options)),
		Reader:             storedText(string(record.Reader.OrServer())),
		BucketNamespace:    storedText(record.Namespace),
		BucketName:         storedText(record.Name),
		Anonymous:          storedInt(sqliteBool(settings.Anonymous)),
		CloudAccountPk:     account.pk,
		PricingSettings:    storedPricing(settings.Pricing),
	})
	if err != nil {
		return classify(err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return classify(err)
	}

	return insertStorageRoot(ctx, queries, storagePK, addition.Description, addition.Tags, record.CreatedAt, record.UpdatedAt)
}

// insertStorageRoot writes a new Bucket's or remote Filesystem's root with its
// description and tags.
func insertStorageRoot(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, description *string, tags map[string]string, createdAt, updatedAt time.Time) error {
	var desc any
	if description != nil {
		desc = *description
	}
	if err := queries.InsertEmptyRegisteredPath(ctx, sqlcgen.InsertEmptyRegisteredPathParams{
		StoragePk:    storagePK,
		Description:  desc,
		RegisteredAt: storedTime(createdAt),
		UpdatedAt:    storedTime(updatedAt),
	}); err != nil {
		return classify(err)
	}

	for _, key := range slices.Sorted(maps.Keys(tags)) {
		if err := queries.InsertStorageRootTag(ctx, sqlcgen.InsertStorageRootTagParams{
			StoragePk: storagePK,
			Key:       key,
			Value:     tags[key],
		}); err != nil {
			return classify(err)
		}
	}

	return nil
}
