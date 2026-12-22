// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestInventoryImportLocalRefreshRegisteredPaths imports a Bucket's
// dataset locally: the import puts a full listing in use and
// refreshes the registered paths from it, records a partial one without
// using it.
func TestInventoryImportLocalRefreshRegisteredPaths(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, false)
	id := storageIDOf(t, bucket)
	if _, err := selected.register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: "registered/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, selected.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	beforeRoot, _ := selected.path(ctx, bucket.ID, "")
	beforeChild, _ := selected.path(ctx, bucket.ID, "registered/")
	beforeClaim, err := store.ClaimRegistrationObservation(ctx, id, "registered/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	generation := beforeClaim.Generation
	if before, err := selected.getStorage(ctx, bucket.ID); err != nil || before.InventoryID != nil {
		t.Fatalf("bucket before import = (%+v, %v)", before, err)
	}
	location := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	imported, err := selected.importInventory(ctx, bucket.ID, apiv1.ImportInventoryRequest{Location: location + "/"})
	item := imported.Inventory
	if err != nil || !imported.Created || item.Ownership != apiv1.InventoryOwnershipExternal || *item.Location != location || !item.InUse || item.Result == nil {
		t.Fatalf("import = (%+v, %v)", imported, err)
	}
	published := item.Result.ListingFinishedAt.Time
	after, err := selected.getStorage(ctx, bucket.ID)
	if err != nil || after.InventoryID == nil || *after.InventoryID != item.ID {
		t.Fatalf("bucket after import = (%+v, %v)", after, err)
	}
	afterRoot, _ := selected.path(ctx, bucket.ID, "")
	afterChild, _ := selected.path(ctx, bucket.ID, "registered/")
	afterClaim, err := store.ClaimRegistrationObservation(ctx, id, "registered/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	afterGeneration := afterClaim.Generation
	// Putting the import in use refreshed the root from the inventory.
	if beforeRoot.Observation != nil || beforeChild.Observation != nil {
		t.Fatalf("paths observed before the import: %+v, %+v", beforeRoot, beforeChild)
	}
	if afterRoot.Observation == nil || !afterRoot.Observation.ObservedAt.Equal(published) {
		t.Fatalf("import left the root unrefreshed: root %+v", afterRoot)
	}
	// Unlike the old client, v1 leaves the generation of this unobserved child unchanged.
	if generation != afterGeneration {
		t.Fatalf("registered/ refresh generation changed from %v to %v", generation, afterGeneration)
	}
	// The child was registered after the listing was taken and is not
	// in it: it may be newer than the listing, so it is not reported
	// missing.
	if afterChild.Observation != nil {
		t.Fatalf("a path newer than the inventory was observed from it: %+v", afterChild)
	}
	page, err := selected.entries(ctx, bucket.ID, apiv1.ListEntriesParams{})
	if err != nil || len(page.Items) == 0 || page.Listing.Source != apiv1.SourceInventory || !page.Listing.ObservedAt.Equal(published) {
		t.Fatalf("imported contents = (%+v, %v)", page, err)
	}
	again, err := selected.importInventory(ctx, bucket.ID, apiv1.ImportInventoryRequest{Location: location})
	if err != nil || again.Created || again.Inventory.ID != item.ID {
		t.Fatalf("second import = (%+v, %v)", again, err)
	}

	incomplete := copySwathTestDataset(t, location)
	editManifest(t, incomplete, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["complete"] = false
	})
	partial, err := selected.importInventory(ctx, bucket.ID, apiv1.ImportInventoryRequest{Location: incomplete})
	if err != nil || !partial.Created || partial.Inventory.InUse || partial.Inventory.UseError == nil || partial.Inventory.Result == nil || partial.Inventory.Result.Coverage != apiv1.CoverageTruncated {
		t.Fatalf("partial import = (%+v, %v)", partial, err)
	}
	handle, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || handle.Location != location {
		t.Fatalf("partial import changed handle = (%+v, %t, %v)", handle, found, err)
	}

	var portable *apierr.Error
	slug := "tree"
	created, err := selected.addStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: newStorageSettings(apiv1.NewFilesystem{Path: t.TempDir()}), Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	filesystemID := storageIDOf(t, created.Storage)
	// A Bucket's listing is not a Filesystem inventory: it is refused as
	// the listing of other storage, and nothing is stored.
	_, err = selected.importInventory(ctx, created.Storage.ID, apiv1.ImportInventoryRequest{Location: location})
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidInventory || portable.Details()["reason"] != "other_storage" {
		t.Fatalf("Bucket listing on a Filesystem = %v (%v)", err, portable.Details())
	}
	if _, found, err := store.GetInventoryHandle(ctx, filesystemID); err != nil || found {
		t.Fatalf("Filesystem handle after refused import = (%t, %v)", found, err)
	}
}

func TestRemoteHandleWithoutSnapshotNeverRepins(t *testing.T) {
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	_, err := browser.acquire(context.Background(), inventorySource{}, extid.StorageID{}, storage.InventoryHandleRecord{Location: "s3://unavailable-fixture/dataset/"})
	if !errors.Is(err, errInvalidBrowseInventory) {
		t.Fatalf("unsealed remote handle = %v", err)
	}
}

func TestInventoryBrowserAcquireHonorsCancellation(t *testing.T) {
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := browser.acquire(ctx, inventorySource{}, extid.StorageID{}, storage.InventoryHandleRecord{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled browser acquisition = %v", err)
	}
}
