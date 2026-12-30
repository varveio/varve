// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestBucketAliasCatalogAndReservedSlugs(t *testing.T) {
	var schemes []string
	for _, protocol := range storage.Protocols() {
		for _, alias := range protocol.Aliases {
			schemes = append(schemes, alias.Scheme)
			gotProto, gotAlias, ok := storage.ProtocolOrAlias(alias.Scheme)
			if !ok || gotAlias == nil || gotProto.Name != protocol.Name || gotAlias.Scheme != alias.Scheme {
				t.Errorf("ProtocolOrAlias(%q) = (%q, %v, %t), want (%q, %q, true)", alias.Scheme, gotProto.Name, gotAlias, ok, protocol.Name, alias.Scheme)
			}
			if !storage.ReservedSlug(alias.Scheme) {
				t.Errorf("ReservedSlug(%q) = false, want true", alias.Scheme)
			}
		}
	}
	slices.Sort(schemes)
	if want := []string{"b2", "r2", "t3", "tigris"}; !slices.Equal(schemes, want) {
		t.Fatalf("catalog alias schemes = %v, want %v", schemes, want)
	}
}

func TestParseBucketURIWithOptionsExpandsAliasesToCanonicalIdentity(t *testing.T) {
	service := testService(t)
	account, _, err := service.AddCloudAccount(t.Context(), storage.NewCloudAccount{
		Name: "lab-aws", Provider: storage.CloudProviderAWS,
	})
	if err != nil {
		t.Fatal(err)
	}

	// t3://logs and canonical s3://logs with Tigris options must resolve to the
	// exact same Bucket identity and pass repeated-add checks cleanly.
	fromAlias, err := storage.ParseBucketURIWithOptions("t3://logs", nil)
	if err != nil {
		t.Fatalf("ParseBucketURIWithOptions(t3://logs) = %v", err)
	}
	created, added := addBucket(t, service, fromAlias)
	if !added || created.Provider != storage.BucketProviderS3 || created.Name != "logs" ||
		created.Endpoint() != "https://t3.storage.dev" || created.Region() != "auto" ||
		created.Options[storage.OptionPathStyle] != "false" {
		t.Fatalf("created from t3://logs = (%+v, %t)", created, added)
	}

	canonical := storage.NewBucket{
		Provider: storage.BucketProviderS3,
		Name:     "logs",
		Options: map[string]string{
			storage.OptionEndpointURL: "https://t3.storage.dev",
			storage.OptionRegion:      "auto",
			storage.OptionPathStyle:   "false",
		},
	}
	repeated, added := addBucket(t, service, canonical)
	if added || repeated.ID != created.ID || !storage.SameBucketSettings(repeated, created) {
		t.Fatalf("repeat canonical after t3:// = (%+v, %t), want same ID %v", repeated, added, created.ID)
	}

	fromTigris, err := storage.ParseBucketURIWithOptions("tigris://logs/", nil)
	if err != nil {
		t.Fatalf("ParseBucketURIWithOptions(tigris://logs/) = %v", err)
	}
	repeatedTigris, added := addBucket(t, service, fromTigris)
	if added || repeatedTigris.ID != created.ID {
		t.Fatalf("repeat tigris:// after t3:// = (%+v, %t), want same ID %v", repeatedTigris, added, created.ID)
	}

	// Caller override on path_style is preserved rather than overwritten by
	// Tigris's default "false", so it conflicts on repeated add.
	override, err := storage.ParseBucketURIWithOptions("t3://logs", map[string]string{storage.OptionPathStyle: "true"})
	if err != nil {
		t.Fatalf("ParseBucketURIWithOptions(t3://logs, path_style=true) = %v", err)
	}
	if override.Options[storage.OptionPathStyle] != "true" {
		t.Fatalf("override path_style = %q, want true", override.Options[storage.OptionPathStyle])
	}
	refusedBucket(t, service, override, apierr.CodeStorageConflict)

	// An expanded alias at a custom endpoint must never attach an AWS cloud account.
	withAccount, err := storage.ParseBucketURIWithOptions("t3://other-logs", nil)
	if err != nil {
		t.Fatal(err)
	}
	withAccount.CloudAccount = &account.ID
	err = refusedBucket(t, service, withAccount, apierr.CodeInvalidRequest)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Details()["field"] != "cloud_account_id" {
		t.Fatalf("cloud account on t3:// = %v, want field cloud_account_id", err)
	}

	// b2:// with explicit region expands offline and matches canonical B2 S3 bucket.
	b2Target, err := storage.ParseBucketURIWithOptions("b2://b2-logs", map[string]string{storage.OptionRegion: "us-east-005"})
	if err != nil {
		t.Fatalf("ParseBucketURIWithOptions(b2://) = %v", err)
	}
	b2Created, added := addBucket(t, service, b2Target)
	if !added || b2Created.Endpoint() != "https://s3.us-east-005.backblazeb2.com" ||
		b2Created.Region() != "us-east-005" || b2Created.Options[storage.OptionPathStyle] != "true" {
		t.Fatalf("b2 created = (%+v, %t)", b2Created, added)
	}

	// r2:// with explicit R2 endpoint expands offline with region=auto.
	const r2EP = "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
	r2Target, err := storage.ParseBucketURIWithOptions("r2://r2-logs", map[string]string{storage.OptionEndpointURL: r2EP})
	if err != nil {
		t.Fatalf("ParseBucketURIWithOptions(r2://) = %v", err)
	}
	r2Created, added := addBucket(t, service, r2Target)
	if !added || r2Created.Endpoint() != r2EP || r2Created.Region() != "auto" || r2Created.Options[storage.OptionPathStyle] != "true" {
		t.Fatalf("r2 created = (%+v, %t)", r2Created, added)
	}
}

func TestParseBucketURIWithOptionsRefusesPendingAndInvalidAliases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		uri     string
		options map[string]string
		field   string
	}{
		{"bare b2 pending", "b2://logs", nil, "uri"},
		{"bare r2 pending", "r2://logs", nil, "uri"},
		{"t3 with custom endpoint", "t3://logs", map[string]string{storage.OptionEndpointURL: "https://evil.example"}, "options.endpoint_url"},
		{"t3 with fips", "t3://logs", map[string]string{"fips": "true"}, "options.fips"},
		{"b2 with dualstack", "b2://logs", map[string]string{"dualstack": "true"}, "options.dualstack"},
		{"b2 with non-b2 endpoint", "b2://logs", map[string]string{storage.OptionEndpointURL: "https://evil.example"}, "options.endpoint_url"},
		{"b2 with invalid region", "b2://logs", map[string]string{storage.OptionRegion: "not-b2"}, "options.region"},
		{"r2 with non-r2 endpoint", "r2://logs", map[string]string{storage.OptionEndpointURL: "https://evil.example"}, "options.endpoint_url"},
		{"t3 with local swath option", "t3://logs", map[string]string{"ca_bundle": "/etc/ssl/cert.pem"}, "options.ca_bundle"},
		{"t3 with key suffix", "t3://logs/prefix/", nil, "uri"},
		{"t3 uppercase scheme", "T3://logs", nil, "uri"},
		{"t3 with userinfo secret", "t3://user:supersecret@logs", nil, "uri"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := storage.ParseBucketURIWithOptions(tc.uri, tc.options)
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != tc.field {
				t.Fatalf("ParseBucketURIWithOptions(%q, %v) = %v, want INVALID_REQUEST field %q", tc.uri, tc.options, err, tc.field)
			}
		})
	}
}

func TestPublicBucketAliasExpansionAndSecurityBoundary(t *testing.T) {
	// Public-safe offline aliases succeed and preserve literal key bytes.
	for _, tc := range []struct {
		name          string
		uri           string
		options       map[string]string
		wantPath      string
		wantEndpoint  string
		wantRegion    string
		wantPathStyle string
	}{
		{
			name:          "t3 with tricky key bytes",
			uri:           "t3://public-bkt/logs/a%2Fb/../c//d",
			wantPath:      "logs/a%2Fb/../c//d",
			wantEndpoint:  "https://t3.storage.dev",
			wantRegion:    "auto",
			wantPathStyle: "false",
		},
		{
			name:          "tigris root",
			uri:           "tigris://public-bkt/",
			wantPath:      "",
			wantEndpoint:  "https://t3.storage.dev",
			wantRegion:    "auto",
			wantPathStyle: "false",
		},
		{
			name:          "b2 with explicit valid region",
			uri:           "b2://public-bkt/logs/",
			options:       map[string]string{storage.OptionRegion: "us-east-005"},
			wantPath:      "logs/",
			wantEndpoint:  "https://s3.us-east-005.backblazeb2.com",
			wantRegion:    "us-east-005",
			wantPathStyle: "true",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bucket, path, aliased, err := storage.SplitPublicBucketURI(tc.uri, tc.options)
			if err != nil || !aliased || path != tc.wantPath {
				t.Fatalf("SplitPublicBucketURI(%q) = (%+v, %q, %t, %v)", tc.uri, bucket, path, aliased, err)
			}
			record, err := storage.NewPublicBucketRecord(bucket)
			if err != nil {
				t.Fatalf("NewPublicBucketRecord = %v", err)
			}
			if !record.PublicEndpoint() || !record.Anonymous || !record.LiveListing ||
				record.Endpoint() != tc.wantEndpoint || record.Region() != tc.wantRegion ||
				record.Options[storage.OptionPathStyle] != tc.wantPathStyle {
				t.Fatalf("record = %+v, want endpoint %q region %q path_style %q", record, tc.wantEndpoint, tc.wantRegion, tc.wantPathStyle)
			}

			// Mutating the expanded endpoint before NewPublicBucketRecord must
			// fail closed.
			tampered := bucket
			tampered.Options = maps.Clone(bucket.Options)
			tampered.Options[storage.OptionEndpointURL] = "https://evil.example"
			if _, err := storage.NewPublicBucketRecord(tampered); err == nil {
				t.Fatal("NewPublicBucketRecord accepted a tampered endpoint_url")
			}
		})
	}

	// Direct callers of NewPublicBucketRecord can never pass endpoint_url.
	_, err := storage.NewPublicBucketRecord(storage.NewBucket{
		Provider: storage.BucketProviderS3,
		Name:     "public-bkt",
		Options: map[string]string{
			storage.OptionEndpointURL: "https://t3.storage.dev",
			storage.OptionRegion:      "auto",
		},
	})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != "options.endpoint_url" {
		t.Fatalf("direct endpoint_url on NewPublicBucketRecord = %v, want INVALID_REQUEST field options.endpoint_url", err)
	}

	// Refused public alias requests.
	for _, tc := range []struct {
		name    string
		uri     string
		options map[string]string
		field   string
	}{
		{"r2", "r2://bkt/logs/", nil, "uri"},
		{"bare b2", "b2://bkt/logs/", nil, "uri"},
		{"b2 invalid region", "b2://bkt/logs/", map[string]string{storage.OptionRegion: "us-east-1"}, "options.region"},
		{"t3 with evil endpoint", "t3://bkt/logs/", map[string]string{storage.OptionEndpointURL: "https://evil.example"}, "options.endpoint_url"},
		{"t3 with tigris endpoint explicit", "t3://bkt/logs/", map[string]string{storage.OptionEndpointURL: "https://t3.storage.dev"}, "options.endpoint_url"},
		{"t3 with profile", "t3://bkt/logs/", map[string]string{storage.OptionProfile: "prod"}, "options.profile"},
		{"t3 with requester_pays", "t3://bkt/logs/", map[string]string{"requester_pays": "true"}, "options.requester_pays"},
		{"t3 with local ca_bundle", "t3://bkt/logs/", map[string]string{"ca_bundle": "/etc/ssl/cert.pem"}, "options.ca_bundle"},
		{"b2 with explicit endpoint", "b2://bkt/logs/", map[string]string{storage.OptionEndpointURL: "https://s3.us-east-005.backblazeb2.com"}, "options.endpoint_url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := storage.SplitPublicBucketURI(tc.uri, tc.options)
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != tc.field {
				t.Fatalf("SplitPublicBucketURI(%q, %v) = %v, want INVALID_REQUEST field %q", tc.uri, tc.options, err, tc.field)
			}
		})
	}
}

func TestExistingStorageWithAliasSlugRemainsReachableByID(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	store := storeOf(t, service)

	// Simulate an existing pre-upgrade Bucket whose slug happens to be "r2".
	id := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	record := storage.BucketRecord{
		ID:                 id,
		Slug:               "r2",
		Provider:           storage.BucketProviderGCS,
		Namespace:          "gcs",
		Name:               "legacy-bucket",
		LiveListing:        true,
		InventoryRetention: storage.RetentionTwo,
		Reader:             storage.ReaderServer,
		CreatedAt:          time.Unix(0, 0),
		UpdatedAt:          time.Unix(0, 0),
	}
	if _, _, err := store.AddBucket(ctx, storage.BucketAddition{
		Record: record,
		Admit:  func() error { return nil },
		Repeat: func(storage.Resource) error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetBucketByID(ctx, id)
	if err != nil || got.Slug != "r2" {
		t.Fatalf("GetBucketByID = (%+v, %v), want legacy bucket with slug r2", got, err)
	}
	storageID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: id}}
	updated, err := service.UpdateStorage(ctx, storage.StorageRef{ID: &storageID}, storage.StorageUpdate{
		LiveListing: new(false),
	})
	if err != nil || updated.Bucket == nil || updated.Bucket.Slug != "r2" {
		t.Fatalf("UpdateStorage by ID = (%+v, %v), want legacy bucket reachable by ID", updated, err)
	}
}
