// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command gcsgen writes objprice's Google Cloud Storage rate card from the
// Cloud Billing Catalog API: the first-tier USD storage price of each storage
// class at each location. It is run by hand, with go generate in
// internal/objprice, and its output is committed.
//
// It authenticates with an API key (-api-key) or, without one, with a bearer
// token from `gcloud auth print-access-token`.
//
// It fails rather than guess. A SKU is read only when it is an on-demand
// storage price in GiBy.mo, which Google bills as 2^30 bytes, so prices are
// USD per GiB-month as written; its resource group names the storage class
// (storageClasses), so Autoclass and Rapid Bucket SKUs are left out. A
// zero-priced first band followed by a priced one is the free tier, which the
// estimate leaves out; any other first band must start at zero. Each card key
// is a location type and a lowercase location, such as region/us-central1,
// multi-region/us or dual-region/nam4. A dual-region SKU of one region, such
// as dual-region/us-central1, is that region's share of a configurable
// dual-region, which bills both of its regions; the run checks that rule
// against the predefined dual-regions (predefinedDualRegions) and stops when
// one disagrees or none can be checked. A location missing a price for a
// class every location has (requiredClasses) is left out, and a class priced
// twice at one key stops the run.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/objprice"
)

const catalogURL = "https://cloudbilling.googleapis.com/v1/services/95FF-2EF5-5EA1/skus"

// storageClasses maps a SKU's resource group to the storage class an object
// listing reports. Standard storage is in two groups, by location type.
var storageClasses = map[string]string{
	"RegionalStorage":      "STANDARD",
	"MultiRegionalStorage": "STANDARD",
	"NearlineStorage":      "NEARLINE",
	"ColdlineStorage":      "COLDLINE",
	"ArchiveStorage":       "ARCHIVE",
	"DRAStorage":           "DURABLE_REDUCED_AVAILABILITY",
}

// requiredClasses must have a price at every key the card keeps.
var requiredClasses = []string{"STANDARD", "NEARLINE", "COLDLINE", "ARCHIVE"}

// multiRegions are the GCS multi-region locations, by the service region the
// catalog names them with.
var multiRegions = map[string]string{
	"us":     "us",
	"eu":     "eu",
	"europe": "eu",
	"asia":   "asia",
}

// predefinedDualRegions are the regions of each predefined dual-region, from
// https://cloud.google.com/storage/docs/locations#predefined.
var predefinedDualRegions = map[string][2]string{
	"nam4":  {"us-central1", "us-east1"},
	"eur4":  {"europe-north1", "europe-west4"},
	"eur5":  {"europe-west1", "europe-west2"},
	"eur7":  {"europe-west2", "europe-west3"},
	"eur8":  {"europe-west3", "europe-west6"},
	"asia1": {"asia-northeast1", "asia-northeast2"},
}

func main() {
	output := flag.String("o", "", "the rate card file to write")
	apiKey := flag.String("api-key", "", "a Google Cloud API key; without one, gcloud's access token")
	flag.Parse()
	if *output == "" {
		fmt.Fprintln(os.Stderr, "usage: gcsgen [-api-key KEY] -o FILE")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	skus, err := fetchCatalog(ctx, *apiKey)
	var card objprice.Card
	if err == nil {
		card, err = build(skus, time.Now().UTC(), os.Stderr)
	}
	if err == nil {
		err = objprice.WriteCard(*output, card)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gcsgen:", err)
		os.Exit(1)
	}
}

// sku is the part of one catalog SKU the card needs.
type sku struct {
	SkuID       string `json:"skuId"`
	Description string `json:"description"`
	Category    struct {
		ResourceFamily string `json:"resourceFamily"`
		ResourceGroup  string `json:"resourceGroup"`
		UsageType      string `json:"usageType"`
	} `json:"category"`
	ServiceRegions []string `json:"serviceRegions"`
	PricingInfo    []struct {
		PricingExpression struct {
			UsageUnit   string `json:"usageUnit"`
			TieredRates []struct {
				StartUsageAmount float64 `json:"startUsageAmount"`
				UnitPrice        struct {
					CurrencyCode string `json:"currencyCode"`
					Units        string `json:"units"`
					Nanos        int64  `json:"nanos"`
				} `json:"unitPrice"`
			} `json:"tieredRates"`
		} `json:"pricingExpression"`
	} `json:"pricingInfo"`
}

type catalogPage struct {
	Skus          []sku  `json:"skus"`
	NextPageToken string `json:"nextPageToken"`
}

func build(skus []sku, now time.Time, log io.Writer) (objprice.Card, error) {
	// The card's definition is the embedded one's; only its date, sources
	// and prices are read from the catalog.
	card, err := objprice.EmbeddedCard(objprice.ServiceGCS)
	if err != nil {
		return objprice.Card{}, err
	}

	card.Fetched = now.Format(time.DateOnly)
	card.Sources = []objprice.Source{{URL: catalogURL}}
	card.Locations = map[string]map[string]string{}

	for _, item := range skus {
		class, ok := storageClasses[item.Category.ResourceGroup]
		if !ok || item.Category.ResourceFamily != "Storage" || item.Category.UsageType != "OnDemand" {
			continue
		}
		if len(item.PricingInfo) != 1 {
			return objprice.Card{}, fmt.Errorf("SKU %s has %d price lists, want 1", item.SkuID, len(item.PricingInfo))
		}
		// The same groups hold early-deletion charges, priced per GiBy.d.
		if item.PricingInfo[0].PricingExpression.UsageUnit != "GiBy.mo" {
			continue
		}

		price, err := firstBand(item)
		if err != nil {
			return objprice.Card{}, err
		}
		keys, err := locationKeys(item)
		if err != nil {
			return objprice.Card{}, err
		}
		for _, key := range keys {
			if card.Locations[key] == nil {
				card.Locations[key] = map[string]string{}
			}
			if existing, ok := card.Locations[key][class]; ok && existing != price {
				return objprice.Card{}, fmt.Errorf("%s at %s has two prices, %s and %s", class, key, existing, price)
			}
			card.Locations[key][class] = price
		}
	}

	if err := checkDualRegions(card.Locations); err != nil {
		return objprice.Card{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(card.Locations)) {
		for _, class := range requiredClasses {
			if _, ok := card.Locations[key][class]; !ok {
				delete(card.Locations, key)
				fmt.Fprintf(log, "gcsgen: left out %s: no %s price\n", key, class)
				break
			}
		}
	}
	if len(card.Locations) == 0 {
		return objprice.Card{}, errors.New("no location has prices")
	}

	return card, nil
}

// locationKeys names the card keys one SKU prices: its location type and
// each lowercase location it applies to.
func locationKeys(item sku) ([]string, error) {
	if len(item.ServiceRegions) == 0 {
		return nil, fmt.Errorf("SKU %s names no location", item.SkuID)
	}

	keys := make([]string, 0, len(item.ServiceRegions))
	for _, location := range item.ServiceRegions {
		location = strings.ToLower(location)
		multi, isMulti := multiRegions[location]
		switch {
		case isMulti:
			keys = append(keys, objprice.GCSLocationMultiRegion+"/"+multi)
		case strings.HasSuffix(item.Description, " Multi-region"):
			return nil, fmt.Errorf("SKU %s is a multi-region price at %s, which is not a multi-region", item.SkuID, location)
		case strings.HasSuffix(item.Description, " Dual-region"):
			keys = append(keys, objprice.GCSLocationDualRegion+"/"+location)
		default:
			keys = append(keys, objprice.GCSLocationRegion+"/"+location)
		}
	}

	return keys, nil
}

// firstBand reads a SKU's first-tier USD price, after a free tier.
func firstBand(item sku) (string, error) {
	rates := item.PricingInfo[0].PricingExpression.TieredRates
	if len(rates) == 0 || rates[0].StartUsageAmount != 0 {
		return "", fmt.Errorf("SKU %s has no band starting at zero", item.SkuID)
	}

	band := rates[0]
	price, err := decimal(item.SkuID, band.UnitPrice.CurrencyCode, band.UnitPrice.Units, band.UnitPrice.Nanos)
	if err != nil {
		return "", err
	}
	if price == "0" && len(rates) > 1 {
		band = rates[1]
		price, err = decimal(item.SkuID, band.UnitPrice.CurrencyCode, band.UnitPrice.Units, band.UnitPrice.Nanos)
		if err != nil {
			return "", err
		}
	}

	return price, nil
}

// decimal writes a catalog amount, whole units and billionths, as a decimal
// string with no trailing zeros, such as 0.02 for units 0 and nanos 20000000.
func decimal(skuID, currency, units string, nanos int64) (string, error) {
	if currency != "USD" {
		return "", fmt.Errorf("SKU %s is priced in %q, not USD", skuID, currency)
	}
	whole, err := strconv.ParseInt(units, 10, 64)
	if err != nil || whole < 0 || nanos < 0 || nanos >= 1e9 {
		return "", fmt.Errorf("SKU %s has a malformed price %q units and %d nanos", skuID, units, nanos)
	}

	price := fmt.Sprintf("%d.%09d", whole, nanos)
	price = strings.TrimRight(price, "0")

	return strings.TrimSuffix(price, "."), nil
}

// checkDualRegions checks that each predefined dual-region costs the sum of
// its two regions' dual-region prices, the rule a configurable dual-region is
// priced by. A predefined dual-region whose regions have no dual-region price
// is not checked; at least one must be.
func checkDualRegions(locations map[string]map[string]string) error {
	checked := 0
	for _, name := range slices.Sorted(maps.Keys(predefinedDualRegions)) {
		regions := predefinedDualRegions[name]
		whole := locations[objprice.GCSLocationDualRegion+"/"+name]
		first := locations[objprice.GCSLocationDualRegion+"/"+regions[0]]
		second := locations[objprice.GCSLocationDualRegion+"/"+regions[1]]
		if whole == nil || first == nil || second == nil {
			continue
		}

		for _, class := range requiredClasses {
			sum, ok := sumPrices(first[class], second[class])
			want, wantOK := new(big.Rat).SetString(whole[class])
			if !ok || !wantOK {
				return fmt.Errorf("dual-region %s cannot be checked for %s", name, class)
			}
			if sum.Cmp(want) != 0 {
				return fmt.Errorf("dual-region %s prices %s at %s, not the sum %s of %s and %s", name, class, whole[class], sum.FloatString(9), regions[0], regions[1])
			}
		}
		checked++
	}
	if checked == 0 {
		return errors.New("no predefined dual-region could be checked against its regions")
	}

	return nil
}

func sumPrices(first, second string) (*big.Rat, bool) {
	left, ok := new(big.Rat).SetString(first)
	if !ok {
		return nil, false
	}
	right, ok := new(big.Rat).SetString(second)
	if !ok {
		return nil, false
	}

	return left.Add(left, right), true
}

// fetchCatalog reads every SKU of the Cloud Storage service, priced in USD.
func fetchCatalog(ctx context.Context, apiKey string) ([]sku, error) {
	token := ""
	if apiKey == "" {
		output, err := exec.CommandContext(ctx, "gcloud", "auth", "print-access-token").Output()
		if err != nil {
			return nil, fmt.Errorf("gcloud auth print-access-token: %w", err)
		}
		token = strings.TrimSpace(string(output))
	}

	var skus []sku
	pageToken := ""
	for {
		query := url.Values{"currencyCode": {"USD"}, "pageSize": {"5000"}}
		if apiKey != "" {
			query.Set("key", apiKey)
		}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}

		var page catalogPage
		if err := fetch(ctx, catalogURL+"?"+query.Encode(), token, &page); err != nil {
			return nil, err
		}
		skus = append(skus, page.Skus...)
		if page.NextPageToken == "" {
			return skus, nil
		}
		pageToken = page.NextPageToken
	}
}

func fetch(ctx context.Context, address, token string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	// Errors name the catalog, not the address, which may hold an API key.
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("GET %s: request failed", catalogURL)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		io.Copy(io.Discard, response.Body)
		return fmt.Errorf("GET %s: %s", catalogURL, response.Status)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		return fmt.Errorf("GET %s: %w", catalogURL, err)
	}

	return nil
}
