// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// racedAccounts is a store in which another writer wins every write of a
// cloud account that the domain allowed: the write answers the store's
// refusal and changes nothing. The cloud account that a new Bucket names
// is removed after the domain read it and before the store adds the Bucket.
type racedAccounts struct {
	*storesqlite.Store
}

func (store racedAccounts) AddCloudAccount(ctx context.Context, decide func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error)) (storage.CloudAccountRecord, bool, error) {
	return store.Store.AddCloudAccount(ctx, func(accounts []storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		record, create, err := decide(accounts)
		if err == nil && create {
			err = storage.ErrCloudAccountConflict
		}
		return record, create, err
	})
}

func (store racedAccounts) EditCloudAccount(ctx context.Context, ref storage.CloudAccountRef, now time.Time, edit func(storage.CloudAccountRecord, []storage.CloudAccountRecord) (storage.CloudAccountRecord, error)) (storage.CloudAccountRecord, error) {
	return store.Store.EditCloudAccount(ctx, ref, now, func(current storage.CloudAccountRecord, accounts []storage.CloudAccountRecord) (storage.CloudAccountRecord, error) {
		changed, err := edit(current, accounts)
		if err == nil {
			err = storage.ErrCloudAccountConflict
		}
		return changed, err
	})
}

func (store racedAccounts) RemoveCloudAccount(ctx context.Context, ref storage.CloudAccountRef, check func(storage.CloudAccountRecord) error) (storage.CloudAccountRecord, error) {
	return store.Store.RemoveCloudAccount(ctx, ref, func(account storage.CloudAccountRecord) error {
		if err := check(account); err != nil {
			return err
		}
		return storage.ErrCloudAccountInUse
	})
}

func (store racedAccounts) AddBucket(ctx context.Context, addition storage.BucketAddition) (storage.Resource, bool, error) {
	ref := storage.CloudAccountRef{ID: *addition.Record.CloudAccount}
	if _, err := store.Store.RemoveCloudAccount(ctx, ref, func(storage.CloudAccountRecord) error { return nil }); err != nil {
		return storage.Resource{}, false, err
	}
	return store.Store.AddBucket(ctx, addition)
}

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
	labeled, added, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Production account", Slug: stringPointer("prod-2"), Provider: storage.CloudProviderAWS})
	if err != nil || !added || labeled.Name != "Production account" || labeled.ProviderAccountID != nil {
		t.Fatalf("AddCloudAccount(with slug) = (%+v, %t, %v)", labeled, added, err)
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
		"name with NUL":        {Name: "prod\x00x", Slug: stringPointer("prod-nul"), Provider: storage.CloudProviderAWS},
		"description with NUL": {Name: "new", Provider: storage.CloudProviderAWS, Description: stringPointer("desc\x00x")},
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

// TestCloudAccountWriteThatLosesARace answers a write that the store
// refuses after the domain allowed it with the contract's error, and
// changes nothing. Every detail of the code is there, null when the store
// does not give it.
func TestCloudAccountWriteThatLosesARace(t *testing.T) {
	seeded := testService(t)
	account := addCloudAccount(t, seeded, "prod", storage.CloudProviderAWS)
	store := storeOf(t, seeded)
	service := teststorage.New(racedAccounts{store}, storage.Machine{}, storage.Readers{}, nil, nil)
	ref := storage.CloudAccountRef{Slug: "prod"}
	accountID := storage.PatchMember[string]{Set: true, Value: stringPointer("123456789012")}

	for name, test := range map[string]struct {
		write   func(context.Context) error
		code    apierr.Code
		details map[string]any
	}{
		"add": {
			write: func(ctx context.Context) error {
				_, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "lab", Provider: storage.CloudProviderAWS})
				return err
			},
			code:    apierr.CodeCloudAccountConflict,
			details: map[string]any{"cloud_account_id": nil, "field": nil},
		},
		"edit of the account ID": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{ProviderAccountID: accountID})
				return err
			},
			code:    apierr.CodeCloudAccountConflict,
			details: map[string]any{"cloud_account_id": nil, "field": "provider_account_id"},
		},
		"edit of the slug": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{Slug: stringPointer("lab")})
				return err
			},
			code:    apierr.CodeSlugInUse,
			details: map[string]any{"slug": "lab", "resource": "cloud_account", "id": nil},
		},
		"edit of the slug that removes the account ID": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{Slug: stringPointer("lab"), ProviderAccountID: storage.PatchMember[string]{Set: true}})
				return err
			},
			code:    apierr.CodeSlugInUse,
			details: map[string]any{"slug": "lab", "resource": "cloud_account", "id": nil},
		},
		"edit of the slug and the account ID": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{Slug: stringPointer("lab"), ProviderAccountID: accountID})
				return err
			},
			code:    apierr.CodeCloudAccountConflict,
			details: map[string]any{"cloud_account_id": nil, "field": nil},
		},
		"edit that only removes the account ID": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{ProviderAccountID: storage.PatchMember[string]{Set: true}})
				return err
			},
			code:    apierr.CodeCloudAccountConflict,
			details: map[string]any{"cloud_account_id": nil, "field": nil},
		},
		"edit of neither key": {
			write: func(ctx context.Context) error {
				_, err := service.EditCloudAccount(ctx, ref, storage.CloudAccountEdit{Name: stringPointer("Production")})
				return err
			},
			code:    apierr.CodeCloudAccountConflict,
			details: map[string]any{"cloud_account_id": nil, "field": nil},
		},
		"remove": {
			write: func(ctx context.Context) error {
				_, err := service.RemoveCloudAccount(ctx, ref)
				return err
			},
			code: apierr.CodeCloudAccountInUse,
			details: map[string]any{
				"cloud_account_id": extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String(),
				"bucket_count":     nil,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := test.write(t.Context())
			assertCode(t, err, test.code)
			var refused *apierr.Error
			if errors.As(err, &refused); !reflect.DeepEqual(refused.Details(), test.details) {
				t.Errorf("details = %v, want %v", refused.Details(), test.details)
			}
			if strings.ContainsAny(refused.Message(), "0123456789") {
				t.Errorf("message %q gives a number, which the store does not", refused.Message())
			}
			accounts, err := store.ListCloudAccounts(t.Context())
			if err != nil || !reflect.DeepEqual(accounts, []storage.CloudAccountRecord{account}) {
				t.Errorf("ListCloudAccounts() = (%+v, %v), want %+v alone", accounts, err, account)
			}
		})
	}
}

// TestAddBucketWhoseCloudAccountIsRemovedMeanwhile answers a Bucket whose
// cloud account is removed after the domain's check as one whose account
// was never there, and stores no Bucket.
func TestAddBucketWhoseCloudAccountIsRemovedMeanwhile(t *testing.T) {
	seeded := testService(t)
	account := addCloudAccount(t, seeded, "prod", storage.CloudProviderAWS)
	store := storeOf(t, seeded)
	raced := teststorage.New(racedAccounts{store}, storage.Machine{}, storage.Readers{}, nil, nil)
	logs := s3Bucket("logs", "us-east-1")
	logs.CloudAccount = &account.ID

	lost := refusedBucket(t, raced, logs, apierr.CodeCloudAccountNotFound)
	var refused *apierr.Error
	want := map[string]any{"cloud_account": extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String()}
	if errors.As(lost, &refused); !reflect.DeepEqual(refused.Details(), want) {
		t.Errorf("details = %v, want %v", refused.Details(), want)
	}
	// The account is gone now, so the domain's own check refuses the Bucket.
	if checked := refusedBucket(t, seeded, logs, apierr.CodeCloudAccountNotFound); lost.Error() != checked.Error() {
		t.Errorf("message = %q, want the check's %q", lost, checked)
	}
	if buckets, err := store.ListBuckets(t.Context()); err != nil || len(buckets) != 0 {
		t.Errorf("ListBuckets() = (%+v, %v), want none", buckets, err)
	}
}

func TestBucketBelongsToACloudAccountOfItsCloud(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	aws := addCloudAccount(t, service, "prod", storage.CloudProviderAWS)
	gcp := addCloudAccount(t, service, "project", storage.CloudProviderGCP)

	logs := s3Bucket("logs", "us-east-1")
	logs.CloudAccount = &aws.ID
	logs.Options["profile"] = "audit"
	created, _ := addBucket(t, service, logs)
	if created.CloudAccount == nil || *created.CloudAccount != aws.ID || created.Options["profile"] != "audit" {
		t.Fatalf("AddBucket() = %+v", created)
	}
	// Adding the recorded Bucket again without them keeps both.
	again, added := addBucket(t, service, s3Bucket("logs", "us-east-1"))
	if added || *again.CloudAccount != aws.ID || again.Options["profile"] != "audit" {
		t.Fatalf("AddBucket(again) = (%+v, %v)", again, added)
	}
	otherProfile := s3Bucket("logs", "us-east-1")
	otherProfile.Options["profile"] = "other"
	refusedBucket(t, service, otherProfile, apierr.CodeStorageConflict)

	// An S3 Bucket is not in a Google Cloud project, and a Bucket at a
	// custom endpoint is not on AWS.
	wrongCloud := s3Bucket("wrong-cloud", "us-east-1")
	wrongCloud.CloudAccount = &gcp.ID
	refusedBucket(t, service, wrongCloud, apierr.CodeInvalidRequest)
	minio := s3Bucket("minio", "us-east-1")
	minio.Options["endpoint_url"] = "https://minio.example.test"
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
	remote.Options["endpoint_url"] = "https://MINIO.example.test:443/"
	atEndpoint, added := addBucket(t, service, remote)
	if !added || atEndpoint.ID == onAWS.ID || atEndpoint.Endpoint() != "https://minio.example.test" {
		t.Fatalf("AddBucket(endpoint) = (%+v, %v)", atEndpoint, added)
	}
	// The endpoint is compared in its normalized form.
	same := s3Bucket("logs", "us-east-1")
	same.Options["endpoint_url"] = "https://minio.example.test"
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
	fits.Options["profile"] = strings.Repeat("é", 128)
	addBucket(t, service, fits)
	long := s3Bucket("other", "us-east-1")
	long.Options["profile"] = strings.Repeat("a", 129)
	refusedBucket(t, service, long, apierr.CodeInvalidRequest)
}

func TestEditedTags(t *testing.T) {
	base := map[string]string{"env": "prod", "team": "core"}
	for _, test := range []struct {
		name     string
		tags     map[string]string
		clearAll bool
		patch    map[string]*string
		want     map[string]string
	}{
		{"nil tags and patch", nil, false, nil, map[string]string{}},
		{"set on nil tags", nil, false, map[string]*string{"env": stringPointer("dev")}, map[string]string{"env": "dev"}},
		{"merge update add and delete", base, false, map[string]*string{"env": stringPointer("stage"), "owner": stringPointer("ops"), "team": nil, "missing": nil}, map[string]string{"env": "stage", "owner": "ops"}},
		{"clear all removes existing", base, true, nil, map[string]string{}},
		{"clear all then apply patch", base, true, map[string]*string{"owner": stringPointer("ops"), "env": nil}, map[string]string{"owner": "ops"}},
	} {
		got := storage.EditedTags(test.tags, test.clearAll, test.patch)
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: EditedTags = %v, want %v", test.name, got, test.want)
		}
	}
	if !reflect.DeepEqual(base, map[string]string{"env": "prod", "team": "core"}) {
		t.Errorf("input tags mutated to %v", base)
	}
}
