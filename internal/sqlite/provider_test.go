// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestWritersRefuseAnUnknownProvider writes a Bucket and a cloud account of
// a provider this binary does not know straight to the store, each way the
// store adds one, and finds each refused and nothing stored: the schema
// leaves the provider open, so the store is what keeps it closed.
func TestWritersRefuseAnUnknownProvider(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	// No settings, and a namespace an S3 Bucket could have: every other
	// check of the store passes, so only the provider is at fault.
	bucket := storage.BucketRecord{
		ID:        extid.Payload{4},
		Slug:      "archive",
		Provider:  "r2",
		Namespace: "aws",
		Name:      "example-archive",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, _, err := store.CreateBucket(ctx, bucket); err == nil {
		t.Error("CreateBucket stored a Bucket of provider r2")
	}
	_, _, err := store.AddBucket(ctx, storage.BucketAddition{
		Record: bucket,
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	})
	if err == nil {
		t.Error("AddBucket stored a Bucket of provider r2")
	}

	account := storage.CloudAccountRecord{
		ID:        extid.Payload{5},
		Slug:      "lab-oci",
		Name:      "lab-oci",
		Provider:  "oci",
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, _, err = store.AddCloudAccount(ctx, func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		return account, true, nil
	})
	if err == nil {
		t.Error("AddCloudAccount stored a cloud account of provider oci")
	}

	buckets, err := store.ListBuckets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := store.ListCloudAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 0 || len(accounts) != 0 {
		t.Errorf("store holds %+v and %+v after the refusals", buckets, accounts)
	}
}

// TestAListingOfAnUnknownProviderIsNotListable reads, as createInventory
// does before a listing starts, the listing binding of a Bucket a newer
// binary gave a provider this binary does not know: it is
// STORAGE_NOT_LISTABLE naming the Bucket and the provider as stored.
func TestAListingOfAnUnknownProviderIsNotListable(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	region := "eu-west-1"
	bucket := storage.BucketRecord{
		ID:           extid.Payload{4},
		Slug:         "archive",
		Provider:     storage.BucketProviderGCS,
		Namespace:    "gcs",
		Name:         "example-archive",
		Region:       &region,
		LocationType: stringPointer("region"),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if _, _, err := store.CreateBucket(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE bucket_bindings SET provider = 'r2'"); err != nil {
		t.Fatal(err)
	}

	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}
	_, err := store.InventoryListingBinding(ctx, id)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotListable || failure.Details()["protocol"] != "r2" || failure.Details()["storage_id"] != id.String() {
		t.Fatalf("listing binding = %v, want STORAGE_NOT_LISTABLE for r2", err)
	}
}

// linkedS3Bucket stores an AWS cloud account with the profile lab and an S3
// Bucket that belongs to it, and returns the Bucket's ID.
func linkedS3Bucket(t *testing.T, store *Store) extid.StorageID {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	account := storage.CloudAccountRecord{
		ID:         extid.Payload{5},
		Slug:       "lab-aws",
		Name:       "lab-aws",
		Provider:   storage.CloudProviderAWS,
		AWSProfile: stringPointer("lab"),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	bucket := storage.BucketRecord{
		ID:           extid.Payload{4},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "example-archive",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: new(false),
		CloudAccount: &account.ID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	addTestBucket(t, store, bucket)

	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}
}

// TestASettingIsReadOnlyByItsExactName stores, beside each known setting, a
// key that differs from it only in case, as a newer binary could write: the
// known setting is read, and the other key is a setting this binary does
// not know, so the record is one this binary does not change.
func TestASettingIsReadOnlyByItsExactName(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	linkedS3Bucket(t, store)
	statements := []string{
		`UPDATE bucket_bindings SET settings = json_set(settings, '$.REGION', 'eu-west-1')`,
		`UPDATE cloud_accounts SET settings = json_set(settings, '$.AWS_PROFILE', 'nightly')`,
	}
	for _, statement := range statements {
		if _, err := store.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	buckets, err := store.ListBuckets(ctx)
	if err != nil || len(buckets) != 1 {
		t.Fatalf("list buckets = %+v, %v", buckets, err)
	}
	bucket := buckets[0]
	if *bucket.Region != "us-east-1" || !bucket.UnreadSettings || *bucket.CloudAccountAWSProfile != "lab" {
		t.Errorf("bucket region %q, unread %t, account profile %q; want us-east-1, true, lab", *bucket.Region, bucket.UnreadSettings, *bucket.CloudAccountAWSProfile)
	}
	accounts, err := store.ListCloudAccounts(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("list cloud accounts = %+v, %v", accounts, err)
	}
	if *accounts[0].AWSProfile != "lab" || !accounts[0].UnreadSettings {
		t.Errorf("account profile %q, unread %t; want lab, true", *accounts[0].AWSProfile, accounts[0].UnreadSettings)
	}
}

// TestAnUnknownSettingRefusesOnlyALiveRead reads the bindings of an S3
// Bucket whose cloud account has a setting this binary does not know, and
// then of one that has such a setting itself. The account's setting stops
// nothing: the Bucket is read with the account's profile. The Bucket's
// own refuses a live read with STORAGE_NOT_LISTABLE, and its inventory is
// still read.
func TestAnUnknownSettingRefusesOnlyALiveRead(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := linkedS3Bucket(t, store)
	if _, err := store.db.ExecContext(ctx, `UPDATE cloud_accounts SET settings = json_set(settings, '$.role_session', 'nightly')`); err != nil {
		t.Fatal(err)
	}

	binding, err := store.InventoryListingBinding(ctx, id)
	if err != nil {
		t.Fatalf("listing binding with an unknown account setting = %v", err)
	}
	if bucket, _ := binding.Bucket(); bucket.AWSProfile == nil || *bucket.AWSProfile != "lab" {
		t.Errorf("listing binding profile = %v, want lab", bucket.AWSProfile)
	}

	if _, err := store.db.ExecContext(ctx, `UPDATE bucket_bindings SET settings = json_set(settings, '$.jurisdiction', 'eu')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InventoryAttachmentBinding(ctx, id); err != nil {
		t.Errorf("inventory binding with an unknown setting = %v", err)
	}
	_, err = store.InventoryListingBinding(ctx, id)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotListable || failure.Details()["protocol"] != "s3" {
		t.Errorf("listing binding with an unknown setting = %v, want STORAGE_NOT_LISTABLE for s3", err)
	}
}

// TestABucketOfAnUnknownProviderIsReadWithWhatEveryBucketHas gives a
// Bucket and its cloud account providers this binary does not know, the
// empty one among them, and settings it could not read for a provider it
// knows. The Bucket is read with its provider as stored, its account's ID
// and whether it is read anonymously, and the account with its provider.
func TestABucketOfAnUnknownProviderIsReadWithWhatEveryBucketHas(t *testing.T) {
	for _, providers := range [][2]string{{"r2", "oci"}, {"", ""}} {
		ctx := t.Context()
		store := testStore(t)
		linkedS3Bucket(t, store)
		statements := []string{
			`UPDATE bucket_bindings SET provider = ?, settings = '{"anonymous": true, "jurisdiction": "eu"}'`,
			`UPDATE cloud_accounts SET provider = ?, settings = '{"aws_profile": {"kind": "sso"}}'`,
		}
		for i, statement := range statements {
			if _, err := store.db.ExecContext(ctx, statement, providers[i]); err != nil {
				t.Fatal(err)
			}
		}

		buckets, err := store.ListBuckets(ctx)
		if err != nil || len(buckets) != 1 {
			t.Fatalf("providers %q: list buckets = %+v, %v", providers, buckets, err)
		}
		bucket := buckets[0]
		if string(bucket.Provider) != providers[0] || !bucket.Anonymous || bucket.CloudAccount == nil || *bucket.CloudAccount != (extid.Payload{5}) {
			t.Errorf("providers %q: bucket = %+v, want its provider as stored, anonymous and account 5", providers, bucket)
		}
		accounts, err := store.ListCloudAccounts(ctx)
		if err != nil || len(accounts) != 1 || string(accounts[0].Provider) != providers[1] {
			t.Errorf("providers %q: list cloud accounts = %+v, %v", providers, accounts, err)
		}
	}
}
