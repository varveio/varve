// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// addCloudAccount adds a cloud account whose name and slug are slug through
// the v1 operation and returns it.
func addCloudAccount(t *testing.T, service *storage.Service, slug string, provider storage.CloudProvider) storage.CloudAccountRecord {
	t.Helper()
	account, created, err := service.AddCloudAccount(context.Background(), storage.NewCloudAccount{Name: slug, Provider: provider})
	if err != nil || !created {
		t.Fatalf("AddCloudAccount(%s) = (%+v, %t, %v)", slug, account, created, err)
	}

	return account
}

func TestAddCloudAccountRecordsARealAccountOnce(t *testing.T) {
	ctx := context.Background()
	service := testService(t)

	created, added, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "prod", Provider: storage.CloudProviderAWS, ProviderAccountID: stringPointer("123456789012"), AWS: true, AWSProfile: stringPointer("prod-read")})
	if err != nil || !added || created.Slug != "prod" || *created.AWSProfile != "prod-read" {
		t.Fatalf("AddCloudAccount() = (%+v, %t, %v)", created, added, err)
	}

	// The same AWS account under another name is the recorded one.
	_, _, err = service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "prod-again", Provider: storage.CloudProviderAWS, ProviderAccountID: stringPointer("123456789012")})
	assertCode(t, err, apierr.CodeCloudAccountConflict)
	// A slug names one cloud account.
	_, _, err = service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "prod", Slug: stringPointer("prod"), Provider: storage.CloudProviderGCP})
	assertCode(t, err, apierr.CodeCloudAccountConflict)
	// A name that is no slug needs one.
	_, _, err = service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Production account", Provider: storage.CloudProviderAWS})
	assertCode(t, err, apierr.CodeSlugRequired)
	labelled, added, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Production account", Slug: stringPointer("prod-2"), Provider: storage.CloudProviderAWS})
	if err != nil || !added || labelled.Name != "Production account" || labelled.ProviderAccountID != nil {
		t.Fatalf("AddCloudAccount(with slug) = (%+v, %t, %v)", labelled, added, err)
	}
}

func TestAddCloudAccountValidation(t *testing.T) {
	ctx := context.Background()
	service := testService(t)

	refused := map[string]storage.NewCloudAccount{
		"unknown provider":     {Name: "new", Provider: "s3-compatible"},
		"short AWS account ID": {Name: "new", Provider: storage.CloudProviderAWS, ProviderAccountID: stringPointer("1234")},
		"Azure ID not a UUID":  {Name: "new", Provider: storage.CloudProviderAzure, ProviderAccountID: stringPointer("subscription")},
		"profile on GCP":       {Name: "new", Provider: storage.CloudProviderGCP, AWS: true, AWSProfile: stringPointer("default")},
		"profile with a space": {Name: "new", Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: stringPointer("two words")},
	}
	for name, request := range refused {
		_, _, err := service.AddCloudAccount(ctx, request)
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else {
			assertCode(t, err, apierr.CodeInvalidRequest)
		}
	}

	// An Azure subscription ID is case-insensitive and stored lowercase.
	azure, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "sub", Provider: storage.CloudProviderAzure, ProviderAccountID: stringPointer("0A1B2C3D-0000-1111-2222-333344445555")})
	if err != nil || *azure.ProviderAccountID != "0a1b2c3d-0000-1111-2222-333344445555" {
		t.Fatalf("AddCloudAccount(azure) = (%+v, %v)", azure, err)
	}
}

func TestEditCloudAccountSetsAndRemovesFields(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	account, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "prod", Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: stringPointer("prod-read")})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := service.EditCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID}, storage.CloudAccountEdit{
		Name:              stringPointer("Production"),
		ProviderAccountID: storage.PatchMember[string]{Set: true, Value: stringPointer("123456789012")},
		AWS:               true,
		AWSProfile:        storage.PatchMember[string]{Set: true},
	})
	if err != nil || updated.Name != "Production" || updated.Slug != "prod" || *updated.ProviderAccountID != "123456789012" || updated.AWSProfile != nil {
		t.Fatalf("EditCloudAccount() = (%+v, %v)", updated, err)
	}

	other := addCloudAccount(t, service, "staging", storage.CloudProviderAWS)
	_, err = service.EditCloudAccount(ctx, storage.CloudAccountRef{ID: other.ID}, storage.CloudAccountEdit{
		ProviderAccountID: storage.PatchMember[string]{Set: true, Value: stringPointer("123456789012")},
	})
	assertCode(t, err, apierr.CodeCloudAccountConflict)
}

// TestEditCloudAccountNameKeepsAStoredProjectID renames a Google Cloud
// account whose stored project ID the v1 add refuses, and keeps that ID.
func TestEditCloudAccountNameKeepsAStoredProjectID(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	stored := storage.CloudAccountRecord{
		ID:                extid.Payload{1},
		Slug:              "old",
		Name:              "old",
		Provider:          storage.CloudProviderGCP,
		ProviderAccountID: stringPointer("ab:::cd"),
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	_, _, err := storeOf(t, service).AddCloudAccount(ctx, func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		return stored, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := service.EditCloudAccount(ctx, storage.CloudAccountRef{ID: stored.ID}, storage.CloudAccountEdit{Name: stringPointer("Old")})
	if err != nil || updated.Name != "Old" {
		t.Fatalf("EditCloudAccount() = (%+v, %v)", updated, err)
	}

	reread, err := storeOf(t, service).GetCloudAccountByID(ctx, stored.ID)
	if err != nil || reread.Name != "Old" || reread.ProviderAccountID == nil || *reread.ProviderAccountID != "ab:::cd" {
		t.Fatalf("GetCloudAccountByID() = (%+v, %v), want name Old and provider account ID ab:::cd", reread, err)
	}
}

func TestBucketBelongsToACloudAccountOfItsCloud(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	aws := addCloudAccount(t, service, "prod", storage.CloudProviderAWS)
	gcp := addCloudAccount(t, service, "project", storage.CloudProviderGCP)

	logs := s3Bucket("logs", "us-east-1")
	logs.CloudAccount = &aws.ID
	logs.AWSProfile = stringPointer("audit")
	created, _ := addBucket(t, service, logs)
	if created.CloudAccount == nil || *created.CloudAccount != aws.ID || *created.AWSProfile != "audit" {
		t.Fatalf("AddBucket() = %+v", created)
	}
	// Adding the recorded Bucket again without them keeps both.
	again, added := addBucket(t, service, s3Bucket("logs", "us-east-1"))
	if added || *again.CloudAccount != aws.ID || *again.AWSProfile != "audit" {
		t.Fatalf("AddBucket(again) = (%+v, %v)", again, added)
	}
	otherProfile := s3Bucket("logs", "us-east-1")
	otherProfile.AWSProfile = stringPointer("other")
	refusedBucket(t, service, otherProfile, apierr.CodeStorageConflict)

	// An S3 Bucket is not in a Google Cloud project, and a Bucket at a
	// custom endpoint is not on AWS.
	wrongCloud := s3Bucket("wrong-cloud", "us-east-1")
	wrongCloud.CloudAccount = &gcp.ID
	refusedBucket(t, service, wrongCloud, apierr.CodeInvalidRequest)
	minio := s3Bucket("minio", "us-east-1")
	minio.EndpointURL = stringPointer("https://minio.example.test")
	minio.CloudAccount = &aws.ID
	refusedBucket(t, service, minio, apierr.CodeInvalidRequest)

	// A cloud account a Bucket belongs to stays until the Bucket leaves it.
	_, err := service.RemoveCloudAccount(ctx, storage.CloudAccountRef{ID: aws.ID})
	assertCode(t, err, apierr.CodeCloudAccountInUse)
}

func TestSameNamedBucketsAtAnEndpointAndOnAWSAreTwoBuckets(t *testing.T) {
	service := testService(t)

	onAWS, _ := addBucket(t, service, s3Bucket("logs", "us-east-1"))
	remote := s3Bucket("logs", "us-east-1")
	remote.Slug = stringPointer("minio-logs")
	remote.EndpointURL = stringPointer("https://MINIO.example.test:443/")
	atEndpoint, added := addBucket(t, service, remote)
	if !added || atEndpoint.ID == onAWS.ID || *atEndpoint.EndpointURL != "https://minio.example.test" {
		t.Fatalf("AddBucket(endpoint) = (%+v, %v)", atEndpoint, added)
	}
	// The endpoint is compared in its normalized form.
	same := s3Bucket("logs", "us-east-1")
	same.EndpointURL = stringPointer("https://minio.example.test")
	if again, added := addBucket(t, service, same); added || again.ID != atEndpoint.ID {
		t.Fatalf("AddBucket(same endpoint) = (%+v, %v)", again, added)
	}
	// AWS regions of one partition share one namespace: one bucket name is
	// one Bucket.
	other := s3Bucket("logs", "eu-west-1")
	other.Slug = stringPointer("logs-eu")
	refusedBucket(t, service, other, apierr.CodeStorageConflict)
}

func TestAWSProfileLengthCountsCharacters(t *testing.T) {
	service := testService(t)

	// 128 characters fit however many bytes they take; 129 do not.
	fits := s3Bucket("logs", "us-east-1")
	fits.AWSProfile = stringPointer(strings.Repeat("é", 128))
	addBucket(t, service, fits)
	long := s3Bucket("other", "us-east-1")
	long.AWSProfile = stringPointer(strings.Repeat("a", 129))
	refusedBucket(t, service, long, apierr.CodeInvalidRequest)
}
