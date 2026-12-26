// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// TestAzureInventoryImportByStorageAccount imports an Azure container's
// listing, in use, for the container it lists, by its storage account and
// name, and refuses it, other_storage, for a same-named container of another
// storage account. What the listing is checked for is listingread's
// TestAzureInventoryAdmissionByStorageAccount.
func TestAzureInventoryImportByStorageAccount(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	container := swathtest.AddAzureContainer(t, home.DatabasePath(), "fixtureacct", "fixture-container")
	otherAccount := swathtest.AddAzureContainer(t, home.DatabasePath(), "otheracct", "fixture-container")
	fixture := swathtest.Dataset(t, swathtest.AzureObjects)

	if err := selected.ImportInUse(ctx, container.String(), fixture); err != nil {
		t.Fatalf("the container's own listing: %v", err)
	}
	_, err := selected.ImportListing(ctx, otherAccount.String(), swathtest.Import{Location: fixture})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "other_storage" || refusal.Details()["storage_id"] != otherAccount.String() {
		t.Fatalf("another storage account's listing: import = %v, want INVALID_INVENTORY other_storage naming the Bucket", err)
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
	id := swathtest.AddAzureContainer(t, selected.home.DatabasePath(), "fixtureacct", "fixture-container")
	explorer := selected.backend.Explore

	if _, err := explorer.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100}); !swathtest.HasCode(err, apierr.CodeInventoryRequired) {
		t.Fatalf("entries without an inventory = %v, want INVENTORY_REQUIRED", err)
	}

	imported, err := selected.ImportListing(ctx, id.String(), swathtest.Import{Location: swathtest.Dataset(t, swathtest.AzureObjects)})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("commitInventory = (%+v, %v), want it in use", imported.Inventory, err)
	}
	inventoryID := imported.Inventory.ID
	for _, use := range []wire.Field[string]{wire.Null[string](), wire.Of(inventoryID)} {
		if _, err := selected.UpdateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: use}); err != nil {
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
	container := swathtest.AddAzureContainer(t, home.DatabasePath(), "fixtureacct", "fixture-container")
	otherAccount := swathtest.AddAzureContainer(t, home.DatabasePath(), "otheracct", "fixture-container")
	fixture := swathtest.Dataset(t, swathtest.AzureObjects)

	if err := selected.ImportInUse(ctx, container.String(), fixture); err != nil {
		t.Fatal(err)
	}
	if root := observationOf(t, selected, container, ""); root == nil || root.Stats == nil || root.Stats.Count != 7 || root.Stats.Bytes != 3634 {
		t.Fatalf("root from the container's own listing = %+v", root)
	}

	if err := selected.ImportInUse(ctx, otherAccount.String(), fixture); err == nil {
		t.Fatal("import of another storage account's listing = nil, want it refused")
	}
	if root := observationOf(t, selected, otherAccount, ""); root != nil {
		t.Fatalf("refused import published %+v", root)
	}
}

// TestImportAListingOfOneAzureFolder imports a listing of the folder d/ of an
// Azure container, whose source.uri names the folder, and puts it in use with
// d/ as its scope. The same listing is refused as another storage's by a
// same-named container of another storage account, and as a scope Varve cannot
// place when its source.uri names another folder than its prefix.
func TestImportAListingOfOneAzureFolder(t *testing.T) {
	server := httptest.NewServer(swathtest.FakeAzureAccount{Listings: new(atomic.Int32)})
	defer server.Close()
	folder := t.TempDir()
	listing := swathlist.Listing{
		Source: "az://acct/cont/d/", Connection: &source.Options{Endpoint: server.URL, Anonymous: true},
		Output: filepath.Join(folder, "listing"), Report: filepath.Join(folder, "report.json"),
	}
	var log bytes.Buffer
	if exit := swathlist.RunListing(t.Context(), listing, io.Discard, &log); exit != 0 {
		t.Fatalf("list the folder: exit %d, %s", exit, log.String())
	}
	elsewhere := swathtest.Copy(t, listing.Output)
	swathtest.EditManifest(t, elsewhere, func(manifest map[string]any) {
		swathtest.Extension(manifest)["source"].(map[string]any)["uri"] = "az://acct/cont/e/"
	})

	record := openV1Record(t)
	container, err := createAzureContainer(t.Context(), record, "acct", "cont", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := createAzureContainer(t.Context(), record, "otheracct", "cont", nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, refused := range []struct{ name, storage, location, reason string }{
		{"another account's", other.ID, listing.Output, "other_storage"},
		{"another folder's address", container.ID, elsewhere, "scoped"},
	} {
		_, err := record.ImportListing(t.Context(), refused.storage, swathtest.Import{Location: refused.location})
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidInventory || failure.Details()["reason"] != refused.reason {
			t.Errorf("%s: import = %v, want INVALID_INVENTORY %s", refused.name, err, refused.reason)
		}
	}

	imported, err := record.ImportListing(t.Context(), container.ID, swathtest.Import{Location: listing.Output})
	if err != nil {
		t.Fatal(err)
	}
	if got := imported.Inventory; !got.InUse || got.ScopePrefix == nil || *got.ScopePrefix != "d/" {
		t.Fatalf("the imported inventory = %+v, want it in use with the scope d/", got)
	}
	usage, err := record.backend.Explore.Summarize(t.Context(), swathtest.StorageIDOf(t, container), "d/", explore.UsageQuery{})
	if err != nil || usage.Subtree.Files != 1 || usage.Subtree.SizeBytes != 5 {
		t.Errorf("usage of d/ = %+v, %v, want 1 object of 5 bytes", usage.Subtree, err)
	}
}
