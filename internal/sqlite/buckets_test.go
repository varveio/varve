// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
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

	mislabeled := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Options: map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "true"}, CreatedAt: now, UpdatedAt: now}
	if err := add(mislabeled); err == nil {
		t.Fatal("a Bucket at an endpoint was stored in the aws namespace")
	}
	// An endpoint is stored and named within only in its normalized form, so
	// one endpoint written two ways is not two namespaces.
	for _, written := range []string{"https://MINIO.EXAMPLE.TEST:443/", ""} {
		unnormalized := mislabeled
		unnormalized = unnormalized.WithOption("endpoint_url", written)
		unnormalized.Namespace = written
		if err := add(unnormalized); err == nil {
			t.Fatalf("a Bucket at the endpoint %q was stored", written)
		}
	}

	onAWS := mislabeled
	onAWS.Options = map[string]string{"region": "us-east-1", "path_style": "true"}
	addTestBucket(t, store, onAWS)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: onAWS.ID}}
	_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		changed := current.Bucket.WithOption("endpoint_url", endpoint)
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

	unnamedS3 := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Options: map[string]string{"region": "us-east-1", "path_style": "false"}, CreatedAt: now, UpdatedAt: now}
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

// TestStoredSettingsABucketCannotHave stores options and pricing settings of
// the wrong type, which the Bucket's read and its listing binding both
// refuse, and ones a Bucket of its provider cannot have, which another binary
// may have written: the Bucket is read without them and marked, so that this
// binary neither lists it live nor writes it, and its inventory still binds.
func TestStoredSettingsABucketCannotHave(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Options: map[string]string{"region": "us-east-1", "path_style": "false"}, LiveListing: true, CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	put := func(protocol, namespace, options string, pricing any) {
		t.Helper()
		teststorage.ChangeIdentity(t, store.db, fmt.Sprintf("UPDATE storages SET protocol = '%s', bucket_namespace = '%s'", protocol, namespace))
		if _, err := store.db.ExecContext(ctx, "UPDATE storages SET options = ?, pricing_settings = ?", options, pricing); err != nil {
			t.Fatal(err)
		}
	}

	for _, stored := range []struct {
		options string
		pricing any
	}{
		{`{"region":7}`, nil},
		{`{"region":["us-east-1"]}`, nil},
		{`{"region":"us-east-1"}`, `{"location":7}`},
	} {
		put("s3", "aws", stored.options, stored.pricing)
		if _, err := store.GetBucketByID(ctx, record.ID); err == nil {
			t.Errorf("GetBucketByID read options %s, pricing %v", stored.options, stored.pricing)
		}
		if _, err := store.InventoryListingBinding(ctx, id); err == nil {
			t.Errorf("InventoryListingBinding read options %s, pricing %v", stored.options, stored.pricing)
		}
	}

	s3 := map[string]string{"region": "us-east-1"}
	for _, stored := range []struct {
		protocol  string
		namespace string
		options   string
		pricing   any
		read      map[string]string
	}{
		{"s3", "aws", `{"region":"us-east-1"}`, `{"location_type":"region"}`, s3},
		{"s3", "aws", `{"region":"us-east-1"}`, `{"tier":"cold"}`, s3},
		{"s3", "aws", `{"region":"us-east-1","path_style":"yes"}`, nil, s3},
		{"s3", "aws", `{"region":"us-east-1","profile":"prod read"}`, nil, s3},
		{"s3", "aws", `{"region":"us-east-1","jurisdiction":"eu"}`, nil, s3},
		{"gcs", "gcs", `{"path_style":"false"}`, nil, nil},
		{"gcs", "gcs", `{}`, `{"location":"us"}`, nil},
		{"gcs", "gcs", `{}`, `{"location_type":"region"}`, nil},
		{"gcs", "gcs", `{}`, `{"location":"us","location_type":"multi-region","data_locations":["us-central1","us-east1"]}`, nil},
	} {
		put(stored.protocol, stored.namespace, stored.options, stored.pricing)
		read, err := store.GetBucketByID(ctx, record.ID)
		if err != nil || !read.UnreadSettings || !maps.Equal(read.Options, stored.read) || !read.Pricing.IsZero() {
			t.Errorf("GetBucketByID of %s options %s, pricing %v = (%+v, %v), want it marked, with options %v alone", stored.protocol, stored.options, stored.pricing, read, err, stored.read)
		}
		if _, err := store.InventoryListingBinding(ctx, id); !storage.IsProviderNotListable(err) {
			t.Errorf("InventoryListingBinding of %s options %s, pricing %v = %v, want STORAGE_NOT_LISTABLE", stored.protocol, stored.options, stored.pricing, err)
		}
		if _, err := store.InventoryAttachmentBinding(ctx, id); err != nil {
			t.Errorf("InventoryAttachmentBinding of %s options %s, pricing %v = %v", stored.protocol, stored.options, stored.pricing, err)
		}
	}

	account := storage.CloudAccountRecord{ID: extid.Payload{2}, Slug: "prod", Name: "prod", Provider: storage.CloudProviderAWS, CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cloud_accounts SET account_settings = '{"aws_profile":7}'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetCloudAccountByID(ctx, account.ID); err == nil {
		t.Error("GetCloudAccountByID read a profile that is a number")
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

	if _, err := store.db.ExecContext(ctx, "UPDATE cloud_accounts SET account_settings = ?", `{"aws_profile":7}`); err != nil {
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
	refused := map[string]storage.BucketPricing{
		"empty region":       {Region: stringPointer(""), AccountKind: stringPointer("StorageV2"), Redundancy: stringPointer("LRS")},
		"uppercase region":   {Region: stringPointer("EastUS"), AccountKind: stringPointer("StorageV2"), Redundancy: stringPointer("LRS")},
		"unknown kind":       {Region: stringPointer("eastus"), AccountKind: stringPointer("Premium"), Redundancy: stringPointer("LRS")},
		"unknown redundancy": {Region: stringPointer("eastus"), AccountKind: stringPointer("StorageV2"), Redundancy: stringPointer("XRS")},
		"region alone":       {Region: stringPointer("eastus")},
	}
	for name, pricing := range refused {
		record := container
		record.Pricing = pricing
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
			changed.Pricing = pricing
			current.Bucket = &changed
			return current, nil
		}, storage.UpdateStorageOptions{})
		if err == nil {
			t.Fatalf("%s was stored on change", name)
		}
	}
	if stored, err := store.GetBucketByID(ctx, container.ID); err != nil || !stored.Pricing.IsZero() {
		t.Fatalf("after refused changes = (%+v, %v)", stored, err)
	}
}

func stringPointer(value string) *string {
	return &value
}

func boolPointer(value bool) *bool {
	return &value
}
