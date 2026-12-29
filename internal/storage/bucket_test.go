// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// s3Bucket is an S3 bucket name in region, as createStorage states it.
func s3Bucket(name, region string) storage.NewBucket {
	return storage.NewBucket{Provider: storage.BucketProviderS3, Name: name, Options: map[string]string{"region": region}}
}

// addBucket adds bucket, failing the test on a refusal, and reports
// whether it was added.
func addBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket) (storage.BucketRecord, bool) {
	t.Helper()
	resource, added, err := service.AddBucket(context.Background(), bucket)
	if err != nil {
		t.Fatalf("AddBucket(%s) = %v", bucket.Name, err)
	}

	return *resource.Bucket, added
}

// refusedBucket fails the test unless adding bucket is refused with want.
func refusedBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket, want apierr.Code) error {
	t.Helper()
	_, _, err := service.AddBucket(context.Background(), bucket)
	assertCode(t, err, want)

	return err
}

func TestBucketCreationStoresBindingAndIsIdempotent(t *testing.T) {
	service := testService(t)
	bucket := s3Bucket("example-bucket", "us-east-1")
	bucket.Options["endpoint_url"] = "HTTP://LOCALHOST:80/"
	bucket.Options["path_style"] = "true"

	created, added := addBucket(t, service, bucket)
	if !added || created.Slug != "example-bucket" || created.Provider != storage.BucketProviderS3 {
		t.Fatalf("Bucket identity = %+v", created)
	}
	if created.Endpoint() != "http://localhost" || created.Options["path_style"] != "true" {
		t.Fatalf("Bucket binding = %+v", created)
	}

	again, added := addBucket(t, service, bucket)
	if added || again.ID != created.ID {
		t.Fatalf("idempotent AddBucket = (%+v, %v)", again, added)
	}

	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: created.ID}}
	record, err := storeOf(t, service).GetRegisteredPath(context.Background(), id.Owner(), "")
	if err != nil || record.Path != "" {
		t.Fatalf("empty Bucket Prefix = (%+v, %v)", record, err)
	}
}

func TestBucketCreationConflictsAndEndpointIdentity(t *testing.T) {
	service := testService(t)
	first, _ := addBucket(t, service, s3Bucket("archive", "one"))

	refusedBucket(t, service, s3Bucket("archive", "two"), apierr.CodeStorageConflict)
	pathStyle := s3Bucket("archive", "one")
	pathStyle.Options["path_style"] = "true"
	refusedBucket(t, service, pathStyle, apierr.CodeStorageConflict)
	renamed := s3Bucket("archive", "one")
	renamed.Slug = stringPointer("renamed")
	refusedBucket(t, service, renamed, apierr.CodeStorageConflict)

	remote := s3Bucket("archive", "one")
	remote.Options["endpoint_url"] = "https://objects.example.test/"
	refusedBucket(t, service, remote, apierr.CodeSlugRequired)
	remote.Slug = stringPointer("remote-archive")
	second, added := addBucket(t, service, remote)
	if !added || second.ID == first.ID {
		t.Fatalf("same name at another endpoint = (%+v, %v)", second, added)
	}
}

func TestGCSBucketCreationUsesNativeBinding(t *testing.T) {
	service := testService(t)
	created, added := addBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "archive"})
	if !added || created.Provider != storage.BucketProviderGCS || created.Options != nil || !created.Pricing.IsZero() {
		t.Fatalf("GCS AddBucket = (%+v, %v)", created, added)
	}

	refusedBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "other", Pricing: storage.BucketPricing{Location: stringPointer("us-east-1")}}, apierr.CodeInvalidRequest)

	// A location given is kept lowercase.
	explicit, _ := addBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "logs", Pricing: storage.BucketPricing{Location: stringPointer("EU"), LocationType: stringPointer("multi-region")}})
	if *explicit.Pricing.Location != "eu" || *explicit.Pricing.LocationType != "multi-region" {
		t.Fatalf("explicit location = %+v", explicit)
	}

	// Added again without a location, it is the same Bucket, and keeps it.
	again, added := addBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "logs"})
	if added || again.ID != explicit.ID || again.Pricing.Location == nil || *again.Pricing.Location != "eu" {
		t.Fatalf("re-added without a location = (%+v, %v)", again, added)
	}

	stored, err := storeOf(t, service).GetBucketByID(context.Background(), explicit.ID)
	if err != nil || stored.Pricing.Location == nil || *stored.Pricing.Location != "eu" {
		t.Fatalf("stored after the re-add = (%+v, %v)", stored, err)
	}
}

func TestGCSBucketLocationValidation(t *testing.T) {
	service := testService(t)
	gcs := func(region, locationType *string, dualRegions ...string) storage.NewBucket {
		return storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "a", Pricing: storage.BucketPricing{Location: region, LocationType: locationType, DataLocations: dualRegions}}
	}
	cases := []storage.NewBucket{
		gcs(stringPointer("us-central1"), nil),
		gcs(nil, stringPointer("region")),
		gcs(stringPointer("us-central1"), stringPointer("zone")),
		gcs(stringPointer("us"), stringPointer("multi-region"), "us-central1", "us-east1"),
		gcs(stringPointer("us"), stringPointer("dual-region"), "us-central1"),
		gcs(stringPointer("us"), stringPointer("dual-region"), "us-east1", "US-EAST1"),
	}
	for _, bucket := range cases {
		refusedBucket(t, service, bucket, apierr.CodeInvalidRequest)
	}
}

func TestBucketCreationValidation(t *testing.T) {
	service := testService(t)
	invalidEndpoints := []string{
		"",
		"ftp://objects.example.test",
		"https://user@objects.example.test",
		"https://objects.example.test?query=yes",
		"https://objects.example.test?",
		"https://objects.example.test#fragment",
		"https://objects.example.test#",
	}
	cases := []storage.NewBucket{
		s3Bucket("", "us-east-1"),
		s3Bucket(" bucket", "us-east-1"),
		s3Bucket("bucket/name", "us-east-1"),
		s3Bucket("bucket\x00name", "us-east-1"),
		s3Bucket("bucket", ""),
		s3Bucket("bucket", "us_east_1"),
	}
	for _, endpoint := range invalidEndpoints {
		bucket := s3Bucket("bucket", "us-east-1")
		bucket.Options["endpoint_url"] = endpoint
		cases = append(cases, bucket)
	}

	for _, bucket := range cases {
		refusedBucket(t, service, bucket, apierr.CodeInvalidRequest)
	}

	preserved := s3Bucket("Bucket_Name", "US-EAST-1")
	preserved.Slug = stringPointer("bucket-name")
	preserved.Options["endpoint_url"] = "https://objects.example.test"
	created, _ := addBucket(t, service, preserved)
	if created.Name != "Bucket_Name" || created.Region() != "US-EAST-1" {
		t.Fatalf("preserved Bucket fields = %+v", created)
	}
}

func stringPointer(value string) *string {
	return &value
}

func boolPointer(value bool) *bool {
	return &value
}

func TestStorageSlugConflictsAcrossFilesystemsAndBuckets(t *testing.T) {
	ctx := context.Background()
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	parent := t.TempDir()
	archiveRoot := filepath.Join(parent, "archive")
	lakeRoot := filepath.Join(parent, "lake")
	for _, root := range []string{archiveRoot, lakeRoot} {
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	archiveAlias := "archive"
	archive, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: archiveRoot, Slug: &archiveAlias})
	if err != nil {
		t.Fatal(err)
	}
	addBucket(t, service, s3Bucket("lake", "one"))

	err = refusedBucket(t, service, s3Bucket("archive", "one"), apierr.CodeSlugRequired)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Details()["candidate"] != "archive" || portable.Details()["reason"] != "in_use" {
		t.Fatalf("slug conflict details = %#v", portable.Details())
	}
	explicit := s3Bucket("archive", "one")
	explicit.Slug = stringPointer("archive")
	err = refusedBucket(t, service, explicit, apierr.CodeSlugInUse)
	if !errors.As(err, &portable) || portable.Details()["id"] != archive.Resource.ID().String() {
		t.Fatalf("slug in use details = %#v", portable.Details())
	}

	lakeSlug := "lake"
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: lakeRoot, Slug: &lakeSlug})
	assertCode(t, err, apierr.CodeSlugInUse)
}

func TestReservedSlugsAreRefused(t *testing.T) {
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	reservedSlugs := []string{"id", "inventories", "new", "file", "s3", "gs"}
	for _, protocol := range storage.Protocols() {
		for _, alias := range protocol.Aliases {
			reservedSlugs = append(reservedSlugs, alias.Scheme)
		}
	}
	for _, reserved := range reservedSlugs {
		slug := reserved
		_, err := service.AddFilesystem(context.Background(), storage.NewFilesystem{Folder: t.TempDir(), Slug: &slug})
		switch slug {
		case "id", "inventories", "new":
			if err != nil {
				t.Fatalf("adding a Filesystem with slug %q: %v", slug, err)
			}
			continue
		default:
			assertCode(t, err, apierr.CodeInvalidRequest)
		}

		explicit := s3Bucket("archive", "one")
		explicit.Slug = &slug
		refusedBucket(t, service, explicit, apierr.CodeInvalidRequest)

		// A Bucket whose name gives a reserved slug needs an explicit one,
		// as one whose slug is already in use does.
		refusedBucket(t, service, s3Bucket(reserved, "one"), apierr.CodeSlugRequired)
	}

	explicit := s3Bucket("new", "one")
	explicit.Slug = stringPointer("new-data")
	if created, _ := addBucket(t, service, explicit); created.Slug != "new-data" {
		t.Fatalf("a reserved name under another slug = %+v", created)
	}

	// A single letter is refused as the slug of a storage or a machine,
	// and the refusal says why: a target reads it before a colon. A cloud
	// account's slug, which no target reads so, is only reserved.
	_, err := service.AddFilesystem(context.Background(), storage.NewFilesystem{Folder: t.TempDir(), Slug: stringPointer("g")})
	var refused *apierr.Error
	if want := `"slug" "g" is reserved: a single letter before a colon reads as a Windows drive`; !errors.As(err, &refused) || refused.Message() != want {
		t.Errorf("adding a Filesystem with slug g = %v, want %q", err, want)
	}
	_, err = service.UpdateRecordMachine(context.Background(), storage.MachineUpdate{Slug: stringPointer("g")})
	if want := `"slug" is reserved: a single letter before a colon reads as a Windows drive`; !errors.As(err, &refused) || refused.Message() != want {
		t.Errorf("naming the machine g = %v, want %q", err, want)
	}
	_, _, err = service.AddCloudAccount(context.Background(), storage.NewCloudAccount{Name: "lab", Slug: stringPointer("g"), Provider: storage.CloudProviderAWS})
	if want := `slug is reserved`; !errors.As(err, &refused) || refused.Message() != want {
		t.Errorf("adding a cloud account with slug g = %v, want %q", err, want)
	}
}

func TestBucketSlugIsItsNameUnchanged(t *testing.T) {
	service := testService(t)
	for _, name := range []string{"my.data", "my_data", "my-data"} {
		if created, _ := addBucket(t, service, s3Bucket(name, "one")); created.Slug != name {
			t.Fatalf("Bucket %q = %+v", name, created)
		}
	}

	// The same name with another provider has no free slug of its own.
	gcs := storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "my.data"}
	refusedBucket(t, service, gcs, apierr.CodeSlugRequired)
	gcs.Slug = stringPointer("gcs.my_data")
	if created, _ := addBucket(t, service, gcs); created.Slug != "gcs.my_data" {
		t.Fatalf("second my.data under a given slug = %+v", created)
	}

	// A name that is not a slug as written is not rewritten into one.
	refusedBucket(t, service, s3Bucket("My.Data", "one"), apierr.CodeSlugRequired)
}

func TestReaddingABucketWithoutASlugKeepsItsSlug(t *testing.T) {
	service := testService(t)
	// Each stored slug differs from the bucket name.
	for name, stored := range map[string]string{"old.data": "old-data", "My.Data": "my-data"} {
		named := s3Bucket(name, "one")
		named.Slug = stringPointer(stored)
		first, _ := addBucket(t, service, named)

		again, added := addBucket(t, service, s3Bucket(name, "one"))
		if added || again.ID != first.ID || again.Slug != stored {
			t.Fatalf("re-adding %q without a slug = (%+v, %v)", name, again, added)
		}
		named.Slug = stringPointer("other")
		refusedBucket(t, service, named, apierr.CodeStorageConflict)
	}
}

func TestSlugLengthAndTypedIDShape(t *testing.T) {
	ctx := context.Background()
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	longest := s3Bucket("long", "one")
	longest.Slug = stringPointer(strings.Repeat("a", 222))
	if created, _ := addBucket(t, service, longest); created.Slug != *longest.Slug {
		t.Fatalf("222-character slug = %+v", created)
	}
	tooLong := s3Bucket("longer", "one")
	tooLong.Slug = stringPointer(strings.Repeat("a", 223))
	refusedBucket(t, service, tooLong, apierr.CodeInvalidRequest)

	// Registered or not, compound or not, a type code, `_` and 20 base32hex
	// characters read as an ID.
	for _, idShaped := range []string{"fs_ck000000041061050o3g", "bk_ck000000041061050o3g", "zz_ck000000041061050o3g", "a_b_ck000000041061050o3g", "bk_inv_ck000000041061050o3g"} {
		slug := idShaped
		explicit := s3Bucket("archive", "one")
		explicit.Slug = &slug
		refusedBucket(t, service, explicit, apierr.CodeInvalidRequest)

		refusedBucket(t, service, s3Bucket(idShaped, "one"), apierr.CodeSlugRequired)

		filesystemSlug := idShaped
		_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir(), Slug: &filesystemSlug})
		assertCode(t, err, apierr.CodeInvalidRequest)
	}

	// One character short of an ID is an ordinary slug.
	addBucket(t, service, s3Bucket("fs_ck000000041061050o3", "one"))
}

func TestBucketLiveListingDefaultPreservesExistingSetting(t *testing.T) {
	service := testService(t)
	request := s3Bucket("example-bucket", "us-east-1")
	created, added := addBucket(t, service, request)
	if !added || !created.LiveListing {
		t.Fatalf("new Bucket live_listing = %t, want true", created.LiveListing)
	}

	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: created.ID}}
	if _, err := service.UpdateStorage(t.Context(), storage.StorageRef{ID: &id}, storage.StorageUpdate{LiveListing: new(false)}); err != nil {
		t.Fatal(err)
	}
	repeated, added := addBucket(t, service, request)
	if added || repeated.LiveListing {
		t.Fatalf("repeated Bucket live_listing = %t, want stored false", repeated.LiveListing)
	}
}

// TestBucketLocationIsLookedUpByTheServicesReader: lookup_location asks
// the service's location reader: the region it finds is the Bucket's, and
// a refusal it answers is the addition's answer.
func TestBucketLocationIsLookedUpByTheServicesReader(t *testing.T) {
	asked, region := "us-east-1", "eu-west-2"
	bucket := storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Options: map[string]string{"region": asked}, LookupLocation: true}
	found := testServiceWith(t, storage.Machine{}, storage.Readers{Locations: func(context.Context, storage.BucketRecord) (storage.BucketLocation, error) {
		return storage.BucketLocation{Region: &region}, nil
	}})
	resource, _, err := found.AddBucket(t.Context(), bucket)
	if err != nil || resource.Bucket.Region() != region {
		t.Fatalf("a Bucket whose region the reader finds = %+v, %v", resource.Bucket, err)
	}

	refused := testServiceWith(t, storage.Machine{}, storage.Readers{Locations: storage.NoLocationLookup})
	_, _, err = refused.AddBucket(t.Context(), bucket)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != "lookup_location" {
		t.Fatalf("a lookup the server refuses = %v, want INVALID_REQUEST of lookup_location", err)
	}
	assertNothingCreated(t, refused)
}

// TestRepeatedAddLooksUpNoBucketItsClientsRead adds a recorded Bucket again,
// asking for its location. A server whose clients read their Buckets
// themselves asks the provider nothing when the recorded reader is client,
// whatever reader the request gives
// (api/v1/spec/api/schemas/CreateStorageRequest.md#lookup_location).
func TestRepeatedAddLooksUpNoBucketItsClientsRead(t *testing.T) {
	client, server := storage.ReaderClient, storage.ReaderServer
	for _, test := range []struct {
		name     string
		recorded storage.BucketReader
		asked    *storage.BucketReader
		lookups  int
	}{
		{"recorded client, no reader asked", client, nil, 0},
		{"recorded client, server asked", client, &server, 0},
		{"recorded server, no reader asked", server, nil, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			lookups := 0
			service := testServiceWith(t, storage.Machine{}, storage.Readers{Locations: func(_ context.Context, bucket storage.BucketRecord) (storage.BucketLocation, error) {
				lookups++
				return *bucket.Location(), nil
			}})
			service.SetPlacement(storage.Placement{DefaultBucketReader: server, ClientsRead: true})
			bucket := s3Bucket("example-archive", "us-east-1")
			bucket.Reader = &test.recorded
			addBucket(t, service, bucket)

			bucket.Reader, bucket.LookupLocation = test.asked, true
			_, created, err := service.AddBucket(t.Context(), bucket)
			if lookups != test.lookups {
				t.Errorf("the repeated add looked the location up %d times, want %d", lookups, test.lookups)
			}
			if test.lookups > 0 {
				if err != nil || created {
					t.Errorf("the repeated add = (created %t, %v), want the recorded Bucket", created, err)
				}
				return
			}
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != "lookup_location" {
				t.Errorf("the repeated add = %v, want INVALID_REQUEST of lookup_location", err)
			}
		})
	}
}
