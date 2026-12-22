// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/objprice"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/wire"
)

// azureFixture is a whole, complete swath/azure-objects/v1 listing of the
// Azure container "fixture-container" in the storage account "fixtureacct",
// written with SeekParquet's writer to the columns swath's schema registry
// declares: a/b 10 bytes Hot, a/c/d 5 Cool, a/x 100 Hot, disks/os.vhd 512
// with no access tier, logs/2026/01.log 1000 Archive, logs/2026/02.log 2000
// Cold and z 7 Hot.
const azureFixture = "azure-objects"

// createAzureTestContainer adds the Azure container name in storageAccount
// to the record at databasePath, with the slug storageAccount-name, through
// the storage service.
func createAzureTestContainer(t *testing.T, databasePath, storageAccount, name string) extid.StorageID {
	t.Helper()
	ctx := context.Background()
	store, err := storesqlite.Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	slug := storageAccount + "-" + name
	service := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	return addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderAzure, Name: name, Slug: &slug, StorageAccount: storageAccount, LiveListing: new(false)})
}

// TestAzureInventoryAdmissionByStorageAccount puts an Azure container's
// listing in use for the container it lists, by its storage account and
// name, and refuses it for a same-named container of another storage
// account, as it refuses a versions listing and an S3 listing.
func TestAzureInventoryAdmissionByStorageAccount(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	container := createAzureTestContainer(t, home.DatabasePath(), "fixtureacct", "fixture-container")
	otherAccount := createAzureTestContainer(t, home.DatabasePath(), "otheracct", "fixture-container")
	fixture := swathFixture(t, azureFixture)

	if err := selected.importInUse(ctx, container.String(), fixture); err != nil {
		t.Fatalf("the container's own listing: %v", err)
	}
	trailing := copySwathTestDataset(t, fixture)
	editManifest(t, trailing, func(manifest map[string]any) {
		swathExtension(manifest)["source"].(map[string]any)["uri"] = "az://fixtureacct/fixture-container/"
	})
	if _, err := attachBucketHandle(ctx, home.DatabasePath(), container, trailing); err != nil {
		t.Fatalf("source.uri with a trailing separator: %v", err)
	}

	_, err := selected.importInventory(ctx, otherAccount.String(), apiv1.ImportInventoryRequest{Location: fixture})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "other_storage" || refusal.Details()["storage_id"] != otherAccount.String() {
		t.Fatalf("another storage account's listing: import = %v, want INVALID_INVENTORY other_storage naming the Bucket", err)
	}

	versions := copySwathTestDataset(t, fixture)
	editManifest(t, versions, func(manifest map[string]any) {
		manifest["schema_id"] = "swath/azure-versions/v1"
	})
	otherContainer := copySwathTestDataset(t, fixture)
	editManifest(t, otherContainer, func(manifest map[string]any) {
		swathExtension(manifest)["source"].(map[string]any)["uri"] = "az://fixtureacct/fixture-container/logs"
	})
	for _, refused := range []struct {
		name     string
		id       extid.StorageID
		location string
		reason   string
	}{
		{"another storage account's listing", otherAccount, fixture, `names storage account "fixtureacct", not "otheracct"`},
		{"a listing of a path inside the container", container, otherContainer, "source.uri"},
		{"a versions listing", container, versions, "contains versions or generations"},
		{"an S3 listing", container, swathFixture(t, s3Fixture), "schema swath/s3-objects/v1 is not a Bucket inventory"},
	} {
		_, err := attachBucketHandle(ctx, home.DatabasePath(), refused.id, refused.location)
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

// TestAzureContainerReadsFromItsInventory: an Azure container with live
// listing off reads as any such Bucket does. Without an inventory its
// entries are INVENTORY_REQUIRED. Its inventory can be taken out of use and
// put in use again; put in use, it gives the root its figures. With its
// inventory in use, entries and the usage report by access tier read it. With
// no pricing settings its storage account has no price line, as an S3
// Bucket at a custom endpoint has none: the usage report's estimate counts
// every blob unpriced.
func TestAzureContainerReadsFromItsInventory(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := createAzureTestContainer(t, selected.home.DatabasePath(), "fixtureacct", "fixture-container")
	explorer := selected.backend.Explore

	if _, err := explorer.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100}); !hasCode(err, apierr.CodeInventoryRequired) {
		t.Fatalf("entries without an inventory = %v, want INVENTORY_REQUIRED", err)
	}

	imported, err := selected.importInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: swathFixture(t, azureFixture)})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("importInventory = (%+v, %v), want it in use", imported.Inventory, err)
	}
	inventoryID := imported.Inventory.ID
	for _, use := range []wire.Field[string]{wire.Null[string](), wire.Of(inventoryID)} {
		if _, err := selected.updateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: use}); err != nil {
			t.Fatalf("inventory_id %+v = %v", use, err)
		}
	}

	page, err := explorer.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int64{"a/": {3, 115}, "disks/": {1, 512}, "logs/": {2, 3000}}
	for _, item := range page.Items {
		totals, ok := want[string(item.Key)]
		if !ok {
			continue
		}
		delete(want, string(item.Key))
		if item.Subtree == nil || item.Subtree.Files != totals[0] || item.Subtree.SizeBytes == nil || *item.Subtree.SizeBytes != totals[1] {
			t.Fatalf("%s totals = %+v, want %d objects, %d bytes", item.Key, item.Subtree, totals[0], totals[1])
		}
	}
	if len(want) != 0 {
		t.Fatalf("contents lack %v", want)
	}

	result, err := explorer.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	unpriced := objprice.Estimate{UnpricedObjects: 7, UnpricedBytes: 3634}
	if result.Subtree.Files != 7 || result.Subtree.SizeBytes != 3634 || result.Cost == nil || !sameEstimate(*result.Cost, unpriced) || result.Pricing != nil {
		t.Fatalf("usage report subtree = %+v with %+v, pricing %+v, want every blob unpriced", result.Subtree, result.Cost, result.Pricing)
	}
	classes := map[string][2]int64{}
	for _, class := range result.Classes {
		name := "(none)"
		if class.Class != "" {
			name = class.Class
		}
		classes[name] = [2]int64{class.Subtree.Files, class.Subtree.SizeBytes}
	}
	wantClasses := map[string][2]int64{"Hot": {3, 117}, "Cool": {1, 5}, "Cold": {1, 2000}, "Archive": {1, 1000}, "(none)": {1, 512}}
	if len(classes) != len(wantClasses) {
		t.Fatalf("usage report classes = %v, want %v", classes, wantClasses)
	}
	for name, totals := range wantClasses {
		if classes[name] != totals {
			t.Fatalf("usage report classes = %v, want %v", classes, wantClasses)
		}
	}

	if root := observationOf(t, selected, id, ""); root == nil || root.Stats == nil || root.Stats.Count != 7 || root.Stats.Bytes != 3634 {
		t.Fatalf("root with the inventory in use = %+v", root)
	}
}

// TestAzureContainerImportsItsOwnListing: an import admits a swath listing
// as an attached inventory is admitted, so an Azure container's root gets
// figures from its own listing, and another storage account's listing of a
// same-named container is refused with nothing published.
func TestAzureContainerImportsItsOwnListing(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	container := createAzureTestContainer(t, home.DatabasePath(), "fixtureacct", "fixture-container")
	otherAccount := createAzureTestContainer(t, home.DatabasePath(), "otheracct", "fixture-container")
	fixture := swathFixture(t, azureFixture)

	if err := selected.importInUse(ctx, container.String(), fixture); err != nil {
		t.Fatal(err)
	}
	if root := observationOf(t, selected, container, ""); root == nil || root.Stats == nil || root.Stats.Count != 7 || root.Stats.Bytes != 3634 {
		t.Fatalf("root from the container's own listing = %+v", root)
	}

	if err := selected.importInUse(ctx, otherAccount.String(), fixture); err == nil {
		t.Fatal("import of another storage account's listing = nil, want it refused")
	}
	if root := observationOf(t, selected, otherAccount, ""); root != nil {
		t.Fatalf("refused import published %+v", root)
	}
}
