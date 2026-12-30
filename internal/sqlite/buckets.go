// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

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

// bucketRow is one Bucket as every Bucket query selects it.
type bucketRow = sqlcgen.GetBucketByIDRow

// storedProtocol is the name of provider's protocol, which the record
// stores, or the code as it is of one this binary does not know.
func storedProtocol(provider storage.BucketProvider) string {
	if protocol, known := storage.ProtocolOf(provider); known {
		return protocol.Name
	}
	return string(provider)
}

// providerOf is the provider whose protocol the record stores as name.
func providerOf(name string) storage.BucketProvider {
	if protocol, known := storage.ProtocolNamed(name); known {
		return protocol.Provider
	}
	return storage.BucketProvider(name)
}

// bucketSettings are the settings columns of a Bucket's row.
func bucketSettings(options, pricing sql.NullString, anonymous sql.NullInt64) storage.StoredBucketSettings {
	settings := storage.StoredBucketSettings{Options: []byte(options.String), Anonymous: anonymous.Int64 == 1}
	if pricing.Valid {
		settings.Pricing = []byte(pricing.String)
	}
	return settings
}

func bucketRecord(row bucketRow) (storage.BucketRecord, error) {
	stored := row.Storage
	if len(stored.StorageID) != len(extid.Payload{}) {
		return storage.BucketRecord{}, errors.New("database contains invalid bucket ID")
	}

	record := storage.BucketRecord{Provider: providerOf(stored.Protocol.String), Namespace: stored.BucketNamespace.String, Name: stored.BucketName.String}
	if err := storage.DecodeBucketSettings(&record, bucketSettings(stored.Options, stored.PricingSettings, stored.Anonymous)); err != nil {
		return storage.BucketRecord{}, err
	}

	account, err := joinedCloudAccount(row.CloudAccountID, row.AccountSettings, record.Provider)
	if err != nil {
		return storage.BucketRecord{}, err
	}
	inventoryID, err := optionalInventoryID(row.InventoryID)
	if err != nil {
		return storage.BucketRecord{}, err
	}
	attributes, err := decodeStorageAttributes(stored.Attributes)
	if err != nil {
		return storage.BucketRecord{}, err
	}

	copy(record.ID[:], stored.StorageID)
	record.InventoryID = inventoryID
	record.HierarchicalNamespace = boolOf(row.HierarchicalNamespace)
	record.Slug = stored.Slug.String
	record.CloudAccount, record.CloudAccountAWSProfile = account.id, account.awsProfile
	record.LiveListing = stored.LiveListing == 1
	record.Reader = storage.BucketReader(stored.Reader.String)
	record.InventoryRetention = storage.InventoryRetention(stored.InventoryRetention)
	record.Attributes = attributes
	record.CreatedAt, record.UpdatedAt = timeOf(stored.CreatedAt), timeOf(stored.UpdatedAt)

	return record, nil
}

// changeBucket writes a Bucket's settings, reader and cloud account, and
// moves its update time.
func changeBucket(ctx context.Context, queries *sqlcgen.Queries, changed storage.BucketRecord, stamp int64) error {
	account, err := cloudAccountOf(ctx, queries, changed)
	if err != nil {
		return err
	}
	settings, err := storage.EncodeBucketSettings(changed)
	if err != nil {
		return err
	}

	written, err := queries.SetBucketSettings(ctx, sqlcgen.SetBucketSettingsParams{
		CloudAccountPk:  account.pk,
		Options:         storedText(string(settings.Options)),
		PricingSettings: storedPricing(settings.Pricing),
		Anonymous:       storedInt(sqliteBool(settings.Anonymous)),
		Reader:          storedText(string(changed.Reader.OrServer())),
		UpdatedAt:       stamp,
		StorageID:       changed.ID[:],
	})
	if err != nil {
		return classify(err)
	}
	if written == 0 {
		return storage.ErrBucketNotFound
	}

	return nil
}

// storedPricing is the pricing settings' column value, NULL for none.
func storedPricing(pricing []byte) sql.NullString {
	return sql.NullString{String: string(pricing), Valid: pricing != nil}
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
