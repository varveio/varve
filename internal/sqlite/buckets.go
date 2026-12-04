// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// CreateBucket atomically inserts a Bucket, its provider binding, and empty
// registration, or returns the Bucket already recorded for the binding when its
// slug, settings and cloud account are the same. A repeat that omits Azure
// pricing keeps the container's recorded pricing.
func (store *Store) CreateBucket(ctx context.Context, record storage.BucketRecord) (storage.BucketRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	settings, err := encodeBucketSettings(record)
	if err != nil {
		return storage.BucketRecord{}, false, err
	}

	queries := sqlcgen.New(tx)
	existing, err := queries.GetBucketByIdentity(ctx, sqlcgen.GetBucketByIdentityParams{
		Provider:   string(record.Provider),
		Namespace:  record.Namespace,
		BucketName: record.Name,
	})
	if err == nil {
		stored, mapErr := bucketRecord(bucketRow(existing))
		if mapErr != nil {
			return storage.BucketRecord{}, false, mapErr
		}
		// An Azure container added again without pricing keeps the
		// pricing the container has in this transaction.
		if record.Provider == storage.BucketProviderAzure && record.Region == nil {
			record.Region, record.AccountKind, record.Redundancy = stored.Region, stored.AccountKind, stored.Redundancy
		}
		if stored.Slug != record.Slug || !storage.SameBucketSettings(stored, record) {
			return storage.BucketRecord{}, false, storage.ErrBucketConflict
		}
		return stored, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storage.BucketRecord{}, false, classify(err)
	}

	account, err := cloudAccountOf(ctx, queries, record)
	if err != nil {
		return storage.BucketRecord{}, false, err
	}

	result, err := queries.InsertBucketResource(ctx, sqlcgen.InsertBucketResourceParams{
		StorageID:          record.ID[:],
		Slug:               record.Slug,
		LiveListing:        sqliteBool(record.LiveListing),
		InventoryRetention: string(cmp.Or(record.InventoryRetention, storage.RetentionTwo)),
		CreatedAt:          formatTime(record.CreatedAt),
		UpdatedAt:          formatTime(record.UpdatedAt),
	})
	if err != nil {
		return store.resolveBucketResourceConflict(ctx, queries, record, err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}
	if err := queries.InsertBucketBinding(ctx, sqlcgen.InsertBucketBindingParams{
		StoragePk:      storagePK,
		Provider:       string(record.Provider),
		Namespace:      record.Namespace,
		BucketName:     record.Name,
		CloudAccountPk: account.pk,
		Settings:       settings,
	}); err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}
	if err := queries.InsertEmptyRegisteredPath(ctx, sqlcgen.InsertEmptyRegisteredPathParams{
		StoragePk:    storagePK,
		RegisteredAt: formatTime(record.CreatedAt),
		UpdatedAt:    formatTime(record.UpdatedAt),
	}); err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}

	row, err := queries.GetBucketByID(ctx, record.ID[:])
	if err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}
	stored, err := bucketRecord(bucketRow(row))
	if err != nil {
		return storage.BucketRecord{}, false, err
	}

	if err := tx.Commit(); err != nil {
		return storage.BucketRecord{}, false, classify(err)
	}
	return stored, true, nil
}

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

// GetBucketByBinding finds the Bucket recorded for one provider binding:
// provider, namespace, and bucket name.
func (store *Store) GetBucketByBinding(ctx context.Context, provider storage.BucketProvider, namespace, name string) (storage.BucketRecord, error) {
	row, err := sqlcgen.New(store.db).GetBucketByIdentity(ctx, sqlcgen.GetBucketByIdentityParams{
		Provider:   string(provider),
		Namespace:  namespace,
		BucketName: name,
	})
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

func (store *Store) resolveBucketResourceConflict(ctx context.Context, queries *sqlcgen.Queries, record storage.BucketRecord, cause error) (storage.BucketRecord, bool, error) {
	if !isConstraint(cause) {
		return storage.BucketRecord{}, false, classify(cause)
	}
	if conflict, ok := slugConflict(ctx, queries, record.Slug); ok {
		return storage.BucketRecord{}, false, conflict
	}
	return storage.BucketRecord{}, false, classify(cause)
}

// bucketRow is one Bucket and its binding as every Bucket query selects them.
type bucketRow = sqlcgen.GetBucketByIDRow

// bucketSettings is the JSON object a Bucket's binding stores in its settings
// column: everything about the Bucket that the database neither enforces nor
// looks a row up by. An absent key is no value; no key is ever null.
type bucketSettings struct {
	Region       *string  `json:"region,omitempty"`
	EndpointURL  *string  `json:"endpoint_url,omitempty"`
	UsePathStyle *bool    `json:"use_path_style,omitempty"`
	AWSProfile   *string  `json:"aws_profile,omitempty"`
	LocationType *string  `json:"location_type,omitempty"`
	DualRegions  []string `json:"dual_regions,omitempty"`
	AccountKind  *string  `json:"account_kind,omitempty"`
	Redundancy   *string  `json:"redundancy,omitempty"`
	// Anonymous is stored only when true: the Bucket is read without
	// credentials.
	Anonymous bool `json:"anonymous,omitempty"`
}

// encodeBucketSettings writes a record's settings as the stored JSON object.
// It refuses a provider this binary does not know, which the schema leaves
// open, and settings a read of the Bucket would reject, so nothing is stored
// that cannot be read back, and an endpoint that is not in its normalized form
// or a namespace its provider and endpoint do not give, so one real bucket has
// one identity.
func encodeBucketSettings(record storage.BucketRecord) (string, error) {
	settings := bucketSettings{
		Region:       record.Region,
		EndpointURL:  record.EndpointURL,
		UsePathStyle: record.UsePathStyle,
		AWSProfile:   record.AWSProfile,
		LocationType: record.LocationType,
		DualRegions:  record.DualRegions,
		AccountKind:  record.AccountKind,
		Redundancy:   record.Redundancy,
		Anonymous:    record.Anonymous,
	}
	if !storage.ValidStoredBucket(record) {
		return "", errors.New("invalid bucket binding")
	}

	return encodeSettings(settings)
}

// encodeSettings writes one settings object as JSON text.
func encodeSettings(settings any) (string, error) {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("encode settings: %w", err)
	}

	return string(encoded), nil
}

// decodeObject reads one stored JSON object into target, refusing anything
// but an object and anything after it.
func decodeObject(stored string, target any) error {
	text := bytes.TrimLeft([]byte(stored), " \t\r\n")
	if len(text) == 0 || text[0] != '{' {
		return errors.New("settings are not a JSON object")
	}

	return json.Unmarshal(text, target)
}

// decodeSettings reads one stored settings object into the struct target
// points to. A key is read only when it is exactly a field's JSON name, as
// this binary writes it; any other key, which a newer binary wrote, is
// passed over, and unread reports it.
func decodeSettings(stored string, target any) (unread bool, err error) {
	var fields map[string]json.RawMessage
	if err := decodeObject(stored, &fields); err != nil {
		return false, err
	}

	declared := settingNames(reflect.TypeOf(target).Elem())
	known := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		if declared[key] {
			known[key] = value
		} else {
			unread = true
		}
	}

	// encoding/json matches a key to a field without regard to case, so
	// only exact names reach it.
	text, err := json.Marshal(known)
	if err != nil {
		return false, err
	}

	return unread, json.Unmarshal(text, target)
}

// settingNames are the JSON names of the fields of the struct settings.
func settingNames(settings reflect.Type) map[string]bool {
	names := make(map[string]bool, settings.NumField())
	for i := range settings.NumField() {
		name, _, _ := strings.Cut(settings.Field(i).Tag.Get("json"), ",")
		names[name] = true
	}

	return names
}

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

	// Only this binary's providers have settings it can read; a Bucket of
	// another is read with only the setting every Bucket has, whether it
	// is read anonymously.
	record := storage.BucketRecord{Provider: bucketProvider, Namespace: row.Namespace, Name: row.BucketName}
	if bucketProvider.Known() {
		record, err = decodeBucketSettings(bucketProvider, row.Namespace, row.BucketName, row.Settings)
	} else {
		record.Anonymous, err = decodeAnonymous(row.Settings)
	}
	if err != nil {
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

	copy(record.ID[:], row.StorageID)
	record.InventoryID = inventoryID
	record.Slug = row.Slug
	record.CloudAccount, record.CloudAccountAWSProfile = account.id, account.awsProfile
	record.LiveListing = row.LiveListing == 1
	record.InventoryRetention = storage.InventoryRetention(row.InventoryRetention)
	record.CreatedAt, record.UpdatedAt = createdAt, updatedAt

	return record, nil
}

// decodeBucketSettings reads the stored settings of a Bucket of provider,
// namespace and name into its record and refuses ones a Bucket of provider
// cannot have (validBucketSettings). A setting this binary does not know,
// which a newer binary wrote, is passed over, and the record's
// UnreadSettings reports it. Every read of a Bucket's settings uses it.
func decodeBucketSettings(provider storage.BucketProvider, namespace, name, stored string) (storage.BucketRecord, error) {
	var settings bucketSettings
	unread, err := decodeSettings(stored, &settings)
	if err != nil {
		return storage.BucketRecord{}, fmt.Errorf("database contains invalid bucket settings: %w", err)
	}
	if !validBucketSettings(provider, settings) {
		return storage.BucketRecord{}, errors.New("database contains invalid bucket binding")
	}

	return storage.BucketRecord{
		Provider:       provider,
		Namespace:      namespace,
		Name:           name,
		Region:         settings.Region,
		EndpointURL:    settings.EndpointURL,
		UsePathStyle:   settings.UsePathStyle,
		AWSProfile:     settings.AWSProfile,
		LocationType:   settings.LocationType,
		DualRegions:    settings.DualRegions,
		AccountKind:    settings.AccountKind,
		Redundancy:     settings.Redundancy,
		Anonymous:      settings.Anonymous,
		UnreadSettings: unread,
	}, nil
}

// decodeAnonymous reads, of a Bucket's stored settings, only whether it is
// read anonymously, the one setting every Bucket has.
func decodeAnonymous(stored string) (bool, error) {
	var settings struct {
		Anonymous bool `json:"anonymous"`
	}
	if _, err := decodeSettings(stored, &settings); err != nil {
		return false, fmt.Errorf("database contains invalid bucket settings: %w", err)
	}

	return settings.Anonymous, nil
}

// validBucketSettings reports whether stored settings are ones a Bucket of
// provider can have: an S3 Bucket has a region and a path style and no GCS
// location, and a GCS Bucket has no S3 setting and a region and location type
// together, with two regions named only by a dual-region. Azure pricing is
// stored as a complete set or omitted. It checks the form a setting is
// stored in, not that the add rule would admit its value.
func validBucketSettings(provider storage.BucketProvider, settings bucketSettings) bool {
	if provider == storage.BucketProviderAzure {
		if settings.EndpointURL != nil || settings.UsePathStyle != nil || settings.AWSProfile != nil || settings.LocationType != nil || settings.DualRegions != nil {
			return false
		}
		if settings.Region == nil && settings.AccountKind == nil && settings.Redundancy == nil {
			return true
		}

		return settings.Region != nil && settings.AccountKind != nil && settings.Redundancy != nil &&
			storage.CanonicalAzurePricing(*settings.Region, *settings.AccountKind, *settings.Redundancy)
	}
	if settings.AccountKind != nil || settings.Redundancy != nil {
		return false
	}
	if provider == storage.BucketProviderS3 {
		return settings.Region != nil && settings.UsePathStyle != nil && settings.LocationType == nil && settings.DualRegions == nil
	}
	if settings.EndpointURL != nil || settings.UsePathStyle != nil || settings.AWSProfile != nil {
		return false
	}
	if (settings.Region == nil) != (settings.LocationType == nil) {
		return false
	}

	return settings.DualRegions == nil || len(settings.DualRegions) == 2 && settings.LocationType != nil && *settings.LocationType == "dual-region"
}

// ChangeBucket applies change to the stored Bucket in one transaction and
// writes its settings, cloud account and live listing where they differ,
// advancing its update time; when nothing differs nothing is written. change
// gets its own copy, so editing it in place is a change. A change to the
// Bucket's identity, endpoint or slug is refused.
func (store *Store) ChangeBucket(ctx context.Context, id extid.Payload, now time.Time, change func(storage.BucketRecord) (storage.BucketRecord, error)) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	row, err := queries.GetBucketByID(ctx, id[:])
	if err != nil {
		return bucketRecordError(err)
	}
	current, err := bucketRecord(bucketRow(row))
	if err != nil {
		return err
	}
	// A second read of the row shares no pointer or slice with current.
	proposed, err := bucketRecord(bucketRow(row))
	if err != nil {
		return err
	}
	changed, err := change(proposed)
	if err != nil {
		return err
	}
	if changed.ID != current.ID || changed.Slug != current.Slug || changed.Provider != current.Provider || changed.Namespace != current.Namespace || changed.Name != current.Name || !equalString(changed.EndpointURL, current.EndpointURL) {
		return errors.New("change bucket: a bucket's identity, endpoint and slug do not change")
	}

	binding := !storage.SameBucketSettings(current, changed)
	listing := changed.LiveListing != current.LiveListing
	if !binding && !listing {
		return nil
	}

	if binding {
		if err := setBucketBinding(ctx, queries, changed); err != nil {
			return err
		}
	}
	if listing {
		err := queries.SetStorageLiveListing(ctx, sqlcgen.SetStorageLiveListingParams{
			LiveListing:  sqliteBool(changed.LiveListing),
			UpdatedAt:    formatTime(now),
			ResourceKind: resourceKind(extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: id}}),
			StorageID:    id[:],
		})
		if err != nil {
			return classify(err)
		}
	}
	if err := queries.TouchBucket(ctx, sqlcgen.TouchBucketParams{UpdatedAt: formatTime(now), StorageID: id[:]}); err != nil {
		return classify(err)
	}

	return classify(tx.Commit())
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
	settings, err := encodeBucketSettings(record)
	if err != nil {
		return err
	}

	written, err := queries.SetBucketBinding(ctx, sqlcgen.SetBucketBindingParams{
		CloudAccountPk: account.pk,
		Settings:       settings,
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

// SetLiveListing stores a Filesystem's or Bucket's live-listing setting. A
// change also advances the resource's update time; the current value changes
// nothing.
func (store *Store) SetLiveListing(ctx context.Context, id extid.StorageID, liveListing bool, now time.Time) error {
	err := sqlcgen.New(store.db).SetStorageLiveListing(ctx, sqlcgen.SetStorageLiveListingParams{
		LiveListing:  sqliteBool(liveListing),
		UpdatedAt:    formatTime(now),
		ResourceKind: resourceKind(id),
		StorageID:    id.Payload[:],
	})
	return classify(err)
}
