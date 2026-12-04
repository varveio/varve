// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// cloudAccountSettings is the JSON object a cloud account stores in its
// settings column. An absent key is no value; no key is ever null.
type cloudAccountSettings struct {
	AWSProfile *string `json:"aws_profile,omitempty"`
}

// AddCloudAccount settles in one transaction which cloud account a request
// to add one is about, and stores it when it is new. decide gets every
// recorded cloud account in slug order and returns the one the request is
// about, with create true for a new one to store; an error from decide
// stores nothing.
func (store *Store) AddCloudAccount(ctx context.Context, decide func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error)) (storage.CloudAccountRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.CloudAccountRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	accounts, err := listCloudAccounts(ctx, queries)
	if err != nil {
		return storage.CloudAccountRecord{}, false, err
	}
	record, create, err := decide(accounts)
	if err != nil {
		return storage.CloudAccountRecord{}, false, err
	}
	if !create {
		return record, false, nil
	}

	if err := insertCloudAccount(ctx, queries, record); err != nil {
		return storage.CloudAccountRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.CloudAccountRecord{}, false, classify(err)
	}

	return record, true, nil
}

// ListCloudAccounts returns the cloud accounts in slug order.
func (store *Store) ListCloudAccounts(ctx context.Context) ([]storage.CloudAccountRecord, error) {
	return listCloudAccounts(ctx, sqlcgen.New(store.db))
}

// GetCloudAccountByID finds one cloud account by its 12-byte ID payload.
func (store *Store) GetCloudAccountByID(ctx context.Context, id extid.Payload) (storage.CloudAccountRecord, error) {
	row, err := sqlcgen.New(store.db).GetCloudAccountByID(ctx, id[:])
	if err != nil {
		return storage.CloudAccountRecord{}, cloudAccountError(err)
	}

	return cloudAccountRecord(row.CloudAccount, row.BucketCount)
}

// GetCloudAccountBySlug finds one cloud account by its slug, or reports
// storage.ErrCloudAccountNotFound.
func (store *Store) GetCloudAccountBySlug(ctx context.Context, slug string) (storage.CloudAccountRecord, error) {
	row, err := sqlcgen.New(store.db).GetCloudAccountBySlug(ctx, slug)
	if err != nil {
		return storage.CloudAccountRecord{}, cloudAccountError(err)
	}

	return cloudAccountRecord(row.CloudAccount, row.BucketCount)
}

// EditCloudAccount applies edit to the cloud account ref names, resolved
// in the same transaction, and returns what it stored. edit gets its own
// copy of the cloud account and every recorded cloud account in slug
// order, itself included. A result equal to what is stored writes nothing
// and keeps the update time; any other is written with the update time
// now. A change to its ID or provider is refused, and one that is not
// recorded is storage.ErrCloudAccountNotFound.
func (store *Store) EditCloudAccount(ctx context.Context, ref storage.CloudAccountRef, now time.Time, edit func(current storage.CloudAccountRecord, accounts []storage.CloudAccountRecord) (storage.CloudAccountRecord, error)) (storage.CloudAccountRecord, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.CloudAccountRecord{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	row, bucketCount, err := cloudAccountRow(ctx, queries, ref)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	current, err := cloudAccountRecord(row, bucketCount)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	// A second read of the row shares no pointer with current.
	proposed, err := cloudAccountRecord(row, bucketCount)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	accounts, err := listCloudAccounts(ctx, queries)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}

	changed, err := edit(proposed, accounts)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	if changed.ID != current.ID || changed.Provider != current.Provider {
		return storage.CloudAccountRecord{}, errors.New("edit cloud account: its ID and provider do not change")
	}
	if sameCloudAccountRecord(changed, current) {
		return current, nil
	}

	changed.BucketCount = current.BucketCount
	changed.CreatedAt = current.CreatedAt
	changed.UpdatedAt = now
	if err := setCloudAccount(ctx, queries, changed); err != nil {
		return storage.CloudAccountRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return storage.CloudAccountRecord{}, classify(err)
	}

	return changed, nil
}

// RemoveCloudAccount deletes, in one transaction, the row of the cloud
// account ref names, resolved in that transaction, and nothing else, once
// check allows it, and returns the cloud account as it was. An error from
// check deletes nothing.
func (store *Store) RemoveCloudAccount(ctx context.Context, ref storage.CloudAccountRef, check func(account storage.CloudAccountRecord) error) (storage.CloudAccountRecord, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.CloudAccountRecord{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	row, bucketCount, err := cloudAccountRow(ctx, queries, ref)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	record, err := cloudAccountRecord(row, bucketCount)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}
	if err := check(record); err != nil {
		return storage.CloudAccountRecord{}, err
	}

	if _, err := queries.DeleteCloudAccount(ctx, row.CloudAccountID); err != nil {
		return storage.CloudAccountRecord{}, classify(err)
	}
	if err := tx.Commit(); err != nil {
		return storage.CloudAccountRecord{}, classify(err)
	}

	return record, nil
}

// cloudAccountRow reads the row of the cloud account ref names, and the
// number of Buckets that belong to it, through queries; one that is not
// recorded is storage.ErrCloudAccountNotFound.
func cloudAccountRow(ctx context.Context, queries *sqlcgen.Queries, ref storage.CloudAccountRef) (sqlcgen.CloudAccount, int64, error) {
	if ref.Slug != "" {
		row, err := queries.GetCloudAccountBySlug(ctx, ref.Slug)
		if err != nil {
			return sqlcgen.CloudAccount{}, 0, cloudAccountError(err)
		}
		return row.CloudAccount, row.BucketCount, nil
	}

	row, err := queries.GetCloudAccountByID(ctx, ref.ID[:])
	if err != nil {
		return sqlcgen.CloudAccount{}, 0, cloudAccountError(err)
	}

	return row.CloudAccount, row.BucketCount, nil
}

// listCloudAccounts reads every cloud account in slug order.
func listCloudAccounts(ctx context.Context, queries *sqlcgen.Queries) ([]storage.CloudAccountRecord, error) {
	rows, err := queries.ListCloudAccounts(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := make([]storage.CloudAccountRecord, 0, len(rows))
	for _, row := range rows {
		record, err := cloudAccountRecord(row.CloudAccount, row.BucketCount)
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}

	return result, nil
}

// insertCloudAccount stores a new cloud account. A provider this binary does
// not know, which the schema leaves open, is refused. A slug, or a provider
// and provider account ID, that another cloud account has is
// storage.ErrCloudAccountConflict.
func insertCloudAccount(ctx context.Context, queries *sqlcgen.Queries, record storage.CloudAccountRecord) error {
	if !record.Provider.Known() {
		return fmt.Errorf("insert cloud account: unknown provider %q", record.Provider)
	}

	settings, tags, err := cloudAccountColumns(record)
	if err != nil {
		return err
	}

	err = queries.InsertCloudAccount(ctx, sqlcgen.InsertCloudAccountParams{
		CloudAccountID:    record.ID[:],
		Slug:              record.Slug,
		Name:              record.Name,
		Provider:          string(record.Provider),
		ProviderAccountID: optionalText(record.ProviderAccountID),
		Settings:          settings,
		Description:       accountDescription(record.Description),
		Tags:              tags,
		CreatedAt:         formatTime(record.CreatedAt),
		UpdatedAt:         formatTime(record.UpdatedAt),
	})
	if isConstraint(err) {
		return storage.ErrCloudAccountConflict
	}

	return classify(err)
}

// setCloudAccount writes a stored cloud account's slug, name, provider
// account ID, metadata, settings and update time. A slug, or a provider
// account ID, that another cloud account has is
// storage.ErrCloudAccountConflict.
func setCloudAccount(ctx context.Context, queries *sqlcgen.Queries, record storage.CloudAccountRecord) error {
	settings, tags, err := cloudAccountColumns(record)
	if err != nil {
		return err
	}

	_, err = queries.SetCloudAccount(ctx, sqlcgen.SetCloudAccountParams{
		Slug:              record.Slug,
		Name:              record.Name,
		Description:       accountDescription(record.Description),
		Tags:              tags,
		ProviderAccountID: optionalText(record.ProviderAccountID),
		Settings:          settings,
		UpdatedAt:         formatTime(record.UpdatedAt),
		CloudAccountID:    record.ID[:],
	})
	if isConstraint(err) {
		return storage.ErrCloudAccountConflict
	}

	return classify(err)
}

// cloudAccountColumns encodes a cloud account's settings and tags columns;
// nil tags are stored as none.
func cloudAccountColumns(record storage.CloudAccountRecord) (settings, tags string, err error) {
	settings, err = encodeSettings(cloudAccountSettings{AWSProfile: record.AWSProfile})
	if err != nil {
		return "", "", err
	}
	if record.Tags == nil {
		record.Tags = map[string]string{}
	}
	tags, err = encodeSettings(record.Tags)
	if err != nil {
		return "", "", err
	}

	return settings, tags, nil
}

// sameCloudAccountRecord reports whether two cloud accounts hold the same
// writable values.
func sameCloudAccountRecord(left, right storage.CloudAccountRecord) bool {
	return left.Slug == right.Slug &&
		left.Name == right.Name &&
		equalString(left.ProviderAccountID, right.ProviderAccountID) &&
		equalString(left.AWSProfile, right.AWSProfile) &&
		equalString(left.Description, right.Description) &&
		maps.Equal(left.Tags, right.Tags)
}

// linkedCloudAccount is the cloud account a Bucket's binding refers to: its
// row key for a write, and what a Bucket read carries of it. The zero value
// is no cloud account.
type linkedCloudAccount struct {
	// pk is the cloud_account_pk column's value: nil for none.
	pk         any
	id         *extid.Payload
	awsProfile *string
}

// cloudAccountOf finds the cloud account bucket is to refer to, or none when
// it names none. One that is not recorded is storage.ErrCloudAccountNotFound,
// and one the Bucket cannot belong to is storage.ErrCloudAccountMismatch.
func cloudAccountOf(ctx context.Context, queries *sqlcgen.Queries, bucket storage.BucketRecord) (linkedCloudAccount, error) {
	if bucket.CloudAccount == nil {
		return linkedCloudAccount{}, nil
	}

	row, err := queries.GetCloudAccountByID(ctx, bucket.CloudAccount[:])
	if err != nil {
		return linkedCloudAccount{}, cloudAccountError(err)
	}
	record, err := cloudAccountRecord(row.CloudAccount, row.BucketCount)
	if err != nil {
		return linkedCloudAccount{}, err
	}
	if err := storage.ValidateBucketCloudAccount(bucket, record); err != nil {
		return linkedCloudAccount{}, err
	}

	return linkedCloudAccount{pk: row.CloudAccount.CloudAccountPk, id: &record.ID, awsProfile: record.AWSProfile}, nil
}

// joinedCloudAccount reads the cloud account columns a Bucket query joins:
// both null for a Bucket with none. A Bucket of a provider this binary does
// not know carries only the account's ID.
func joinedCloudAccount(rawID []byte, settings sql.NullString, bucket storage.BucketProvider) (linkedCloudAccount, error) {
	if rawID == nil && !settings.Valid {
		return linkedCloudAccount{}, nil
	}
	if len(rawID) != len(extid.Payload{}) || !settings.Valid {
		return linkedCloudAccount{}, errors.New("database contains invalid cloud account")
	}
	var id extid.Payload
	copy(id[:], rawID)
	if !bucket.Known() {
		return linkedCloudAccount{id: &id}, nil
	}

	// The account may have a setting that this binary does not know; the
	// Bucket reads only its profile.
	decoded, _, err := decodeCloudAccountSettings(settings.String)
	if err != nil {
		return linkedCloudAccount{}, err
	}

	return linkedCloudAccount{id: &id, awsProfile: decoded.AWSProfile}, nil
}

func cloudAccountRecord(row sqlcgen.CloudAccount, bucketCount int64) (storage.CloudAccountRecord, error) {
	if len(row.CloudAccountID) != len(extid.Payload{}) {
		return storage.CloudAccountRecord{}, errors.New("database contains invalid cloud account ID")
	}
	provider := storage.CloudProvider(row.Provider)
	var providerAccountID *string
	if row.ProviderAccountID != nil {
		value, ok := nullableString(row.ProviderAccountID)
		if !ok {
			return storage.CloudAccountRecord{}, errors.New("database contains invalid provider account ID")
		}
		providerAccountID = &value
	}
	// Only this binary's providers have settings it can read; an account
	// of another is read without them, which are never decoded.
	var settings cloudAccountSettings
	var unread bool
	if provider.Known() {
		var err error
		settings, unread, err = decodeCloudAccountSettings(row.Settings)
		if err != nil {
			return storage.CloudAccountRecord{}, err
		}
	}
	var tags map[string]string
	if err := decodeObject(row.Tags, &tags); err != nil {
		return storage.CloudAccountRecord{}, fmt.Errorf("database contains invalid cloud account tags: %w", err)
	}
	var description *string
	if row.Description.Valid {
		description = &row.Description.String
	}
	createdAt, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil {
		return storage.CloudAccountRecord{}, fmt.Errorf("parse cloud account creation time: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, row.UpdatedAt)
	if err != nil {
		return storage.CloudAccountRecord{}, fmt.Errorf("parse cloud account update time: %w", err)
	}

	var id extid.Payload
	copy(id[:], row.CloudAccountID)
	return storage.CloudAccountRecord{
		ID:                id,
		Slug:              row.Slug,
		Name:              row.Name,
		Description:       description,
		Tags:              tags,
		BucketCount:       bucketCount,
		Provider:          provider,
		ProviderAccountID: providerAccountID,
		AWSProfile:        settings.AWSProfile,
		UnreadSettings:    unread,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	}, nil
}

// decodeCloudAccountSettings reads a cloud account's stored settings. A
// setting this binary does not know, which a newer binary wrote, is passed
// over, and unread reports it.
func decodeCloudAccountSettings(stored string) (settings cloudAccountSettings, unread bool, err error) {
	unread, err = decodeSettings(stored, &settings)
	if err != nil {
		return cloudAccountSettings{}, false, fmt.Errorf("database contains invalid cloud account settings: %w", err)
	}

	return settings, unread, nil
}

func cloudAccountError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrCloudAccountNotFound
	}

	return classify(err)
}

func accountDescription(description *string) sql.NullString {
	if description == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *description, Valid: true}
}
