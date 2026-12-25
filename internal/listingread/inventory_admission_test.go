// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestInventoryAdmissionByEntity admits a Filesystem's swath listing for use
// by the Filesystem it lists and refuses it for another: a Filesystem is its
// registered root, and each resource takes only its own current-entry
// schema.
func TestInventoryAdmissionByEntity(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	attach := func(id extid.StorageID, location string) error {
		_, err := listingread.AttachBucketHandleForTest(ctx, record.home.DatabasePath(), id, location)
		return err
	}

	s3Bucket := swathtest.StorageIDOf(t, record.SwathTestBucket(t, "fixture-bucket"))
	created, root := record.InventoryFilesystem(t)
	filesystem := swathtest.StorageIDOf(t, created)
	other, _ := record.InventoryFilesystem(t)
	otherFilesystem := swathtest.StorageIDOf(t, other)
	attached := func() storage.InventoryHandleRecord {
		t.Helper()
		handle, ok, err := record.store.GetInventoryHandle(ctx, filesystem)
		if err != nil || !ok {
			t.Fatalf("Filesystem inventory = (%+v, %t, %v)", handle, ok, err)
		}
		return handle
	}

	local := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	trailing := swathtest.LocalAt(t, swathtest.LocalNames, root+"/")
	oneFilesystem := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, oneFilesystem, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})

	for _, accepted := range []struct {
		name     string
		id       extid.StorageID
		location string
	}{
		{"Filesystem root", filesystem, local},
		{"a --one-file-system listing", filesystem, oneFilesystem},
		{"Filesystem root with a trailing separator, names only", filesystem, trailing},
	} {
		if err := attach(accepted.id, accepted.location); err != nil {
			t.Fatalf("%s: attach = %v", accepted.name, err)
		}
	}
	read := attached()
	if read.Location != trailing {
		t.Fatalf("Filesystem inventory = %+v, want %s", read, trailing)
	}

	noDirs := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, noDirs, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}, map[string]any{"filter": "no_dirs", "value": nil}}
	})
	bucketOneFilesystem := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.EditManifest(t, bucketOneFilesystem, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	wholeWithPrefix := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, wholeWithPrefix, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"].(map[string]any)["prefix"] = "dir/"
	})
	bucketWholeWithPrefix := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.EditManifest(t, bucketWholeWithPrefix, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"].(map[string]any)["prefix"] = "logs/"
	})
	for _, refused := range []struct {
		name     string
		id       extid.StorageID
		location string
		reason   string
	}{
		{"another Filesystem's root", otherFilesystem, local, "source.uri"},
		{"a --no-dirs listing", filesystem, noDirs, "coverage.filters"},
		{"a whole Filesystem listing that names a prefix", filesystem, wholeWithPrefix, "scope.prefix"},
		{"a whole Bucket listing that names a prefix", s3Bucket, bucketWholeWithPrefix, "scope.prefix"},
		{"a Bucket listing filtered by one_filesystem", s3Bucket, bucketOneFilesystem, "coverage.filters"},
		{"a bucket listing for a Filesystem", filesystem, swathtest.Dataset(t, swathtest.S3Objects), "schema swath/s3-objects/v1 is not a Filesystem inventory"},
		{"a tree listing for a bucket", s3Bucket, local, "schema swath/local-entries/v1 is not a Bucket inventory"},
	} {
		err := attach(refused.id, refused.location)
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("%s: attach = %v, want INVALID_REQUEST", refused.name, err)
		}
		reasons, _ := portable.Details()["reasons"].([]string)
		if len(reasons) != 1 || !strings.Contains(reasons[0], refused.reason) {
			t.Fatalf("%s: reasons = %q, want one naming %q", refused.name, reasons, refused.reason)
		}
	}

	// A refused replacement leaves the attached inventory in place.
	if after := attached(); !reflect.DeepEqual(after, read) {
		t.Fatalf("Filesystem inventory after refused replacements = %+v, want %+v", after, read)
	}
}

// TestAzureInventoryAdmissionByStorageAccount admits an Azure container's
// listing for the container it lists, by its storage account and name, also
// with a trailing separator in its source, and refuses it for a same-named
// container of another storage account, as it refuses a listing of a path
// inside the container, a versions listing and an S3 listing, each with its
// reason. That an import puts the listing in use, and refuses it for
// another storage account, is service's
// TestAzureInventoryImportByStorageAccount.
func TestAzureInventoryAdmissionByStorageAccount(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	container := swathtest.AddAzureContainer(t, home.DatabasePath(), "fixtureacct", "fixture-container")
	otherAccount := swathtest.AddAzureContainer(t, home.DatabasePath(), "otheracct", "fixture-container")
	fixture := swathtest.Dataset(t, swathtest.AzureObjects)

	trailing := swathtest.Copy(t, fixture)
	swathtest.EditManifest(t, trailing, func(manifest map[string]any) {
		swathtest.Extension(manifest)["source"].(map[string]any)["uri"] = "az://fixtureacct/fixture-container/"
	})
	if _, err := listingread.AttachBucketHandleForTest(ctx, home.DatabasePath(), container, fixture); err != nil {
		t.Fatalf("the container's own listing: %v", err)
	}
	if _, err := listingread.AttachBucketHandleForTest(ctx, home.DatabasePath(), container, trailing); err != nil {
		t.Fatalf("source.uri with a trailing separator: %v", err)
	}

	versions := swathtest.Copy(t, fixture)
	swathtest.EditManifest(t, versions, func(manifest map[string]any) {
		manifest["schema_id"] = "swath/azure-versions/v1"
	})
	otherContainer := swathtest.Copy(t, fixture)
	swathtest.EditManifest(t, otherContainer, func(manifest map[string]any) {
		swathtest.Extension(manifest)["source"].(map[string]any)["uri"] = "az://fixtureacct/fixture-container/logs"
	})
	for _, refused := range []struct {
		name     string
		id       extid.StorageID
		location string
		reason   string
	}{
		{"another storage account's listing", otherAccount, fixture, `source.uri "az://fixtureacct/fixture-container", not "az://otheracct/fixture-container"`},
		{"a listing of a path inside the container", container, otherContainer, "source.uri"},
		{"a versions listing", container, versions, "contains versions or generations"},
		{"an S3 listing", container, swathtest.Dataset(t, swathtest.S3Objects), "schema swath/s3-objects/v1 is not a Bucket inventory"},
	} {
		_, err := listingread.AttachBucketHandleForTest(ctx, home.DatabasePath(), refused.id, refused.location)
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("%s: attach = %v, want INVALID_REQUEST", refused.name, err)
		}
		reasons, _ := portable.Details()["reasons"].([]string)
		if len(reasons) != 1 || !strings.Contains(reasons[0], refused.reason) {
			t.Fatalf("%s: reasons = %q, want one naming %q", refused.name, reasons, refused.reason)
		}
	}
}
