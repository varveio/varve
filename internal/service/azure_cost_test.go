// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"math/big"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/objprice"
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
	container := apiv1.NewAzureBlobContainer{Container: name, StorageAccount: storageAccount}
	if pricing != nil {
		container.Region, container.AccountKind, container.Redundancy = &pricing.region, &pricing.accountKind, &pricing.redundancy
	}

	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolAzureBlob), Settings: swathtest.NewStorageSettings(container), Slug: &slug})
	return created.Storage, err
}

// hasAzurePricing reports whether container shows the given pricing
// settings.
func hasAzurePricing(container apiv1.Storage, region string, accountKind apiv1.AzureAccountKind, redundancy apiv1.AzureRedundancy) bool {
	settings, err := container.Settings.AsAzureBlobSettings()
	return err == nil &&
		settings.Region != nil && *settings.Region == region &&
		settings.AccountKind != nil && *settings.AccountKind == accountKind &&
		settings.Redundancy != nil && *settings.Redundancy == redundancy
}

// azurePricingPatch is a patch that sets an Azure container's pricing.
func azurePricingPatch(region string, accountKind apiv1.AzureAccountKind, redundancy apiv1.AzureRedundancy) apiv1.StoragePatch {
	return apiv1.StoragePatch{Kind: new(apiv1.StorageKindBucket), Protocol: new(apiv1.StorageProtocolAzureBlob), Settings: patchStorageSettings(apiv1.AzureBlobPatch{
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
		t.Fatalf("add with pricing = (%+v, %v)", images.Settings, err)
	}
	videos, err := createAzureContainer(ctx, selected, "mediastore", "videos", nil)
	videoSettings, settingsErr := videos.Settings.AsAzureBlobSettings()
	if err != nil || settingsErr != nil || videoSettings.Container != "videos" || videoSettings.Region != nil || videoSettings.AccountKind != nil || videoSettings.Redundancy != nil {
		t.Fatalf("add leaving pricing unset = (%+v, %v, %v)", videoSettings, err, settingsErr)
	}
	if _, err := createAzureContainer(ctx, selected, "mediastore", "clips", &azurePricing{"westus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS}); err != nil {
		t.Fatalf("add with other pricing = %v", err)
	}
	region := "eastus"
	if _, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolAzureBlob), Settings: swathtest.NewStorageSettings(apiv1.NewAzureBlobContainer{Container: "images", StorageAccount: "otherstore", Region: &region})}); !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
		t.Fatalf("add with a region alone = %v, want INVALID_REQUEST", err)
	}

	changedRegion := "westeurope"
	changedKind := apiv1.AzureAccountKindBlobStorage
	changedRedundancy := apiv1.AzureRedundancyGRS
	updated, err := selected.UpdateStorage(ctx, videos.ID, azurePricingPatch(changedRegion, changedKind, changedRedundancy))
	if err != nil || !hasAzurePricing(updated, "westeurope", apiv1.AzureAccountKindBlobStorage, apiv1.AzureRedundancyGRS) {
		t.Fatalf("set pricing = (%+v, %v)", updated.Settings, err)
	}
	shown, err := selected.GetStorage(ctx, images.ID)
	if err != nil || !hasAzurePricing(shown, "eastus", apiv1.AzureAccountKindStorageV2, apiv1.AzureRedundancyLRS) {
		t.Fatalf("another container of the storage account after set = (%+v, %v)", shown.Settings, err)
	}

	mixed := azurePricingPatch(changedRegion, changedKind, changedRedundancy)
	// A settings object containing leaves from different providers is refused.
	mixed.Settings = patchStorageSettings(map[string]any{"region": changedRegion, "location": changedRegion})
	for name, patch := range map[string]apiv1.StoragePatch{
		"mixed":         mixed,
		"GCS location":  {Kind: new(apiv1.StorageKindBucket), Protocol: new(apiv1.StorageProtocolGcs), Settings: patchStorageSettings(apiv1.GCSPatch{Location: wire.Of(changedRegion)})},
		"bad kind":      azurePricingPatch(changedRegion, "Premium", changedRedundancy),
		"bad redundant": azurePricingPatch(changedRegion, changedKind, "XRS"),
	} {
		if _, err := selected.UpdateStorage(ctx, images.ID, patch); !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
			t.Fatalf("%s: set = %v, want INVALID_REQUEST", name, err)
		}
	}

	archive, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{Bucket: "archive", Region: "us-east-1"})})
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
	if err := selected.ImportInUse(ctx, created.ID, swathtest.Dataset(t, azurePricedFixture)); err != nil {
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
