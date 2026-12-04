// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestBucketRepositoryCreatesBindingAndEmptyPathAtomically(t *testing.T) {
	store := testStore(t)
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	endpoint := "http://localhost:4566"
	record := storage.BucketRecord{
		ID:           extid.Payload{4},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    endpoint,
		Name:         "example-bucket",
		Region:       stringPointer("us-east-1"),
		EndpointURL:  &endpoint,
		UsePathStyle: boolPointer(true),
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	stored, created, err := store.CreateBucket(context.Background(), record)
	if err != nil || !created || stored.Name != record.Name {
		t.Fatalf("CreateBucket = (%+v, %v, %v)", stored, created, err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	pathRecord, err := store.GetRegisteredPath(context.Background(), id.Owner(), "")
	if err != nil {
		t.Fatalf("empty Prefix = (%+v, %v)", pathRecord, err)
	}
	refreshBinding, err := store.InventoryListingBinding(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := refreshBinding.Bucket()
	if !ok || binding.Provider != storage.BucketProviderS3 || binding.Name != record.Name || binding.Region == nil || record.Region == nil || *binding.Region != *record.Region || binding.EndpointURL == nil || *binding.EndpointURL != endpoint || binding.UsePathStyle == nil || !*binding.UsePathStyle {
		t.Fatalf("Bucket refresh binding = (%+v, %v)", binding, ok)
	}

	stored, created, err = store.CreateBucket(context.Background(), record)
	if err != nil || created || stored.ID != record.ID {
		t.Fatalf("idempotent CreateBucket = (%+v, %v, %v)", stored, created, err)
	}
	conflict := record
	conflict.ID = extid.Payload{5}
	conflict.Region = stringPointer("us-west-2")
	if _, _, err := store.CreateBucket(context.Background(), conflict); !errors.Is(err, storage.ErrBucketConflict) {
		t.Fatalf("region conflict = %v", err)
	}

	var resourceCount, bindingCount, pathCount int
	if err := store.db.QueryRow("SELECT count(*) FROM storage_resources WHERE resource_kind = 'bucket'").Scan(&resourceCount); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM bucket_bindings").Scan(&bindingCount); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM paths WHERE path = ''").Scan(&pathCount); err != nil {
		t.Fatal(err)
	}
	if resourceCount != 1 || bindingCount != 1 || pathCount != 1 {
		t.Fatalf("atomic row counts = resources %d, bindings %d, prefixes %d", resourceCount, bindingCount, pathCount)
	}
}

func TestBucketRepositoryStoresGCSWithoutS3Settings(t *testing.T) {
	store := testStore(t)
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{
		ID:        extid.Payload{6},
		Slug:      "gcs-archive",
		Provider:  storage.BucketProviderGCS,
		Namespace: "gcs",
		Name:      "archive",
		CreatedAt: now,
		UpdatedAt: now,
	}

	stored, created, err := store.CreateBucket(context.Background(), record)
	if err != nil || !created || stored.Provider != storage.BucketProviderGCS || stored.Region != nil || stored.EndpointURL != nil || stored.UsePathStyle != nil {
		t.Fatalf("CreateBucket() = (%+v, %t, %v)", stored, created, err)
	}
}

func TestBucketRepositoryRoundTripsAGCSLocation(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{
		ID:           extid.Payload{7},
		Slug:         "backups",
		Provider:     storage.BucketProviderGCS,
		Namespace:    "gcs",
		Name:         "backups",
		Region:       stringPointer("us"),
		LocationType: stringPointer("dual-region"),
		DualRegions:  []string{"us-central1", "us-east1"},
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if _, created, err := store.CreateBucket(ctx, record); err != nil || !created {
		t.Fatalf("CreateBucket() = (%t, %v)", created, err)
	}

	stored, err := store.GetBucketByID(ctx, record.ID)
	if err != nil || *stored.Region != "us" || *stored.LocationType != "dual-region" || len(stored.DualRegions) != 2 || stored.DualRegions[1] != "us-east1" {
		t.Fatalf("GetBucketByID() = (%+v, %v)", stored, err)
	}
	if _, _, err := store.CreateBucket(ctx, storage.BucketRecord{ID: extid.Payload{8}, Slug: "backups", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "backups", Region: stringPointer("us"), LocationType: stringPointer("multi-region"), CreatedAt: now, UpdatedAt: now}); !errors.Is(err, storage.ErrBucketConflict) {
		t.Fatalf("re-add with another location type = %v, want ErrBucketConflict", err)
	}

	later := now.Add(time.Hour)
	setLocation := func(id extid.Payload, location storage.BucketLocation) error {
		return store.ChangeBucket(ctx, id, later, func(current storage.BucketRecord) (storage.BucketRecord, error) {
			current.Region, current.LocationType, current.DualRegions = location.Region, location.LocationType, location.DualRegions
			return current, nil
		})
	}
	location := storage.BucketLocation{Region: stringPointer("us-central1"), LocationType: stringPointer("region")}
	if err := setLocation(record.ID, location); err != nil {
		t.Fatal(err)
	}
	stored, err = store.GetBucketByID(ctx, record.ID)
	if err != nil || *stored.Region != "us-central1" || *stored.LocationType != "region" || stored.DualRegions != nil || !stored.UpdatedAt.Equal(later) {
		t.Fatalf("after ChangeBucket = (%+v, %v)", stored, err)
	}
	if err := setLocation(extid.Payload{9}, location); !errors.Is(err, storage.ErrBucketNotFound) {
		t.Fatalf("ChangeBucket(missing) = %v, want ErrBucketNotFound", err)
	}

	// The repository refuses a location type without a region and dual
	// regions outside a dual-region: it stores nothing it could not read back.
	if err := setLocation(record.ID, storage.BucketLocation{LocationType: stringPointer("region")}); err == nil {
		t.Fatal("location type without a region was stored")
	}
	if err := setLocation(record.ID, storage.BucketLocation{Region: stringPointer("us"), LocationType: stringPointer("multi-region"), DualRegions: []string{"us-central1", "us-east1"}}); err == nil {
		t.Fatal("dual regions on a multi-region were stored")
	}
	if err := setLocation(record.ID, storage.BucketLocation{DualRegions: []string{"us-central1", "us-east1"}}); err == nil {
		t.Fatal("dual regions without a location type were stored")
	}

	// The live-listing setting changes through the same call.
	err = store.ChangeBucket(ctx, record.ID, later, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.LiveListing = true
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored, err = store.GetBucketByID(ctx, record.ID); err != nil || !stored.LiveListing {
		t.Fatalf("after setting live listing = (%+v, %v)", stored, err)
	}
}

func TestBucketRepositoryLinksACloudAccountAndReadsItsProfile(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	account := storage.CloudAccountRecord{ID: extid.Payload{1}, Slug: "prod", Name: "Production", Provider: storage.CloudProviderAWS, ProviderAccountID: stringPointer("123456789012"), AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	// One real account is recorded once, and a slug names one cloud account.
	again := account
	again.ID, again.Slug = extid.Payload{2}, "prod-again"
	if err := addTestCloudAccount(ctx, store, again); !errors.Is(err, storage.ErrCloudAccountConflict) {
		t.Fatalf("second record of one AWS account = %v, want ErrCloudAccountConflict", err)
	}
	// Accounts with no stated provider ID do not collide with each other.
	for index, slug := range []string{"lab-a", "lab-b"} {
		unstated := storage.CloudAccountRecord{ID: extid.Payload{byte(10 + index)}, Slug: slug, Name: slug, Provider: storage.CloudProviderAWS, CreatedAt: now, UpdatedAt: now}
		if err := addTestCloudAccount(ctx, store, unstated); err != nil {
			t.Fatalf("AddCloudAccount(%s) = %v", slug, err)
		}
	}

	record := storage.BucketRecord{ID: extid.Payload{3}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CloudAccount: &account.ID, CreatedAt: now, UpdatedAt: now}
	stored, created, err := store.CreateBucket(ctx, record)
	if err != nil || !created || stored.ReadProfile() == nil || *stored.ReadProfile() != "prod-read" {
		t.Fatalf("CreateBucket() = (%+v, %t, %v)", stored, created, err)
	}
	stored, err = store.GetBucketBySlug(ctx, "logs")
	if err != nil || stored.CloudAccount == nil || *stored.CloudAccount != account.ID || stored.AWSProfile != nil || *stored.ReadProfile() != "prod-read" {
		t.Fatalf("GetBucketBySlug() = (%+v, %v)", stored, err)
	}

	// The Bucket's own profile wins over its cloud account's.
	later := now.Add(time.Hour)
	err = store.ChangeBucket(ctx, record.ID, later, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.AWSProfile = stringPointer("audit")
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored, err = store.GetBucketByID(ctx, record.ID); err != nil || *stored.ReadProfile() != "audit" {
		t.Fatalf("after setting a profile = (%+v, %v)", stored, err)
	}

	// A cloud account a Bucket belongs to stays; cleared of it, it goes.
	if _, err := store.RemoveCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID}, refuseCloudAccountInUse); !errors.Is(err, errCloudAccountInUse) {
		t.Fatalf("RemoveCloudAccount(in use) = %v, want errCloudAccountInUse", err)
	}
	missing := extid.Payload{99}
	err = store.ChangeBucket(ctx, record.ID, later, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.CloudAccount = &missing
		return current, nil
	})
	if !errors.Is(err, storage.ErrCloudAccountNotFound) {
		t.Fatalf("linking a missing cloud account = %v, want ErrCloudAccountNotFound", err)
	}
	err = store.ChangeBucket(ctx, record.ID, later, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.CloudAccount = nil
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemoveCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID}, refuseCloudAccountInUse); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetCloudAccountByID(ctx, account.ID); !errors.Is(err, storage.ErrCloudAccountNotFound) {
		t.Fatalf("GetCloudAccountByID(deleted) = %v, want ErrCloudAccountNotFound", err)
	}
}

func TestBucketRepositoryKeepsSameNamedBucketsOfTwoNamespacesApart(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	endpoint := "https://minio.example.test"
	aws := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	custom := storage.BucketRecord{ID: extid.Payload{2}, Slug: "minio-logs", Provider: storage.BucketProviderS3, Namespace: endpoint, Name: "logs", Region: stringPointer("us-east-1"), EndpointURL: &endpoint, UsePathStyle: boolPointer(true), CreatedAt: now, UpdatedAt: now}
	for _, record := range []storage.BucketRecord{aws, custom} {
		if _, created, err := store.CreateBucket(ctx, record); err != nil || !created {
			t.Fatalf("CreateBucket(%s) = (%t, %v)", record.Slug, created, err)
		}
	}

	found, err := store.GetBucketByBinding(ctx, storage.BucketProviderS3, endpoint, "logs")
	if err != nil || found.ID != custom.ID || *found.EndpointURL != endpoint {
		t.Fatalf("GetBucketByBinding(custom) = (%+v, %v)", found, err)
	}
	// The same real bucket under another slug is the recorded one, refused.
	duplicate := aws
	duplicate.ID, duplicate.Slug = extid.Payload{3}, "logs-again"
	if _, _, err := store.CreateBucket(ctx, duplicate); !errors.Is(err, storage.ErrBucketConflict) {
		t.Fatalf("second record of one bucket = %v, want ErrBucketConflict", err)
	}
}

func TestBucketRepositoryRefusesAnIdentityItsEndpointDoesNotGive(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	endpoint := "http://localhost:4566"
	mislabelled := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), EndpointURL: &endpoint, UsePathStyle: boolPointer(true), CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, mislabelled); err == nil {
		t.Fatal("a Bucket at an endpoint was stored in the aws namespace")
	}
	// An endpoint is stored and named within only in its normalized form, so
	// one endpoint written two ways is not two namespaces.
	for _, written := range []string{"https://MINIO.EXAMPLE.TEST:443/", ""} {
		unnormalized := mislabelled
		unnormalized.EndpointURL, unnormalized.Namespace = &written, written
		if _, _, err := store.CreateBucket(ctx, unnormalized); err == nil {
			t.Fatalf("a Bucket at the endpoint %q was stored", written)
		}
	}

	onAWS := mislabelled
	onAWS.EndpointURL = nil
	if _, _, err := store.CreateBucket(ctx, onAWS); err != nil {
		t.Fatal(err)
	}
	err := store.ChangeBucket(ctx, onAWS.ID, now, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.EndpointURL = &endpoint
		return current, nil
	})
	if err == nil {
		t.Fatal("a Bucket's endpoint changed")
	}
}

func TestBucketRepositoryRefusesANameItsReadsWouldRefuse(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	unnamedS3 := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, unnamedS3); err == nil {
		t.Fatal("an S3 Bucket without a name was stored")
	}
	for _, name := range []string{"", "Photos", "ab", "a--b"} {
		container := storage.BucketRecord{ID: extid.Payload{2}, Slug: "photos", Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: name, CreatedAt: now, UpdatedAt: now}
		if _, _, err := store.CreateBucket(ctx, container); err == nil {
			t.Fatalf("an Azure container named %q was stored", name)
		}
	}

	container := storage.BucketRecord{ID: extid.Payload{3}, Slug: "photos", Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: "photos", CreatedAt: now, UpdatedAt: now}
	if _, created, err := store.CreateBucket(ctx, container); err != nil || !created {
		t.Fatalf("CreateBucket(photos) = (%t, %v)", created, err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: container.ID}}
	if _, err := store.InventoryAttachmentBinding(ctx, id); err != nil {
		t.Fatalf("InventoryAttachmentBinding(photos) = %v", err)
	}
}

func TestBucketRepositoryRefusesACloudAccountTheBucketCannotBelongTo(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	aws := storage.CloudAccountRecord{ID: extid.Payload{1}, Slug: "prod", Name: "prod", Provider: storage.CloudProviderAWS, AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	gcp := storage.CloudAccountRecord{ID: extid.Payload{2}, Slug: "project", Name: "project", Provider: storage.CloudProviderGCP, CreatedAt: now, UpdatedAt: now}
	for _, account := range []storage.CloudAccountRecord{aws, gcp} {
		if err := addTestCloudAccount(ctx, store, account); err != nil {
			t.Fatal(err)
		}
	}

	endpoint := "https://minio.example.test"
	custom := storage.BucketRecord{ID: extid.Payload{3}, Slug: "minio-logs", Provider: storage.BucketProviderS3, Namespace: endpoint, Name: "logs", Region: stringPointer("us-east-1"), EndpointURL: &endpoint, UsePathStyle: boolPointer(true), CloudAccount: &aws.ID, CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, custom); !errors.Is(err, storage.ErrCloudAccountMismatch) {
		t.Fatalf("Bucket at an endpoint in an AWS account = %v, want ErrCloudAccountMismatch", err)
	}
	gcs := storage.BucketRecord{ID: extid.Payload{4}, Slug: "archive", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive", CloudAccount: &aws.ID, CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, gcs); !errors.Is(err, storage.ErrCloudAccountMismatch) {
		t.Fatalf("GCS Bucket in an AWS account = %v, want ErrCloudAccountMismatch", err)
	}

	s3 := storage.BucketRecord{ID: extid.Payload{5}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, s3); err != nil {
		t.Fatal(err)
	}
	err := store.ChangeBucket(ctx, s3.ID, now, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.CloudAccount = &gcp.ID
		return current, nil
	})
	if !errors.Is(err, storage.ErrCloudAccountMismatch) {
		t.Fatalf("S3 Bucket moved to a GCP account = %v, want ErrCloudAccountMismatch", err)
	}
}

func TestChangeBucketWritesAnEditMadeInPlace(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, record); err != nil {
		t.Fatal(err)
	}

	err := store.ChangeBucket(ctx, record.ID, now, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		*current.AWSProfile = "audit"
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetBucketByID(ctx, record.ID)
	if err != nil || stored.AWSProfile == nil || *stored.AWSProfile != "audit" {
		t.Fatalf("after an in-place edit = (%+v, %v)", stored, err)
	}
}

func TestEditCloudAccountWritesAnEditMadeInPlace(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	account := storage.CloudAccountRecord{ID: extid.Payload{1}, Slug: "prod", Name: "prod", Provider: storage.CloudProviderAWS, AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}

	_, err := store.EditCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID}, now, func(current storage.CloudAccountRecord, _ []storage.CloudAccountRecord) (storage.CloudAccountRecord, error) {
		*current.AWSProfile = "audit"
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetCloudAccountByID(ctx, account.ID)
	if err != nil || stored.AWSProfile == nil || *stored.AWSProfile != "audit" {
		t.Fatalf("after an in-place edit = (%+v, %v)", stored, err)
	}
}

func TestBucketAndRefreshReadsRefuseTheSameStoredSettings(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), LiveListing: true, CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateBucket(ctx, record); err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}

	for _, settings := range []string{
		`null`,
		`[]`,
		`"text"`,
		`{"region":"us-east-1","use_path_style":false,"location_type":"region"}`,
		`{"region":"us-east-1","use_path_style":false,"dual_regions":[]}`,
	} {
		if _, err := store.db.ExecContext(ctx, "UPDATE bucket_bindings SET settings = ?", settings); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetBucketByID(ctx, record.ID); err == nil {
			t.Errorf("GetBucketByID read settings %s", settings)
		}
		if _, err := store.InventoryListingBinding(ctx, id); err == nil {
			t.Errorf("InventoryListingBinding read settings %s", settings)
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
	if _, _, err := store.CreateBucket(ctx, record); err != nil {
		t.Fatal(err)
	}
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
	if _, _, err := store.CreateBucket(ctx, record); err != nil {
		t.Fatal(err)
	}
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

func stringPointer(value string) *string {
	return &value
}

func boolPointer(value bool) *bool {
	return &value
}

func TestStorageSlugsAreUniqueAcrossFilesystemsAndBuckets(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	filesystem := storage.FilesystemRecord{
		ID:              extid.Payload{1},
		Slug:            new("work"),
		DeclaredLocator: locator,
		CurrentLocator:  locator,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	bucket := storage.BucketRecord{
		ID:        extid.Payload{2},
		Slug:      "archive",
		Provider:  storage.BucketProviderGCS,
		Namespace: "gcs",
		Name:      "archive",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, _, err := store.CreateFilesystem(ctx, filesystem, testOwnMachine); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateBucket(ctx, bucket); err != nil {
		t.Fatal(err)
	}

	bucketOnFilesystemSlug := bucket
	bucketOnFilesystemSlug.ID = extid.Payload{3}
	bucketOnFilesystemSlug.Name = "other"
	bucketOnFilesystemSlug.Slug = *filesystem.Slug
	if _, _, err := store.CreateBucket(ctx, bucketOnFilesystemSlug); !errors.Is(err, storage.ErrSlugConflict) {
		t.Fatalf("Bucket on Filesystem slug = %v, want ErrSlugConflict", err)
	}

	filesystemOnBucketSlug := filesystem
	filesystemOnBucketSlug.ID = extid.Payload{4}
	filesystemOnBucketSlug.Slug = new(bucket.Slug)
	archive := testtemp.NewDisk(t)
	filesystemOnBucketSlug.DeclaredLocator = archive.Address.String()
	filesystemOnBucketSlug.CurrentLocator = archive.Address.String()
	if _, _, err := store.CreateFilesystem(ctx, filesystemOnBucketSlug, testOwnMachine); !errors.Is(err, storage.ErrSlugConflict) {
		t.Fatalf("Filesystem on Bucket slug = %v, want ErrSlugConflict", err)
	}

	if _, created, err := store.CreateFilesystem(ctx, filesystem, testOwnMachine); err != nil || created {
		t.Fatalf("idempotent CreateFilesystem = (%v, %v)", created, err)
	}
	if _, created, err := store.CreateBucket(ctx, bucket); err != nil || created {
		t.Fatalf("idempotent CreateBucket = (%v, %v)", created, err)
	}
}

func TestBucketRepositoryReAddWithoutAzurePricingKeepsRecordedPricing(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	images := storage.BucketRecord{
		ID:          extid.Payload{1},
		Slug:        "images",
		Provider:    storage.BucketProviderAzure,
		Namespace:   "acmedata",
		Name:        "images",
		Region:      stringPointer("eastus"),
		AccountKind: stringPointer("StorageV2"),
		Redundancy:  stringPointer("LRS"),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	videos := images
	videos.ID = extid.Payload{2}
	videos.Slug = "videos"
	videos.Name = "videos"
	for _, record := range []storage.BucketRecord{images, videos} {
		if _, created, err := store.CreateBucket(ctx, record); err != nil || !created {
			t.Fatalf("CreateBucket(%s) = (%t, %v)", record.Name, created, err)
		}
	}

	// Reprice videos while leaving images at LRS.
	err := store.ChangeBucket(ctx, videos.ID, now, func(current storage.BucketRecord) (storage.BucketRecord, error) {
		current.Redundancy = stringPointer("ZRS")
		return current, nil
	})
	if err != nil {
		t.Fatalf("ChangeBucket(videos) = %v", err)
	}

	reAdd := images
	reAdd.ID = extid.Payload{3}
	reAdd.Region, reAdd.AccountKind, reAdd.Redundancy = nil, nil, nil
	stored, created, err := store.CreateBucket(ctx, reAdd)
	if err != nil || created || stored.ID != images.ID || stored.Redundancy == nil || *stored.Redundancy != "LRS" {
		t.Fatalf("re-add without pricing = (%+v, %t, %v), want images with LRS", stored, created, err)
	}

	images.Redundancy = stringPointer("ZRS")
	if _, _, err := store.CreateBucket(ctx, images); !errors.Is(err, storage.ErrBucketConflict) {
		t.Fatalf("re-add stating ZRS = %v, want ErrBucketConflict", err)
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
		if _, _, err := store.CreateBucket(ctx, record); err == nil {
			t.Fatalf("%s was stored on create", name)
		}
	}

	if _, created, err := store.CreateBucket(ctx, container); err != nil || !created {
		t.Fatalf("CreateBucket() = (%t, %v)", created, err)
	}
	for name, pricing := range refused {
		err := store.ChangeBucket(ctx, container.ID, now, func(current storage.BucketRecord) (storage.BucketRecord, error) {
			current.Region, current.AccountKind, current.Redundancy = pricing[0], pricing[1], pricing[2]
			return current, nil
		})
		if err == nil {
			t.Fatalf("%s was stored on change", name)
		}
	}
	if stored, err := store.GetBucketByID(ctx, container.ID); err != nil || stored.Region != nil || stored.AccountKind != nil {
		t.Fatalf("after refused changes = (%+v, %v)", stored, err)
	}
}
