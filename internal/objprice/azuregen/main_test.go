// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// sample is a few retail prices captured from the API: block blob tiers in
// eastus and westeurope, higher Hot bands, and lines the card must not read,
// a Turbo tier, a free grant, a Premium and a Data Lake product, and an
// israelcentral GRS key with Cool alone.
func sample(t *testing.T) []item {
	t.Helper()

	data, err := os.ReadFile("testdata/retail-prices.json")
	if err != nil {
		t.Fatal(err)
	}
	var p page
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}

	return p.Items
}

func TestBuildFollowsPagesAndKeepsFirstBandTiers(t *testing.T) {
	items := sample(t)
	half := len(items) / 2
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := page{Items: items[half:]}
		if r.URL.Query().Get("page") == "" {
			if filter := r.URL.Query().Get("$filter"); !strings.Contains(filter, "priceType eq 'Consumption'") {
				t.Errorf("filter = %q", filter)
			}
			p = page{Items: items[:half], NextPageLink: server.URL + "/?page=2"}
		}
		json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()

	card, err := build(context.Background(), server.URL, time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]map[string]string{
		"eastus/StorageV2/false/LRS":     {"Hot": "0.0208", "Cool": "0.0152", "Cold": "0.0036", "Archive": "0.00099"},
		"eastus/StorageV2/false/ZRS":     {"Hot": "0.026", "Cool": "0.019"},
		"eastus/StorageV2/true/LRS":      {"Hot": "0.021", "Cool": "0.015"},
		"eastus/BlobStorage/false/LRS":   {"Hot": "0.0208", "Cool": "0.0152"},
		"westeurope/StorageV2/false/LRS": {"Hot": "0.0196", "Cool": "0.01"},
	}
	if !maps.EqualFunc(card.Locations, want, maps.Equal) {
		t.Fatalf("locations = %v, want %v", card.Locations, want)
	}
	if card.Service != "azure-blob" || card.Fetched != "2026-11-24" || len(card.Sources) != 1 {
		t.Fatalf("card = %+v", card)
	}
	if card.Sources[0].Published != "2025-05-01T00:00:00Z" {
		t.Fatalf("published = %q, want the newest effective date read", card.Sources[0].Published)
	}
}

func TestStoragePricesFailsRatherThanGuess(t *testing.T) {
	for name, change := range map[string]func(*item){
		"another currency": func(it *item) { it.CurrencyCode = "EUR" },
		"another unit":     func(it *item) { it.UnitOfMeasure = "1 TB/Month" },
		"malformed price":  func(it *item) { it.RetailPrice = "1e-05" },
		"negative price":   func(it *item) { it.RetailPrice = "-0.02" },
		"no region":        func(it *item) { it.ARMRegionName = "" },
	} {
		items := sample(t)
		change(&items[0])
		if _, _, err := storagePrices(items); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}

	items := sample(t)
	twice := items[0]
	twice.RetailPrice = "0.03"
	if _, _, err := storagePrices(append(items, twice)); err == nil || !strings.Contains(err.Error(), "two prices") {
		t.Fatalf("two prices for one key: err = %v", err)
	}
}

func TestStoragePricesSkipsReservations(t *testing.T) {
	items := sample(t)
	reserved := items[0]
	reserved.Type = "Reservation"
	reserved.RetailPrice = "0.01"

	locations, _, err := storagePrices(append(items, reserved))
	if err != nil {
		t.Fatal(err)
	}
	if got := locations["eastus/StorageV2/false/LRS"]["Hot"]; got != "0.0208" {
		t.Fatalf("Hot = %s, want the Consumption price 0.0208", got)
	}
}
