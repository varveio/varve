// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"testing"
)

func gcsPrices(t *testing.T, location, locationType string, dualRegions ...string) *Prices {
	t.Helper()

	prices, err := Lookup(BucketFacts{Provider: "gcs", Region: &location, LocationType: &locationType, DualRegions: dualRegions})
	if err != nil {
		t.Fatal(err)
	}

	return prices
}

func TestGCSRegionPricesEachClass(t *testing.T) {
	prices := gcsPrices(t, "US-CENTRAL1", GCSLocationRegion)
	if prices == nil {
		t.Fatal("no prices for us-central1")
	}
	if prices.Service != ServiceGCS || prices.Region != "us-central1" || prices.Dimensions["location_type"] != "region" || len(prices.Dimensions) != 1 {
		t.Fatalf("prices name %s %s %v", prices.Service, prices.Region, prices.Dimensions)
	}
	if len(prices.ClassMinimums()) != 0 {
		t.Fatalf("GCS minimums = %v, want none", prices.ClassMinimums())
	}

	// A GiB of Standard at $0.02 and a million 1 KiB Archive objects, about
	// 0.95 GiB at $0.0012 with no per-object charge.
	standard := prices.Class("STANDARD", 1, gib, gib)
	archive := prices.Class("ARCHIVE", 1_000_000, 1_024_000_000, 1_024_000_000)
	if got := usd(standard); got != "0.020000" {
		t.Fatalf("STANDARD = %s, want 0.020000", got)
	}
	if got := usd(archive); got != "0.001144" || archive.BillableBytes != 1_024_000_000 {
		t.Fatalf("ARCHIVE = %s billing %d, want 0.001144 billing 1024000000", got, archive.BillableBytes)
	}
	if got := usd(prices.Class("MULTI_REGIONAL", 1, gib, gib)); got != "null" {
		t.Fatalf("legacy MULTI_REGIONAL = %s, want unpriced", got)
	}
}

func TestGCSLocationTypeChoosesThePriceLine(t *testing.T) {
	multi := gcsPrices(t, "us", GCSLocationMultiRegion)
	if got := usd(multi.Class("STANDARD", 1, gib, gib)); got != "0.026000" {
		t.Fatalf("multi-region us STANDARD = %s, want 0.026000", got)
	}

	predefined := gcsPrices(t, "nam4", GCSLocationDualRegion)
	if got := usd(predefined.Class("STANDARD", 1, gib, gib)); got != "0.044000" {
		t.Fatalf("nam4 STANDARD = %s, want 0.044000", got)
	}

	// A configurable dual-region in the US bills both regions at their
	// dual-region rate, the same as nam4 for the same two regions.
	configurable := gcsPrices(t, "US", GCSLocationDualRegion, "us-central1", "US-EAST1")
	if got := usd(configurable.Class("STANDARD", 1, gib, gib)); got != "0.044000" {
		t.Fatalf("us dual-region STANDARD = %s, want 0.044000", got)
	}
	if configurable.Region != "us" || configurable.Dimensions["dual_regions"] != "us-central1,us-east1" {
		t.Fatalf("configurable dual-region names %s %v", configurable.Region, configurable.Dimensions)
	}
}

func TestGCSDualRegionSumsUnequalShares(t *testing.T) {
	prices := gcsPrices(t, "asia", GCSLocationDualRegion, "asia-east1", "asia-south1")
	// One GiB incurs both STANDARD shares, $0.022 and $0.0253.
	if got := usd(prices.Class("STANDARD", 1, gib, gib)); got != "0.047300" {
		t.Fatalf("asia dual-region STANDARD = %s, want 0.047300", got)
	}
}

func TestGCSWithoutAPriceLineIsNil(t *testing.T) {
	region := "us-central1"
	regional := GCSLocationRegion
	for name, prices := range map[string]*Prices{
		"no location":             mustGCS(t, nil, &regional, nil),
		"no location type":        mustGCS(t, &region, nil, nil),
		"wrong location type":     gcsPrices(t, "us-central1", GCSLocationMultiRegion),
		"unknown location":        gcsPrices(t, "mars-north1", GCSLocationRegion),
		"dual-region without us":  gcsPrices(t, "us", GCSLocationDualRegion),
		"one dual region":         gcsPrices(t, "us", GCSLocationDualRegion, "us-central1"),
		"region with no share":    gcsPrices(t, "eu", GCSLocationDualRegion, "europe-west1", "europe-west2"),
		"a region's share alone":  gcsPrices(t, "us-central1", GCSLocationDualRegion),
		"a dual-region as member": gcsPrices(t, "us", GCSLocationDualRegion, "nam4", "us-central1"),
		"a pair on nam4":          gcsPrices(t, "nam4", GCSLocationDualRegion, "us-central1", "us-east4"),
	} {
		if prices != nil {
			t.Fatalf("%s: prices = %+v, want nil", name, prices)
		}
	}

	// A configurable dual-region outside us, eu and asia is priced from its pair.
	if gcsPrices(t, "au", GCSLocationDualRegion, "australia-southeast1", "australia-southeast2") == nil {
		t.Fatal("the au configurable dual-region has no price")
	}
}

func mustGCS(t *testing.T, region, locationType *string, dualRegions []string) *Prices {
	t.Helper()

	prices, err := Lookup(BucketFacts{Provider: "gcs", Region: region, LocationType: locationType, DualRegions: dualRegions})
	if err != nil {
		t.Fatal(err)
	}

	return prices
}
