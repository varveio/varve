// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"io"
	"math/big"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// azurePricing is the request fields that price a storage account.
type azurePricing struct {
	region      string
	accountKind apiv1.AzureAccountKind
	redundancy  apiv1.AzureRedundancy
}

// createAzureContainer adds the Azure container name in storageAccount
// through record, with pricing settings when pricing is not nil.
func createAzureContainer(ctx context.Context, record *v1Record, storageAccount, name string, pricing *azurePricing) (apiv1.Storage, error) {
	slug := apiv1.Slug(storageAccount + "-" + name)
	request := apiv1.CreateStorageRequest{URI: new("az://" + storageAccount + "/" + name), Slug: &slug}
	if pricing != nil {
		request.PricingSettings = &apiv1.PricingSettings{Region: &pricing.region, AccountKind: &pricing.accountKind, Redundancy: &pricing.redundancy}
	}

	created, err := record.AddStorage(ctx, request)
	return created.Storage, err
}

// hasAzurePricing reports whether container shows the given pricing
// settings.
func hasAzurePricing(container apiv1.Storage, region string, accountKind apiv1.AzureAccountKind, redundancy apiv1.AzureRedundancy) bool {
	settings := container.PricingSettings
	return settings != nil &&
		settings.Region != nil && *settings.Region == region &&
		settings.AccountKind != nil && *settings.AccountKind == accountKind &&
		settings.Redundancy != nil && *settings.Redundancy == redundancy
}

// azurePricingPatch is a patch that sets an Azure container's pricing.
func azurePricingPatch(region string, accountKind apiv1.AzureAccountKind, redundancy apiv1.AzureRedundancy) apiv1.StoragePatch {
	return apiv1.StoragePatch{PricingSettings: wire.Of(apiv1.PricingSettingsPatch{
		Region:      wire.Of(region),
		AccountKind: wire.Of(string(accountKind)),
		Redundancy:  wire.Of(string(redundancy)),
	})}
}

// TestAzurePricingSettingsLocal checks independent pricing and validation.
func TestAzurePricingSettingsLocal(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)

	images, err := createAzureContainer(ctx, selected, "mediastore", "images", &azurePricing{"EastUS", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS})
	if err != nil || !hasAzurePricing(images, "eastus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS) {
		t.Fatalf("add with pricing = (%+v, %v)", images.PricingSettings, err)
	}
	videos, err := createAzureContainer(ctx, selected, "mediastore", "videos", nil)
	if err != nil || videos.URI != "az://mediastore/videos" || videos.PricingSettings != nil {
		t.Fatalf("add leaving pricing unset = (%+v, %v)", videos, err)
	}
	if _, err := createAzureContainer(ctx, selected, "mediastore", "clips", &azurePricing{"westus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS}); err != nil {
		t.Fatalf("add with other pricing = %v", err)
	}
	region := "eastus"
	if _, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{URI: new("az://otherstore/images"), PricingSettings: &apiv1.PricingSettings{Region: &region}}); !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
		t.Fatalf("add with a region alone = %v, want INVALID_REQUEST", err)
	}

	changedRegion := "westeurope"
	changedKind := apiv1.AzureAccountKindBlobStorage
	changedRedundancy := apiv1.AzureRedundancyGRS
	updated, err := selected.UpdateStorage(ctx, videos.ID, azurePricingPatch(changedRegion, changedKind, changedRedundancy))
	if err != nil || !hasAzurePricing(updated, "westeurope", apiv1.AzureAccountKindBlobStorage, apiv1.AzureRedundancyGRS) {
		t.Fatalf("set pricing = (%+v, %v)", updated.PricingSettings, err)
	}
	shown, err := selected.GetStorage(ctx, images.ID)
	if err != nil || !hasAzurePricing(shown, "eastus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS) {
		t.Fatalf("another container of the storage account after set = (%+v, %v)", shown.PricingSettings, err)
	}

	// Pricing settings of two protocols together are refused.
	mixed := apiv1.StoragePatch{PricingSettings: wire.Of(apiv1.PricingSettingsPatch{Region: wire.Of(changedRegion), Location: wire.Of(changedRegion)})}
	for name, patch := range map[string]apiv1.StoragePatch{
		"mixed":         mixed,
		"GCS location":  {PricingSettings: wire.Of(apiv1.PricingSettingsPatch{Location: wire.Of(changedRegion)})},
		"bad kind":      azurePricingPatch(changedRegion, "Premium", changedRedundancy),
		"bad redundant": azurePricingPatch(changedRegion, changedKind, "XRS"),
	} {
		if _, err := selected.UpdateStorage(ctx, images.ID, patch); !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
			t.Fatalf("%s: set = %v, want INVALID_REQUEST", name, err)
		}
	}

	archive, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{URI: new("s3://archive"), Options: &apiv1.OptionValues{"region": "us-east-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := selected.UpdateStorage(ctx, archive.Storage.ID, azurePricingPatch(changedRegion, changedKind, changedRedundancy)); !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
		t.Fatalf("S3 set with Azure pricing = %v, want INVALID_REQUEST", err)
	}
}

// azurePricedFixture is a whole, complete swath/azure-objects/v1 listing of
// the Azure container "priced-container" in the storage account
// "pricedacct", written like swathtest.AzureObjects by a one-off program outside the
// repository with SeekParquet's writer, whose blobs are large enough that
// each access tier prices to a distinct nonzero amount: archive/backup.tar
// 13 GiB Archive, cold/old.bin 11 GiB Cold, disks/os.vhd 3 GiB with no
// access tier, mixed/cool.bin 7 GiB Cool, mixed/hot.bin 5 GiB Hot and z
// 2 GiB Hot.
const azurePricedFixture = "azure-objects-priced"

// TestAzureContainerCostFromItsStorageAccount prices an Azure container from
// its storage account's settings, each access tier at its own rate: the
// usage report carries the azure-blob price line, each tier's amount is its own
// and differs from every other, and the blob with no tier is unpriced.
func TestAzureContainerCostFromItsStorageAccount(t *testing.T) {
	const gib = 1 << 30
	ctx := context.Background()
	selected := openV1Record(t)
	created, err := createAzureContainer(ctx, selected, "pricedacct", "priced-container", &azurePricing{"eastus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created)
	if err := selected.ImportInUse(ctx, created.ID, azurePricedListing(t, "flat")); err != nil {
		t.Fatal(err)
	}
	prices, err := objprice.Azure("eastus", objprice.AzureStorageV2, "LRS", false)
	if err != nil || prices == nil {
		t.Fatalf("eastus StorageV2 LRS prices = (%v, %v)", prices, err)
	}

	result, err := selected.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	pricing := result.Pricing
	if pricing == nil || pricing.Service != objprice.ServiceAzureBlob || pricing.Region != "eastus" || !reflect.DeepEqual(pricing.Dimensions, prices.Dimensions) {
		t.Fatalf("usage report pricing = %+v, want azure-blob in eastus with %v", pricing, prices.Dimensions)
	}

	// Azure has no per-object minimum, so each tier bills its bytes as is.
	tiers := map[string]objprice.Estimate{
		"Hot":     prices.Class("Hot", 2, 7*gib, 7*gib),
		"Cool":    prices.Class("Cool", 1, 7*gib, 7*gib),
		"Cold":    prices.Class("Cold", 1, 11*gib, 11*gib),
		"Archive": prices.Class("Archive", 1, 13*gib, 13*gib),
		"":        prices.Class("", 1, 3*gib, 3*gib),
	}
	amounts := map[string]string{}
	total := objprice.Zero()
	for tier, estimate := range tiers {
		if (tier == "") != (estimate.MonthlyUSD == nil) {
			t.Fatalf("tier %q estimate = %+v: want each tier priced and no tier unpriced", tier, estimate)
		}
		if estimate.MonthlyUSD != nil {
			amount := objprice.FormatUSD(estimate.MonthlyUSD)
			if amount == objprice.FormatUSD(new(big.Rat)) {
				t.Fatalf("tier %q amount = %s, want a nonzero amount", tier, amount)
			}
			if other, seen := amounts[amount]; seen {
				t.Fatalf("tiers %q and %q both price to %s, want distinct amounts", tier, other, amount)
			}
			amounts[amount] = tier
		}
		total = total.Plus(estimate)
	}
	if len(result.Classes) != len(tiers) {
		t.Fatalf("usage report classes = %+v, want %d", result.Classes, len(tiers))
	}
	for _, class := range result.Classes {
		want := tiers[class.Class]
		if !sameEstimate(class.Cost, want) {
			t.Fatalf("tier %q estimate = %+v, want %+v", class.Class, class.Cost, want)
		}
	}
	if result.Cost == nil || !sameEstimate(*result.Cost, total) || total.UnpricedObjects != 1 || total.UnpricedBytes != 3*gib {
		t.Fatalf("usage report total = %+v, want %+v with the untiered blob unpriced", result.Cost, total)
	}
}

// azurePricedListing is a copy of azurePricedFixture whose storage account
// told the listing namespace, "" for nothing.
func azurePricedListing(t *testing.T, namespace string) string {
	t.Helper()
	listing := swathtest.Copy(t, swathtest.Dataset(t, azurePricedFixture))
	if namespace != "" {
		swathtest.EditManifest(t, listing, func(manifest map[string]any) {
			swathtest.Extension(manifest)["source"].(map[string]any)["namespace"] = namespace
		})
	}
	return listing
}

// TestAzureContainerIsPricedByItsNamespace prices the 7 GiB of Hot blobs by
// the namespace the listing in use says the storage account has: at the
// rates of a flat one, marked assumed, when it does not say, unless the
// container's option asserts it. The amounts are the list's 0.0208 and 0.021
// USD per GiB.
func TestAzureContainerIsPricedByItsNamespace(t *testing.T) {
	for _, test := range []struct {
		name       string
		namespace  string
		assumeFlat bool
		dimension  string
		hot        string
		assumed    bool
	}{
		{name: "flat", namespace: "flat", dimension: "false", hot: "0.145600"},
		{name: "hierarchical", namespace: "hierarchical", dimension: "true", hot: "0.147000"},
		{name: "unknown", dimension: "false", hot: "0.145600", assumed: true},
		{name: "asserted flat", assumeFlat: true, dimension: "false", hot: "0.145600"},
		{name: "hierarchical though asserted flat", namespace: "hierarchical", assumeFlat: true, dimension: "true", hot: "0.147000"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			record := openV1Record(t)
			created, err := createAzureContainer(ctx, record, "pricedacct", "priced-container", &azurePricing{"eastus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS})
			if err != nil {
				t.Fatal(err)
			}
			if test.assumeFlat {
				if _, err := record.UpdateStorage(ctx, created.ID, apiv1.StoragePatch{Options: &apiv1.BucketOptionsPatch{"assume_flat": true}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := record.ImportInUse(ctx, created.ID, azurePricedListing(t, test.namespace)); err != nil {
				t.Fatal(err)
			}

			result, err := record.backend.Explore.Summarize(ctx, swathtest.StorageIDOf(t, created), "", explore.UsageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if pricing := result.Pricing; pricing == nil || pricing.Dimensions["hierarchical_namespace"] != test.dimension || pricing.Assumed != test.assumed {
				t.Errorf("pricing = %+v, want hierarchical_namespace %s, assumed %t", pricing, test.dimension, test.assumed)
			}
			hot := slices.IndexFunc(result.Classes, func(class explore.SummaryClass) bool { return class.Class == "Hot" })
			if hot < 0 {
				t.Fatalf("classes = %+v, want Hot among them", result.Classes)
			}
			if cost := result.Classes[hot].Cost; objprice.FormatUSD(cost.MonthlyUSD) != test.hot || cost.Assumed != test.assumed {
				t.Errorf("Hot = %+v, want %s, assumed %t", cost, test.hot, test.assumed)
			}

			shown, err := record.GetStorage(ctx, created.ID)
			if err != nil || shown.Pricing == nil || shown.Pricing.Dimensions["hierarchical_namespace"] != test.dimension || (shown.Pricing.PriceBasis == apiv1.PriceBasisAssumed) != test.assumed {
				t.Errorf("getStorage pricing = %+v, %v, want hierarchical_namespace %s, assumed %t", shown.Pricing, err, test.dimension, test.assumed)
			}
		})
	}
}

// TestAHierarchicalAzureContainerReadsTheSameListedAndLive lists a container
// of an account with a hierarchical namespace, imports the listing, and reads
// the same container live: each counts a.txt, d/b.txt and the directories d
// and e, and prices the 8 bytes of Hot blobs as a hierarchical namespace's.
func TestAHierarchicalAzureContainerReadsTheSameListedAndLive(t *testing.T) {
	ctx := t.Context()
	fake := swathtest.FakeAzureAccount{Hierarchical: true, Listings: new(atomic.Int32)}
	server := httptest.NewServer(fake)
	defer server.Close()

	h := newBrowseHarness(t)
	h.SetOpenLive(func(ctx context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		location, options, err := bucket.Source(true, "")
		if err != nil {
			t.Fatal(err)
		}
		options.Endpoint = server.URL
		return source.Open(ctx, location, options)
	})
	created, err := h.Record.AddStorage(ctx, apiv1.CreateStorageRequest{
		URI: new("az://acct/cont"), LiveListing: new(true),
		PricingSettings: &apiv1.PricingSettings{Region: new("eastus"), AccountKind: new(apiv1.AzureAccountKindStorageV2), Redundancy: new(apiv1.AzureRedundancyLRS)},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)

	// The live read is first, while the record says nothing of the namespace.
	live, err := h.Inventories.SummarizeLive(ctx, id, "", explore.UsageQuery{}, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}

	listing, err := swathlist.BucketListing(storage.BucketRefreshBinding{Provider: storage.BucketProviderAzure, Namespace: "acct", Name: "cont"}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	listing.Connection.Endpoint = server.URL
	listing.Output, listing.Report = filepath.Join(t.TempDir(), "listing"), filepath.Join(t.TempDir(), "report.json")
	var log bytes.Buffer
	if exit := swathlist.RunListing(ctx, listing, io.Discard, &log); exit != 0 {
		t.Fatalf("list the container: exit %d, %s", exit, log.String())
	}
	if err := h.Record.ImportInUse(ctx, created.Storage.ID, listing.Output); err != nil {
		t.Fatal(err)
	}
	listed, err := h.Inventories.Summarize(ctx, id, "", explore.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}

	for name, got := range map[string]explore.Summary{"live": live, "listed": listed} {
		if got.Subtree.Files != 4 || got.Subtree.SizeBytes != 8 || got.FolderMarkers != 2 {
			t.Errorf("%s = %+v with %d folder markers, want 4 objects of 8 bytes with 2", name, got.Subtree, got.FolderMarkers)
		}
		if got.Pricing == nil || got.Pricing.Assumed || got.Pricing.Dimensions["hierarchical_namespace"] != "true" || got.Cost.BillableBytes != 8 || got.Cost.UnpricedObjects != 2 {
			t.Errorf("%s cost = %+v at %+v, want 8 bytes at a hierarchical namespace's rates and the directories unpriced", name, got.Cost, got.Pricing)
		}
	}
}
