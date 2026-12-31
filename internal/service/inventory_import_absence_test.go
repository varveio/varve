// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// TestImportMatchesAnS3ListingByName imports a valid listing of an S3
// bucket, which records the bucket's name and not its partition or
// endpoint, into the S3 Bucket of that name. The contract takes it, matched
// by name (see *A listing of an S3 bucket* in api/v1/spec/api/commitInventory-checks.md), and the inventory
// says so in storage_match wherever it is returned: the import,
// getInventory and listInventories. An inventory of a Cloud Storage
// Bucket, whose listing settles the whole identity, has no storage_match.
func TestImportMatchesAnS3ListingByName(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.offlineBucket(t, apiv1.CreateStorageRequest{URI: new("s3://test-bucket"), Options: &apiv1.OptionValues{"region": "us-east-1"}})
	dataset := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.SetSourceBucket(t, dataset, "test-bucket")

	imported, err := selected.ImportListing(ctx, id, swathtest.Import{Location: dataset})
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Created || !imported.Inventory.InUse {
		t.Fatalf("import = %+v, want a new inventory in use", imported)
	}
	shown, err := selected.Inventory(ctx, imported.Inventory.ID)
	if err != nil {
		t.Fatal(err)
	}
	listed := selected.inventoriesOf(t, id)
	if len(listed) != 1 {
		t.Fatalf("inventories = %+v, want the one imported", listed)
	}

	for name, inventory := range map[string]apiv1.Inventory{
		"import":          imported.Inventory,
		"getInventory":    shown,
		"listInventories": listed[0],
	} {
		if inventory.ID != imported.Inventory.ID || inventory.StorageMatch == nil || *inventory.StorageMatch != apiv1.StorageMatchNameOnly {
			t.Errorf("%s = %s storage_match %v, want %s name_only", name, inventory.ID, inventory.StorageMatch, imported.Inventory.ID)
		}
	}

	gcs := selected.offlineBucket(t, apiv1.CreateStorageRequest{URI: new("gs://test-bucket"), Slug: new(apiv1.Slug("gcs"))})
	gcsDataset := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.SetSourceBucket(t, gcsDataset, "test-bucket")
	whole, err := selected.ImportListing(ctx, gcs, swathtest.Import{Location: gcsDataset})
	if err != nil {
		t.Fatal(err)
	}
	if whole.Inventory.StorageMatch != nil {
		t.Errorf("Cloud Storage import storage_match = %v, want none", *whole.Inventory.StorageMatch)
	}
}

// TestImportRefusesAnotherBucketOfTheName imports listings that the
// match by name does not take: a listing of an S3 bucket of another name
// into an S3 Bucket, and listings of a bucket of the same name but of
// another provider, an S3 listing into a Cloud Storage Bucket and a Cloud
// Storage listing into an S3 Bucket. Each is other_storage
// (INVALID_INVENTORY), and nothing is completed or observed.
func TestImportRefusesAnotherBucketOfTheName(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	s3 := selected.offlineBucket(t, apiv1.CreateStorageRequest{URI: new("s3://test-bucket"), Options: &apiv1.OptionValues{"region": "us-east-1"}})
	gcs := selected.offlineBucket(t, apiv1.CreateStorageRequest{URI: new("gs://test-bucket"), Slug: new(apiv1.Slug("gcs"))})

	otherName := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.SetSourceBucket(t, otherName, "another-bucket")
	s3Listing := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.SetSourceBucket(t, s3Listing, "test-bucket")
	gcsListing := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.SetSourceBucket(t, gcsListing, "test-bucket")

	for _, refused := range []struct {
		name, storage, location string
	}{
		{"an S3 listing of another name", s3, otherName},
		{"an S3 listing into a Cloud Storage Bucket", gcs, s3Listing},
		{"a Cloud Storage listing into an S3 Bucket", s3, gcsListing},
	} {
		_, err := selected.ImportListing(ctx, refused.storage, swathtest.Import{Location: refused.location})
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidInventory || portable.Details()["reason"] != "other_storage" {
			t.Errorf("%s: import = %v, want INVALID_INVENTORY other_storage", refused.name, err)
		}
	}

	for _, id := range []string{s3, gcs} {
		if listed := selected.completedOf(t, id); len(listed) != 0 {
			t.Errorf("%s inventories completed after the refusals = %+v, want none", id, listed)
		}
		for _, path := range []string{"", "nulls/"} {
			if got, err := selected.Path(ctx, id, path); err != nil || got.Observation != nil {
				t.Errorf("%s %q after the refusals = (%+v, %v), want unobserved", id, path, got, err)
			}
		}
	}
}

// offlineBucket adds the Bucket request describes with live listing off,
// registers nulls/ in it without a refresh, and returns its ID.
func (record *v1Record) offlineBucket(t *testing.T, request apiv1.CreateStorageRequest) string {
	t.Helper()
	ctx := context.Background()
	request.LiveListing = new(false)
	created, err := record.AddStorage(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	id := created.Storage.ID
	if _, err := record.Register(ctx, id, apiv1.CreatePathRequest{Path: "nulls/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	return id
}

// inventoriesOf is every inventory listInventories returns for storage.
func (record *v1Record) inventoriesOf(t *testing.T, storage string) []apiv1.Inventory {
	t.Helper()
	filter := apiv1.InventoryStorageParam(storage)
	response, err := record.Client.ListInventoriesWithResponse(context.Background(), &apiv1.ListInventoriesParams{Storage: &filter})
	if err != nil {
		t.Fatal(err)
	}
	page, err := swathtest.FirstBody(response.StatusCode(), response.Body, response.JSON200)
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

// completedOf are those of inventoriesOf that completed.
func (record *v1Record) completedOf(t *testing.T, storage string) []apiv1.Inventory {
	t.Helper()
	return slices.DeleteFunc(record.inventoriesOf(t, storage), func(inventory apiv1.Inventory) bool {
		return inventory.Status != apiv1.InventoryStatusCompleted
	})
}

// TestImportPublishesAbsenceWithoutProvider puts in use a listing of a
// Cloud Storage Bucket that holds nulls/, then a later empty one by name, then
// a corrupt one, each begun after nulls/ was registered. The second marks
// nulls/ absent at the second listing's end and keeps its description; the
// corrupt one is refused and changes nothing. No live listing is read.
func TestImportPublishesAbsenceWithoutProvider(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	created, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{
		URI:         new("gs://test-bucket"),
		LiveListing: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Storage.ID
	description := "keep"
	if _, err := selected.Register(ctx, id, apiv1.CreatePathRequest{Path: "nulls/", Description: wire.Of(description), Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	registered, err := selected.Path(ctx, id, "nulls/")
	if err != nil {
		t.Fatal(err)
	}
	first := registered.RegisteredAt.Add(time.Second).UTC()
	second := first.Add(time.Second)

	if err := selected.ImportInUse(ctx, id, gcsListingAt(t, -1, first)); err != nil {
		t.Fatal(err)
	}
	present, err := selected.Path(ctx, id, "nulls/")
	if err != nil || present.Observation == nil || present.Observation.Kind != apiv1.ObservedKindPrefix || present.Observation.Subtree == nil || present.Observation.Subtree.FileCount != 1 {
		t.Fatalf("nulls/ after the first listing = (%+v, %v), want a prefix of one object", present, err)
	}

	// An empty listing replaces one with files only when asked for by name.
	empty, err := selected.ImportListing(ctx, id, swathtest.Import{Location: gcsListingAt(t, 0, second)})
	if err != nil {
		t.Fatal(err)
	}
	if refusal := empty.Inventory.UseError; empty.Inventory.InUse || refusal == nil || refusal.Details["reason"] != "empty_listing" {
		t.Fatalf("the empty listing = %+v, want it not in use, for the reason empty_listing", empty.Inventory)
	}
	kept, err := selected.Path(ctx, id, "nulls/")
	if err != nil || kept.Observation == nil || !kept.Observation.ObservedAt.Equal(present.Observation.ObservedAt.Time) {
		t.Fatalf("nulls/ after the empty listing was refused = (%+v, %v), want its first observation", kept, err)
	}
	if _, err := selected.UpdateStorage(ctx, id, apiv1.StoragePatch{InventoryID: wire.Of(empty.Inventory.ID)}); err != nil {
		t.Fatal(err)
	}
	gone := checkAbsent(t, selected, id, description, second)
	if gone.ObservedAt.Equal(present.Observation.ObservedAt.Time) {
		t.Fatalf("nulls/ observed_at stayed %v after the later listing", gone.ObservedAt)
	}
	root, err := selected.Path(ctx, id, "")
	if err != nil || root.Observation == nil || root.Observation.Subtree == nil || root.Observation.Subtree.FileCount != 0 {
		t.Fatalf("root after the empty listing = (%+v, %v), want no object", root, err)
	}

	corrupt := gcsListingAt(t, -1, second.Add(time.Second))
	if err := os.WriteFile(filepath.Join(corrupt, "data", "part-00000.parquet"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := selected.ImportInUse(ctx, id, corrupt); err == nil {
		t.Fatal("corrupt listing put in use")
	}
	if still := checkAbsent(t, selected, id, description, second); !still.ObservedAt.Equal(gone.ObservedAt.Time) {
		t.Fatalf("refused listing moved observed_at from %v to %v", gone.ObservedAt, still.ObservedAt)
	}
}

// TestAnIncompleteListingIsRefusedWhateverIsInUse imports a listing that says it
// ended early, with one of a file in use: older or newer, and with files or none,
// it is refused as incomplete, as no later call can put it in use either.
func TestAnIncompleteListingIsRefusedWhateverIsInUse(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	created, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{URI: new("gs://test-bucket"), LiveListing: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Storage.ID
	inUse := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := selected.ImportInUse(ctx, id, gcsListingAt(t, -1, inUse)); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name  string
		parts int
		at    time.Time
	}{
		{"older", -1, inUse.Add(-time.Minute)},
		{"older and empty", 0, inUse.Add(-2 * time.Minute)},
		{"newer", -1, inUse.Add(time.Minute)},
		{"newer and empty", 0, inUse.Add(2 * time.Minute)},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := gcsListingAt(t, test.parts, test.at)
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				swathtest.Extension(manifest)["coverage"].(map[string]any)["complete"] = false
			})
			imported, err := selected.ImportListing(ctx, id, swathtest.Import{Location: directory})
			if err != nil {
				t.Fatal(err)
			}
			refusal := imported.Inventory.UseError
			if imported.Inventory.InUse || refusal == nil || refusal.Details["reason"] != "unreadable" || refusal.Details["cause"] != "incomplete" {
				t.Fatalf("in_use = %t, use_error = %+v; want unreadable with the cause incomplete", imported.Inventory.InUse, refusal)
			}
		})
	}
}

// gcsListingAt copies the Cloud Storage fixture as a listing of
// test-bucket that keeps its first parts parts (all when negative) and
// ended at finished.
func gcsListingAt(t *testing.T, parts int, finished time.Time) string {
	t.Helper()

	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.SetSourceBucket(t, directory, "test-bucket")
	if parts >= 0 {
		swathtest.KeepParts(t, directory, parts)
	}
	swathtest.EditManifest(t, directory, func(manifest map[string]any) {
		swath := swathtest.Extension(manifest)
		coverage := swath["coverage"].(map[string]any)
		coverage["listing_started_at"] = finished.Add(-time.Millisecond).Format(time.RFC3339Nano)
		coverage["listing_finished_at"] = finished.Format(time.RFC3339Nano)
		swath["published_at"] = finished.Add(time.Millisecond).Format(time.RFC3339Nano)
	})
	return directory
}

// checkAbsent fails unless the registered nulls/ is observed absent at
// observedAt, with no figures and its description kept, and returns its
// observation.
func checkAbsent(t *testing.T, selected *v1Record, id, description string, observedAt time.Time) apiv1.Observation {
	t.Helper()

	gone, err := selected.Path(context.Background(), id, "nulls/")
	if err != nil || gone.Observation == nil {
		t.Fatalf("nulls/ = (%+v, %v), want it observed", gone, err)
	}
	observation := *gone.Observation
	if observation.Kind != apiv1.ObservedKindAbsent || observation.Subtree != nil || observation.Entry != nil {
		t.Fatalf("nulls/ observation = %+v, want absent with no figures", observation)
	}
	if !observation.ObservedAt.Equal(observedAt) {
		t.Fatalf("nulls/ observed_at = %v, want %v", observation.ObservedAt, observedAt)
	}
	if gone.Description == nil || *gone.Description != description {
		t.Fatalf("nulls/ description = %v, want %q", gone.Description, description)
	}
	return observation
}
