// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// testdata/skus.json holds catalog SKUs captured on 2026-11-24: every price
// of Iowa, South Carolina, nam4 and the US and Europe multi-regions, with
// their early-deletion lines, Belgium's Standard price alone, and an
// Autoclass and a Rapid Bucket line.
func sampleSKUs(t *testing.T) []sku {
	t.Helper()

	data, err := os.ReadFile("testdata/skus.json")
	if err != nil {
		t.Fatal(err)
	}
	var page catalogPage
	if err := json.Unmarshal(data, &page); err != nil {
		t.Fatal(err)
	}

	return page.Skus
}

func TestBuildSelectsFirstTierStoragePrices(t *testing.T) {
	var log strings.Builder
	card, err := build(sampleSKUs(t), time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC), &log)
	if err != nil {
		t.Fatal(err)
	}

	keys := slices.Sorted(maps.Keys(card.Locations))
	want := []string{
		"dual-region/nam4",
		"dual-region/us-central1",
		"dual-region/us-east1",
		"multi-region/eu",
		"multi-region/us",
		"region/us-central1",
		"region/us-east1",
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if !strings.Contains(log.String(), "left out region/europe-west1: no NEARLINE price") {
		t.Fatalf("log = %q, want Belgium left out", log.String())
	}
	if card.Service != "gcp-gcs" || card.Fetched != "2026-11-24" {
		t.Fatalf("card = %s fetched %s", card.Service, card.Fetched)
	}

	// Standard in Iowa is the US Regional line after its 5 GiB free tier,
	// never Autoclass or Rapid Bucket.
	iowa := card.Locations["region/us-central1"]
	if iowa["STANDARD"] != "0.02" || iowa["NEARLINE"] != "0.01" || iowa["COLDLINE"] != "0.004" || iowa["ARCHIVE"] != "0.0012" {
		t.Fatalf("us-central1 = %v", iowa)
	}
	if len(iowa) != 4 {
		t.Fatalf("us-central1 has %d classes, want 4", len(iowa))
	}
	if card.Locations["multi-region/eu"]["STANDARD"] != "0.026" {
		t.Fatalf("eu = %v", card.Locations["multi-region/eu"])
	}
	if card.Locations["dual-region/us-central1"]["STANDARD"] != "0.022" || card.Locations["dual-region/nam4"]["STANDARD"] != "0.044" {
		t.Fatalf("dual-region prices = %v and %v", card.Locations["dual-region/us-central1"], card.Locations["dual-region/nam4"])
	}
}

func TestBuildStopsWhenADualRegionIsNotItsRegionsSum(t *testing.T) {
	skus := sampleSKUs(t)
	for index := range skus {
		if skus[index].Description == "Standard Storage Iowa/South Carolina Dual-region" {
			skus[index].PricingInfo[0].PricingExpression.TieredRates[0].UnitPrice.Nanos = 45000000
		}
	}

	_, err := build(skus, time.Now(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "dual-region nam4 prices STANDARD at 0.045") {
		t.Fatalf("err = %v, want the nam4 mismatch", err)
	}
}

func TestBuildRefusesAnotherCurrency(t *testing.T) {
	skus := sampleSKUs(t)
	skus[0].PricingInfo[0].PricingExpression.TieredRates[0].UnitPrice.CurrencyCode = "EUR"

	_, err := build(skus, time.Now(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), `priced in "EUR"`) {
		t.Fatalf("err = %v, want a currency refusal", err)
	}
}
