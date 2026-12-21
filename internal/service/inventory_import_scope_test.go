// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

func TestImportBucketPrefixWithoutUse(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := bucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)

	imported, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{
		Location: dataset,
		Use:      new(false),
	})
	if err != nil {
		t.Fatalf("import of lab/ without use: %v", err)
	}
	got, err := record.inventory(t.Context(), imported.Inventory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Created || got.InUse || got.ScopePrefix == nil || *got.ScopePrefix != "lab/" {
		t.Fatalf("inventory = %+v, want a new listing of lab/ out of use", got)
	}
}

func TestImportRefusesInvalidBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	for _, test := range []struct {
		name, prefix, uri, reason string
		empty                     bool
	}{
		{"missing trailing separator", "lab", "gs://fixture-gcs/lab", "scoped", true},
		{"contradictory address", "lab/", "gs://fixture-gcs/other/", "scoped", true},
		{"entry outside prefix", "lab/", "gs://fixture-gcs/lab/", "not_a_listing", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dataset := bucketPrefixDataset(t, test.prefix, test.uri, test.empty)
			_, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{
				Location: dataset,
				Use:      new(false),
			})
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != test.reason {
				t.Fatalf("import error = %#v, want INVALID_INVENTORY %s", refusal, test.reason)
			}
			if got := record.inventoriesOf(t, id); len(got) != 0 {
				t.Fatalf("inventories after refusal = %+v, want none", got)
			}
		})
	}
}

func TestRefreshCannotNameBucketPrefixInventory(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := bucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	imported, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{
		Location: dataset,
		Use:      new(false),
	})
	if err != nil {
		t.Fatalf("import of lab/ without use: %v", err)
	}
	if _, err := record.register(t.Context(), id, apiv1.CreatePathRequest{Path: "lab/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}

	_, err = record.refresh(t.Context(), id, "lab/", apiv1.RefreshRequest{
		Source:      new(apiv1.Source("inventory")),
		InventoryID: &imported.Inventory.ID,
	})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != "inventory_id" {
		t.Fatalf("refresh error = %v, want INVALID_REQUEST for inventory_id", err)
	}
	path, err := record.path(t.Context(), id, "lab/")
	if err != nil || path.Observation != nil {
		t.Fatalf("path after refusal = (%+v, %v), want no observation", path, err)
	}
}

func scopedImportBucket(t *testing.T) (*v1Record, string) {
	t.Helper()
	record := openV1Record(t)
	id := record.offlineBucket(t, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}),
	})
	return record, id
}

func bucketPrefixDataset(t *testing.T, prefix, uri string, empty bool) string {
	t.Helper()
	dataset := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	if empty {
		keepSwathParts(t, dataset, 0)
	}
	editManifest(t, dataset, func(manifest map[string]any) {
		swath := swathExtension(manifest)
		swath["scope"] = map[string]any{"kind": "prefix", "prefix": prefix}
		swath["source"].(map[string]any)["uri"] = uri
	})
	return dataset
}

func TestReopenBucketPrefixChecksRecordedScope(t *testing.T) {
	dataset := bucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	ctx := t.Context()
	opened, err := openDataset(ctx, dataset, nil, nil, datasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	metadata := opened.dataset.Metadata()
	handle := storage.InventoryHandleRecord{
		Location: dataset, ScopePrefix: "lab/",
		PublishedAt: *metadata.PublishedAt, ManifestSHA256: manifestSHA256(metadata),
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	source := bucketInventorySource(storage.BucketProviderGCS, "", "fixture-gcs")
	reopened, err := reopenSwathListing(ctx, handle, source, nil, datasetReads{})
	if err != nil {
		t.Fatalf("reopen recorded prefix: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	handle.ScopePrefix = "other/"
	if reopened, err := reopenSwathListing(ctx, handle, source, nil, datasetReads{}); err == nil {
		_ = reopened.Close()
		t.Fatal("reopened lab/ as other/")
	}
}

func TestUseImportedBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	whole := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	if err := record.importInUse(t.Context(), id, whole); err != nil {
		t.Fatalf("select whole listing: %v", err)
	}
	dataset := bucketPrefixDataset(t, "a/b/", "gs://fixture-gcs/a/b/", true)
	imported, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || imported.Inventory.InUse || imported.Inventory.UseError != nil {
		t.Fatalf("default import with whole listing = (%+v, %v), want record-only success", imported, err)
	}
	current, err := record.updateStorage(t.Context(), id, apiv1.StoragePatch{InventoryID: wire.Of(imported.Inventory.ID)})
	if err != nil || current.InventoryID == nil || *current.InventoryID != imported.Inventory.ID {
		t.Fatalf("select scoped listing = (%+v, %v)", current, err)
	}

	for _, path := range []string{"", "a/", "other/"} {
		_, err := record.client.GetPathPatternsWithResponse(t.Context(), id, &apiv1.GetPathPatternsParams{Path: &path})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 ||
			refusal.Details()["reason"] != "outside_prefix" || refusal.Details()["path"] != path {
			t.Fatalf("summary of %q = %v, want outside_prefix", path, err)
		}
	}
	for _, path := range []string{"a/b/", "a/b/missing/"} {
		report, err := record.client.GetPathPatternsWithResponse(t.Context(), id, &apiv1.GetPathPatternsParams{Path: &path})
		if err != nil {
			t.Fatalf("summary of %q: %v", path, err)
		}
		if report.JSON200 == nil || !*report.JSON200.Abstained ||
			report.JSON200.Subtree.FileCount == nil || *report.JSON200.Subtree.FileCount != 0 {
			t.Fatalf("summary of %q = %s, want zero files and no pattern", path, report.Body)
		}
	}

	for _, test := range []struct {
		path, reason string
	}{
		{"", "source"},
		{"a/", "outside_prefix"},
	} {
		_, err := record.register(t.Context(), id, apiv1.CreatePathRequest{Path: test.path, Refresh: new(false)})
		if err != nil {
			t.Fatal(err)
		}
		_, err = record.refresh(t.Context(), id, test.path, apiv1.RefreshRequest{Source: new(apiv1.Source("inventory"))})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) {
			t.Fatalf("refresh %q = %v, want %s", test.path, err, test.reason)
		}
		if test.path == "" {
			if refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != test.reason {
				t.Fatalf("refresh root = %v %v, want INVALID_REQUEST source", refusal.Code(), refusal.Details())
			}
		} else if refusal.HTTPStatus() != 409 || refusal.Details()["reason"] != test.reason {
			t.Fatalf("refresh ancestor = %v %v, want 409 outside_prefix", refusal.Code(), refusal.Details())
		}
	}
}

func TestDefaultScopedImportDoesNotPrepareUseWithWholeSelected(t *testing.T) {
	record, id := scopedImportBucket(t)
	whole := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	if err := record.importInUse(t.Context(), id, whole); err != nil {
		t.Fatal(err)
	}
	dataset := bucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	editManifest(t, dataset, func(manifest map[string]any) {
		coverage := swathExtension(manifest)["coverage"].(map[string]any)
		coverage["stop_reason"] = "max_keys"
		coverage["complete"] = false
	})

	imported, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Created || imported.Inventory.InUse || imported.Inventory.UseError != nil {
		t.Fatalf("import with whole selected = (%+v, %v), want record-only success without use_error", imported, err)
	}
	_, err = record.updateStorage(t.Context(), id, apiv1.StoragePatch{InventoryID: wire.Of(imported.Inventory.ID)})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Details()["reason"] != "unreadable" {
		t.Fatalf("explicit use = %v, want unreadable refusal", err)
	}
}

func TestAutomaticallySelectImportedBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := bucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	imported, err := record.importInventory(t.Context(), id, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("default import without whole listing = (%+v, %v), want in use", imported, err)
	}
}
