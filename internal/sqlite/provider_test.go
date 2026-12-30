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
	"github.com/varveio/varve/internal/teststorage"
)

// TestAListingOfAnUnknownProviderIsNotListable reads, as createInventory
// does before a listing starts, the listing binding of a Bucket a newer
// binary gave a provider this binary does not know: it is
// STORAGE_NOT_LISTABLE naming the Bucket and the provider as stored.
func TestAListingOfAnUnknownProviderIsNotListable(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	bucket := storage.BucketRecord{
		ID:        extid.Payload{4},
		Slug:      "archive",
		Provider:  storage.BucketProviderGCS,
		Namespace: "gcs",
		Name:      "example-archive",
		Pricing:   storage.BucketPricing{Location: stringPointer("eu-west-1"), LocationType: stringPointer("region")},
		CreatedAt: now,
		UpdatedAt: now,
	}
	addTestBucket(t, store, bucket)
	teststorage.ChangeIdentity(t, store.db, "UPDATE storages SET protocol = 'r2'")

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
		Options:      map[string]string{"region": "us-east-1", "path_style": "false"},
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
		`UPDATE storages SET options = json_set(options, '$.REGION', 'eu-west-1')`,
		`UPDATE cloud_accounts SET account_settings = json_set(account_settings, '$.AWS_PROFILE', 'nightly')`,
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
	if bucket.Region() != "us-east-1" || !bucket.UnreadSettings || *bucket.CloudAccountAWSProfile != "lab" {
		t.Errorf("bucket region %q, unread %t, account profile %q; want us-east-1, true, lab", bucket.Region(), bucket.UnreadSettings, *bucket.CloudAccountAWSProfile)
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
	if _, err := store.db.ExecContext(ctx, `UPDATE cloud_accounts SET account_settings = json_set(account_settings, '$.role_session', 'nightly')`); err != nil {
		t.Fatal(err)
	}

	binding, err := store.InventoryListingBinding(ctx, id)
	if err != nil {
		t.Fatalf("listing binding with an unknown account setting = %v", err)
	}
	if bucket, _ := binding.Bucket(); bucket.Options["profile"] != "lab" {
		t.Errorf("listing binding profile = %q, want lab", bucket.Options["profile"])
	}

	if _, err := store.db.ExecContext(ctx, `UPDATE storages SET options = json_set(options, '$.jurisdiction', 'eu')`); err != nil {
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
// Bucket and its cloud account providers this binary does not know, and
// settings it could not read for a provider it knows. The Bucket is read
// with its provider as stored and its account's ID, or without an account
// that it is read anonymously, and the account with its provider.
func TestABucketOfAnUnknownProviderIsReadWithWhatEveryBucketHas(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	linkedS3Bucket(t, store)
	teststorage.ChangeIdentity(t, store.db,
		`UPDATE storages SET protocol = 'r2', options = '{"jurisdiction": {"kind": "eu"}}'`,
		`UPDATE cloud_accounts SET cloud_provider = 'oci', account_settings = '{"aws_profile": {"kind": "sso"}}'`,
	)

	read := func() storage.BucketRecord {
		t.Helper()
		buckets, err := store.ListBuckets(ctx)
		if err != nil || len(buckets) != 1 || buckets[0].Provider != "r2" {
			t.Fatalf("list buckets = %+v, %v, want one of r2", buckets, err)
		}
		return buckets[0]
	}
	if bucket := read(); bucket.Anonymous || bucket.CloudAccount == nil || *bucket.CloudAccount != (extid.Payload{5}) {
		t.Errorf("bucket = %+v, want account 5 and not anonymous", bucket)
	}
	accounts, err := store.ListCloudAccounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Provider != "oci" {
		t.Errorf("list cloud accounts = %+v, %v, want one of oci", accounts, err)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE storages SET cloud_account_pk = NULL, anonymous = 1"); err != nil {
		t.Fatal(err)
	}
	if bucket := read(); !bucket.Anonymous || bucket.CloudAccount != nil {
		t.Errorf("bucket = %+v, want it anonymous and without an account", bucket)
	}
}
