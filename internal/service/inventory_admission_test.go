// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestInventoryAdmissionByEntity admits a Filesystem's swath listing for use
// by the Filesystem it lists and refuses it for another: a Filesystem is its
// registered root, and each resource takes only its own current-entry
// schema.
func TestInventoryAdmissionByEntity(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	attach := func(id extid.StorageID, location string) error {
		_, err := attachBucketHandle(ctx, record.home.DatabasePath(), id, location)
		return err
	}

	s3Bucket := storageIDOf(t, record.swathTestBucket(t, "fixture-bucket"))
	created, root := record.inventoryFilesystem(t)
	filesystem := storageIDOf(t, created)
	other, _ := record.inventoryFilesystem(t)
	otherFilesystem := storageIDOf(t, other)
	attached := func() storage.InventoryHandleRecord {
		t.Helper()
		handle, ok, err := record.backend.Store.GetInventoryHandle(ctx, filesystem)
		if err != nil || !ok {
			t.Fatalf("Filesystem inventory = (%+v, %t, %v)", handle, ok, err)
		}
		return handle
	}

	local := localDatasetAt(t, localFixture, root)
	trailing := localDatasetAt(t, localNamesFixture, root+"/")
	oneFilesystem := localDatasetAt(t, localFixture, root)
	editManifest(t, oneFilesystem, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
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

	noDirs := localDatasetAt(t, localFixture, root)
	editManifest(t, noDirs, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}, map[string]any{"filter": "no_dirs", "value": nil}}
	})
	bucketOneFilesystem := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	editManifest(t, bucketOneFilesystem, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	wholeWithPrefix := localDatasetAt(t, localFixture, root)
	editManifest(t, wholeWithPrefix, func(manifest map[string]any) {
		swathExtension(manifest)["scope"].(map[string]any)["prefix"] = "dir/"
	})
	bucketWholeWithPrefix := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	editManifest(t, bucketWholeWithPrefix, func(manifest map[string]any) {
		swathExtension(manifest)["scope"].(map[string]any)["prefix"] = "logs/"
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
		{"a bucket listing for a Filesystem", filesystem, swathFixture(t, s3Fixture), "schema swath/s3-objects/v1 is not a Filesystem inventory"},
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

// TestInventoryAttachmentAcrossLocations imports a Filesystem's listing
// stored in a bucket: where a dataset is stored is not what it lists.
func TestInventoryAttachmentAcrossLocations(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	filesystem, root := record.inventoryFilesystem(t)
	serveSwathFixture(t, refreshableDatasetAt(t, localFixture, root))

	imported, err := record.importInventory(ctx, filesystem.ID, apiv1.ImportInventoryRequest{Location: "s3://datasets/run/"})
	if err != nil {
		t.Fatalf("Filesystem inventory in a bucket: %v", err)
	}
	if !imported.Created || !imported.Inventory.InUse {
		t.Fatalf("S3-hosted Filesystem inventory: created %t, in use %t, use error %+v", imported.Created, imported.Inventory.InUse, imported.Inventory.UseError)
	}
}
