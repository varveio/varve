// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"maps"
	"math/big"
	"testing"
)

func TestEmbeddedAzureCardCoversTheMainRegions(t *testing.T) {
	card := embedded(t, ServiceAzureBlob)
	for _, region := range []string{"eastus", "westeurope"} {
		key := AzureLocationKey(region, AzureStorageV2, "LRS", false)
		for _, tier := range []string{"Hot", "Cool"} {
			price, ok := card.Locations[key][tier]
			if !ok {
				t.Fatalf("%s has no %s price", key, tier)
			}
			if _, ok := new(big.Rat).SetString(price); !ok {
				t.Fatalf("%s %s price %q is not a decimal", key, tier, price)
			}
		}
	}
}

func TestAzurePricesTiersAtItsAccountSettings(t *testing.T) {
	prices, err := Azure("eastus", AzureStorageV2, "LRS", false)
	if err != nil {
		t.Fatal(err)
	}
	if prices == nil {
		t.Fatal("no prices for eastus StorageV2 LRS")
	}

	want := map[string]string{"account_kind": "StorageV2", "hierarchical_namespace": "false", "redundancy": "LRS"}
	if prices.Service != ServiceAzureBlob || prices.Region != "eastus" || !maps.Equal(prices.Dimensions, want) {
		t.Fatalf("price line = %s %s %v", prices.Service, prices.Region, prices.Dimensions)
	}
	if prices.ClassMinimums() != nil {
		t.Fatalf("minimums = %v, want none", prices.ClassMinimums())
	}

	// 3 GiB of Hot cost three times the card's Hot rate, with no overhead.
	estimate := prices.Class("Hot", 5, 3*gib, 3*gib)
	wantUSD := new(big.Rat).Mul(big.NewRat(3, 1), prices.rates["Hot"])
	if estimate.MonthlyUSD == nil || estimate.MonthlyUSD.Cmp(wantUSD) != 0 || estimate.BillableBytes != 3*gib {
		t.Fatalf("Hot estimate = %+v, want %s", estimate, FormatUSD(wantUSD))
	}

	// A one-byte Archive blob bills one byte: Azure publishes no per-blob size.
	if estimate := prices.Class("Archive", 1, 1, 1); estimate.MonthlyUSD == nil || estimate.BillableBytes != 1 {
		t.Fatalf("Archive estimate = %+v", estimate)
	}
}

func TestAzureLeavesWhatTheCardLacksUnpriced(t *testing.T) {
	zoneRedundant, err := Azure("eastus", AzureStorageV2, "ZRS", false)
	if err != nil || zoneRedundant == nil {
		t.Fatalf("eastus ZRS prices = %v, %v", zoneRedundant, err)
	}
	for _, tier := range []string{"Archive", "Premium", "P10", ""} {
		if estimate := zoneRedundant.Class(tier, 2, 10, 10); estimate.MonthlyUSD != nil || estimate.UnpricedObjects != 2 {
			t.Fatalf("ZRS %q estimate = %+v, want unpriced", tier, estimate)
		}
	}

	for _, settings := range []struct {
		region, accountKind, redundancy string
		hierarchicalNamespace           bool
	}{
		{"marsnorth", AzureStorageV2, "LRS", false},
		{"eastus", "BlockBlobStorage", "LRS", false},
		{"eastus", AzureBlobStorage, "LRS", true},
		{"eastus", AzureStorageV2, "Standard_LRS", false},
	} {
		prices, err := Azure(settings.region, settings.accountKind, settings.redundancy, settings.hierarchicalNamespace)
		if err != nil || prices != nil {
			t.Fatalf("%+v: prices = %+v, %v, want none", settings, prices, err)
		}
	}
}

// TestAzureNamespaceSelectsTheRates: a hierarchical namespace has rates of
// its own, and an unknown one is assumed flat, marked so.
func TestAzureNamespaceSelectsTheRates(t *testing.T) {
	for _, test := range []struct {
		name         string
		hierarchical *bool
		hot          string
		assumed      bool
	}{
		{"flat", new(false), "0.020800", false},
		{"hierarchical", new(true), "0.021000", false},
		{"unknown", nil, "0.020800", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			prices, err := Lookup(BucketFacts{Provider: providerAzure, Region: new("eastus"), AccountKind: new(AzureStorageV2), Redundancy: new("LRS"), HierarchicalNamespace: test.hierarchical})
			if err != nil || prices == nil {
				t.Fatalf("Lookup = %v, %v", prices, err)
			}
			if estimate := prices.Class("Hot", 1, gib, gib); FormatUSD(estimate.MonthlyUSD) != test.hot || estimate.Assumed != test.assumed {
				t.Errorf("1 GiB Hot = %+v, want %s, assumed %t", estimate, test.hot, test.assumed)
			}
		})
	}
}
