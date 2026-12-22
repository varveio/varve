// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestBucketRepositoryRefusesAnIdentityItsEndpointDoesNotGive(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	endpoint := "http://localhost:4566"
	add := func(record storage.BucketRecord) error {
		_, _, err := store.AddBucket(ctx, storage.BucketAddition{
			Record: record,
			Repeat: func(storage.Resource) error { return nil },
			Admit:  func() error { return nil },
		})
		return err
	}

	mislabeled := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), EndpointURL: &endpoint, UsePathStyle: boolPointer(true), CreatedAt: now, UpdatedAt: now}
	if err := add(mislabeled); err == nil {
		t.Fatal("a Bucket at an endpoint was stored in the aws namespace")
	}
	// An endpoint is stored and named within only in its normalized form, so
	// one endpoint written two ways is not two namespaces.
	for _, written := range []string{"https://MINIO.EXAMPLE.TEST:443/", ""} {
		unnormalized := mislabeled
		unnormalized.EndpointURL, unnormalized.Namespace = &written, written
		if err := add(unnormalized); err == nil {
			t.Fatalf("a Bucket at the endpoint %q was stored", written)
		}
	}

	onAWS := mislabeled
	onAWS.EndpointURL = nil
	addTestBucket(t, store, onAWS)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: onAWS.ID}}
	_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		changed := *current.Bucket
		changed.EndpointURL = &endpoint
		current.Bucket = &changed
		return current, nil
	}, storage.UpdateStorageOptions{})
	if err == nil {
		t.Fatal("a Bucket's endpoint changed")
	}
}

func TestBucketRepositoryRefusesANameItsReadsWouldRefuse(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	add := func(record storage.BucketRecord) error {
		_, _, err := store.AddBucket(ctx, storage.BucketAddition{
			Record: record,
			Repeat: func(storage.Resource) error { return nil },
			Admit:  func() error { return nil },
		})
		return err
	}

	unnamedS3 := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	if err := add(unnamedS3); err == nil {
		t.Fatal("an S3 Bucket without a name was stored")
	}
	for _, name := range []string{"", "Photos", "ab", "a--b"} {
		container := storage.BucketRecord{ID: extid.Payload{2}, Slug: "photos", Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: name, CreatedAt: now, UpdatedAt: now}
		if err := add(container); err == nil {
			t.Fatalf("an Azure container named %q was stored", name)
		}
	}

	container := storage.BucketRecord{ID: extid.Payload{3}, Slug: "photos", Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: "photos", CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, container)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: container.ID}}
	if _, err := store.InventoryAttachmentBinding(ctx, id); err != nil {
		t.Fatalf("InventoryAttachmentBinding(photos) = %v", err)
	}
}

// TestBucketAndRefreshReadsRefuseTheSameStoredSettings stores settings a
// Bucket of its provider cannot have and finds that the Bucket's read and
// its listing binding both refuse them (validBucketSettings).
func TestBucketAndRefreshReadsRefuseTheSameStoredSettings(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), LiveListing: true, CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}

	for _, stored := range []struct {
		provider storage.BucketProvider
		settings string
	}{
		{storage.BucketProviderS3, `null`},
		{storage.BucketProviderS3, `[]`},
		{storage.BucketProviderS3, `"text"`},
		{storage.BucketProviderS3, `{"region":"us-east-1","use_path_style":false,"location_type":"region"}`},
		{storage.BucketProviderS3, `{"region":"us-east-1","use_path_style":false,"dual_regions":[]}`},
		{storage.BucketProviderGCS, `{"use_path_style":false}`},
		{storage.BucketProviderGCS, `{"region":"us"}`},
		{storage.BucketProviderGCS, `{"location_type":"region"}`},
		{storage.BucketProviderGCS, `{"region":"us","location_type":"multi-region","dual_regions":["us-central1","us-east1"]}`},
	} {
		if _, err := store.db.ExecContext(ctx, "UPDATE bucket_bindings SET provider = ?, settings = ?", stored.provider, stored.settings); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetBucketByID(ctx, record.ID); err == nil {
			t.Errorf("GetBucketByID read %s settings %s", stored.provider, stored.settings)
		}
		if _, err := store.InventoryListingBinding(ctx, id); err == nil {
			t.Errorf("InventoryListingBinding read %s settings %s", stored.provider, stored.settings)
		}
	}

	account := storage.CloudAccountRecord{ID: extid.Payload{2}, Slug: "prod", Name: "prod", Provider: storage.CloudProviderAWS, CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cloud_accounts SET settings = 'null'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetCloudAccountByID(ctx, account.ID); err == nil {
		t.Error("GetCloudAccountByID read settings null")
	}
}

// TestStoredSettingsAreReadInTheFormTheyAreStored checks a read of a stored
// Bucket by the form of its settings, not by the rules a new Bucket is added
// by: a profile the add rule would refuse still reads.
func TestStoredSettingsAreReadInTheFormTheyAreStored(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), LiveListing: true, CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	if _, err := store.db.ExecContext(ctx, "UPDATE bucket_bindings SET settings = ?", `{"region":"us-east-1","use_path_style":false,"aws_profile":"prod read"}`); err != nil {
		t.Fatal(err)
	}

	stored, err := store.GetBucketByID(ctx, record.ID)
	if err != nil || stored.AWSProfile == nil || *stored.AWSProfile != "prod read" {
		t.Fatalf("GetBucketByID() = (%+v, %v)", stored, err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	if _, err := store.InventoryListingBinding(ctx, id); err != nil {
		t.Fatalf("InventoryListingBinding() = %v", err)
	}
}

// TestGCSRefreshRefusesAnUnreadableCloudAccount checks that a GCS Bucket's
// refresh reads the settings of the cloud account it belongs to, though it
// uses none of them, and refuses ones that do not read.
func TestGCSRefreshRefusesAnUnreadableCloudAccount(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	account := storage.CloudAccountRecord{ID: extid.Payload{1}, Slug: "research", Name: "research", Provider: storage.CloudProviderGCP, CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	record := storage.BucketRecord{ID: extid.Payload{2}, Slug: "archive", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive", CloudAccount: &account.ID, LiveListing: true, CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	if _, err := store.InventoryListingBinding(ctx, id); err != nil {
		t.Fatalf("InventoryListingBinding() before = %v", err)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE cloud_accounts SET settings = ?", `{"aws_profile":7}`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InventoryListingBinding(ctx, id); err == nil {
		t.Error("InventoryListingBinding read a cloud account whose settings do not read")
	}
}

func TestBucketRepositoryStoresOnlyCanonicalAzurePricing(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	container := storage.BucketRecord{ID: extid.Payload{1}, Slug: "raw", Provider: storage.BucketProviderAzure, Namespace: "acmedata", Name: "raw", CreatedAt: now, UpdatedAt: now}

	// What an ordinary read would refuse is never stored: an empty or
	// uppercase region, an unknown account kind or redundancy, a partial set.
	refused := map[string][3]*string{
		"empty region":       {stringPointer(""), stringPointer("StorageV2"), stringPointer("LRS")},
		"uppercase region":   {stringPointer("EastUS"), stringPointer("StorageV2"), stringPointer("LRS")},
		"unknown kind":       {stringPointer("eastus"), stringPointer("Premium"), stringPointer("LRS")},
		"unknown redundancy": {stringPointer("eastus"), stringPointer("StorageV2"), stringPointer("XRS")},
		"region alone":       {stringPointer("eastus"), nil, nil},
	}
	for name, pricing := range refused {
		record := container
		record.Region, record.AccountKind, record.Redundancy = pricing[0], pricing[1], pricing[2]
		if _, _, err := store.AddBucket(ctx, storage.BucketAddition{
			Record: record,
			Repeat: func(storage.Resource) error { return nil },
			Admit:  func() error { return nil },
		}); err == nil {
			t.Fatalf("%s was stored on create", name)
		}
	}

	addTestBucket(t, store, container)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: container.ID}}
	for name, pricing := range refused {
		_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			changed := *current.Bucket
			changed.Region, changed.AccountKind, changed.Redundancy = pricing[0], pricing[1], pricing[2]
			current.Bucket = &changed
			return current, nil
		}, storage.UpdateStorageOptions{})
		if err == nil {
			t.Fatalf("%s was stored on change", name)
		}
	}
	if stored, err := store.GetBucketByID(ctx, container.ID); err != nil || stored.Region != nil || stored.AccountKind != nil {
		t.Fatalf("after refused changes = (%+v, %v)", stored, err)
	}
}

func stringPointer(value string) *string {
	return &value
}

func boolPointer(value bool) *bool {
	return &value
}
