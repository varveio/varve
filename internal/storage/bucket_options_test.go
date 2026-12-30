// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"maps"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// wantOptionRefusal fails the test unless err is INVALID_REQUEST of field with
// message.
func wantOptionRefusal(t *testing.T, err error, field, message string) {
	t.Helper()
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidRequest || refused.Details()["field"] != field || refused.Message() != message {
		t.Errorf("error = %v, want INVALID_REQUEST of %s: %s", err, field, message)
	}
}

// TestVercelBlobStoreIsAddedByItsDescription adds a store of a protocol Varve
// has only names for, bound by its stored code, and refuses what Swath's
// description of it refuses.
func TestVercelBlobStoreIsAddedByItsDescription(t *testing.T) {
	service := testService(t)
	store := func(uri string, options map[string]string) storage.NewBucket {
		t.Helper()
		bucket, err := storage.ParseBucketURI(uri)
		if err != nil {
			t.Fatal(err)
		}
		bucket.Options, bucket.Slug = options, stringPointer("blobs")
		return bucket
	}
	const token = "PHOTOS_READ_WRITE_TOKEN"

	public := store("vercel://store_a1B2", nil)
	public.Anonymous = boolPointer(true)
	priced := store("vercel://store_a1B2", nil)
	priced.Pricing.Region = stringPointer("eastus")
	for _, test := range []struct {
		bucket         storage.NewBucket
		field, message string
	}{
		{store("vercel://photos", nil), "uri", `"uri" must be vercel://STORE, and "photos" is not a valid store id`},
		{store("vercel://store_a1B2", map[string]string{"token_env": "photos-token"}), "options.token_env", ""},
		{store("vercel://store_a1B2", map[string]string{"token_env": "AWS_SECRET_ACCESS_KEY"}), "options.token_env", ""},
		{store("vercel://store_a1B2", map[string]string{"region": "iad1"}), "options.region", `"options.region" is not an option of a Vercel Blob store`},
		{priced, "pricing_settings.region", `"pricing_settings.region" is not taken by a Vercel Blob store`},
		{public, "anonymous", `"anonymous" is not taken by a Vercel Blob store: Vercel Blob has no reads without credentials`},
	} {
		_, _, err := service.AddBucket(t.Context(), test.bucket)
		if test.message == "" {
			// Swath words the refusal of a value its pattern does not match.
			assertField(t, err, apierr.CodeInvalidRequest, test.field)
			continue
		}
		wantOptionRefusal(t, err, test.field, test.message)
	}
	assertNothingCreated(t, service)

	added, _ := addBucket(t, service, store("vercel://store_a1B2/", map[string]string{"token_env": token}))
	if added.Provider != "vercel_blob" || added.Namespace != "vercel_blob" || added.Name != "store_a1B2" || !maps.Equal(added.Options, map[string]string{"token_env": token}) {
		t.Fatalf("AddBucket(vercel) = %+v", added)
	}
	if _, _, err := added.Source(true, ""); err == nil {
		t.Error("Source(anonymous) of a Vercel Blob store is not refused")
	}
}

// TestAddBucketWithReceiptSkipsLookupForAzure checks that an Azure container
// has no location the server looks up: LookupLocation reports the lookup
// skipped, and without it reports false.
func TestAddBucketWithReceiptSkipsLookupForAzure(t *testing.T) {
	for _, lookup := range []bool{false, true} {
		service := testService(t)
		bucket, err := storage.ParseBucketURI("az://mediastore/media")
		if err != nil {
			t.Fatal(err)
		}
		bucket.LookupLocation = lookup
		_, created, skipped, err := service.AddBucketWithReceipt(t.Context(), bucket)
		if err != nil || !created || skipped != lookup {
			t.Errorf("lookup=%t: created=%t, skipped=%t, err=%v; want created=true, skipped=%t", lookup, created, skipped, err, lookup)
		}
	}
}

// TestUpdateStorageChangesABucketsOptions sets and removes options of an S3
// Bucket at an endpoint, and refuses an option its protocol does not have,
// null included, one that says which Bucket it is, and one it needs.
func TestUpdateStorageChangesABucketsOptions(t *testing.T) {
	const endpoint = "https://minio.example.test"
	asAdded := map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "false", "profile": "lab"}
	for _, test := range []struct {
		name    string
		options map[string]*string
		want    map[string]string
		field   string
		message string
	}{
		{
			name:    "set and removed",
			options: map[string]*string{"requester_pays": new("true"), "profile": nil},
			want:    map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "false", "requester_pays": "true"},
		},
		{
			name:    "a removed path style is written out again",
			options: map[string]*string{"path_style": nil},
			want:    map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "true", "profile": "lab"},
		},
		{
			name:    "the endpoint it has",
			options: map[string]*string{"endpoint_url": new("https://MINIO.example.test:443/")},
			want:    asAdded,
		},
		{
			name:    "an unknown option",
			options: map[string]*string{"token_env": new("X")},
			field:   "options.token_env", message: `"options.token_env" is not an option of an S3 Bucket`,
		},
		{
			name:    "an unknown option removed",
			options: map[string]*string{"token_env": nil},
			field:   "options.token_env", message: `"options.token_env" is not an option of an S3 Bucket`,
		},
		{
			name:    "another endpoint",
			options: map[string]*string{"endpoint_url": new("https://other.example.test")},
			field:   "options.endpoint_url", message: `"options.endpoint_url" says which Bucket this is and never changes`,
		},
		{
			name:    "no endpoint",
			options: map[string]*string{"endpoint_url": nil},
			field:   "options.endpoint_url", message: `"options.endpoint_url" says which Bucket this is and never changes`,
		},
		{
			name:    "no region",
			options: map[string]*string{"region": nil},
			field:   "options.region", message: `"options.region" is needed by an S3 Bucket`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := testService(t)
			bucket := s3Bucket("example-archive", "us-east-1")
			bucket.Options = maps.Clone(asAdded)
			added, _ := addBucket(t, service, bucket)

			_, err := service.UpdateStorage(t.Context(), storage.StorageRef{Slug: added.Slug}, storage.StorageUpdate{Options: test.options})
			want := test.want
			if test.field != "" {
				wantOptionRefusal(t, err, test.field, test.message)
				want = asAdded
			} else if err != nil {
				t.Fatal(err)
			}
			stored, err := storeOf(t, service).GetBucketByID(t.Context(), added.ID)
			if err != nil || !maps.Equal(stored.Options, want) {
				t.Errorf("stored options = %v, %v; want %v", stored.Options, err, want)
			}
		})
	}
}

// TestABucketAddressHoldsNoUser refuses an address with a user and a password
// before the Bucket's name, without repeating either.
func TestABucketAddressHoldsNoUser(t *testing.T) {
	for uri, form := range map[string]string{
		"gs://dana:hunter2@archive":              "gs://BUCKET",
		"s3://dana:hunter2@archive":              "s3://BUCKET",
		"az://dana:hunter2@mediastore/images":    "az://ACCOUNT/CONTAINER",
		"vercel://dana:hunter2@store_a1B2c3D4e5": "vercel://STORE",
	} {
		_, _, err := storage.SplitBucketURI(uri + "/2026/a@b")
		wantOptionRefusal(t, err, "uri", `"uri" must be `+form)
	}
	if _, path, err := storage.SplitBucketURI("s3://archive/2026/a@b?c#d"); err != nil || path != "2026/a@b?c#d" {
		t.Errorf("SplitBucketURI() = %q, %v; want the key as it is", path, err)
	}
}

// TestABucketKeepsAnEndpointItCannotRead reads a stored endpoint this version
// refuses: the Bucket is marked, and still is not one of AWS itself.
func TestABucketKeepsAnEndpointItCannotRead(t *testing.T) {
	const endpoint = "https://store.example/a%25b"
	record := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: endpoint, Name: "archive"}
	if err := storage.DecodeBucketSettings(&record, storage.StoredBucketSettings{Options: []byte(`{"region":"us-east-1","endpoint_url":"` + endpoint + `","path_style":"true"}`)}); err != nil {
		t.Fatal(err)
	}
	if !record.UnreadSettings || record.Endpoint() != endpoint {
		t.Errorf("record = unread %t, endpoint %q; want unread, %q", record.UnreadSettings, record.Endpoint(), endpoint)
	}

	// Cloud Storage has no endpoint of its own to keep.
	record = storage.BucketRecord{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive"}
	if err := storage.DecodeBucketSettings(&record, storage.StoredBucketSettings{Options: []byte(`{"endpoint_url":"https://store.example"}`)}); err != nil {
		t.Fatal(err)
	}
	if !record.UnreadSettings || len(record.Options) != 0 {
		t.Errorf("record = unread %t, options %v; want unread and none", record.UnreadSettings, record.Options)
	}
}
