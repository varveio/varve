// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command azuregen writes objprice's Azure Blob Storage rate card from the
// Azure Retail Prices API: the first-band USD price of each access tier for
// each region, account kind, hierarchical namespace setting and redundancy. It
// is run by hand, with go generate in internal/objprice, and its
// output is committed.
//
// It fails rather than guess. A price is taken only from a block blob product
// whose account kind it knows (products), a Consumption price, not a
// reservation, and a meter named exactly "<Tier> <Redundancy> Data Stored", so
// neither a free-grant meter nor a Premium or page blob product is read as a
// tier. Each price must be in USD, per 1 GB/Month, which Azure bills as 2^30
// bytes, so prices are USD per GiB-month as written. Only the first band
// (tierMinimumUnits 0) is kept; a key priced twice at different amounts stops
// the run. A key missing a tier every standard account offers
// (requiredTiers) is left out rather than leaving that tier unpriced there.
//
// The API has no publication date; a source's published date is the newest
// effective date among the storage prices it read.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/objprice"
)

const pricesURL = "https://prices.azure.com/api/retail/prices"

// account is the storage account settings one product is priced for.
type account struct {
	kind                  string
	hierarchicalNamespace bool
}

// products maps each block blob product to its account settings. Premium,
// page blob, append blob and Data Lake products are not read.
var products = map[string]account{
	"General Block Blob v2":                        {kind: objprice.AzureStorageV2},
	"General Block Blob v2 Hierarchical Namespace": {kind: objprice.AzureStorageV2, hierarchicalNamespace: true},
	"Blob Storage":                                 {kind: objprice.AzureBlobStorage},
}

// storageMeter is a tier's data stored meter: its access tier, as a listing
// reports it, and its redundancy.
var storageMeter = regexp.MustCompile(`^(Hot|Cool|Cold|Archive) (LRS|ZRS|GRS|RA-GRS|GZRS|RA-GZRS) Data Stored$`)

// requiredTiers must have a price at every key the card keeps.
var requiredTiers = []string{"Hot", "Cool"}

// armRegion is an Azure Resource Manager region name, such as westeurope.
var armRegion = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// decimalPrice is a non-negative price as the API writes it.
var decimalPrice = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func main() {
	output := flag.String("o", "", "the rate card file to write")
	flag.Parse()
	if *output == "" {
		fmt.Fprintln(os.Stderr, "usage: azuregen -o FILE")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	card, err := build(ctx, pricesURL, time.Now().UTC())
	if err == nil {
		err = objprice.WriteCard(*output, card)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "azuregen:", err)
		os.Exit(1)
	}
}

// page is one page of the Retail Prices API.
type page struct {
	Items        []item `json:"Items"`
	NextPageLink string `json:"NextPageLink"`
}

// item is the part of one retail price the card needs.
type item struct {
	ServiceName        string      `json:"serviceName"`
	ProductName        string      `json:"productName"`
	MeterName          string      `json:"meterName"`
	ARMRegionName      string      `json:"armRegionName"`
	Type               string      `json:"type"`
	UnitOfMeasure      string      `json:"unitOfMeasure"`
	CurrencyCode       string      `json:"currencyCode"`
	TierMinimumUnits   float64     `json:"tierMinimumUnits"`
	RetailPrice        json.Number `json:"retailPrice"`
	EffectiveStartDate string      `json:"effectiveStartDate"`
}

// query asks for the products' Consumption prices, on the API's documented
// filter fields only; storagePrices checks each row again, its unit among them.
func query(base string) string {
	names := slices.Sorted(maps.Keys(products))
	for i, name := range names {
		names[i] = "productName eq '" + name + "'"
	}
	filter := "serviceName eq 'Storage' and priceType eq 'Consumption' and (" +
		strings.Join(names, " or ") + ")"

	return base + "?" + url.Values{"$filter": {filter}}.Encode()
}

func build(ctx context.Context, base string, now time.Time) (objprice.Card, error) {
	source := query(base)
	var items []item
	for next := source; next != ""; {
		var p page
		if err := fetch(ctx, next, &p); err != nil {
			return objprice.Card{}, err
		}
		items = append(items, p.Items...)
		next = p.NextPageLink
	}

	locations, published, err := storagePrices(items)
	if err != nil {
		return objprice.Card{}, err
	}

	skipped := leaveOutIncomplete(locations)
	for _, key := range slices.Sorted(maps.Keys(skipped)) {
		fmt.Fprintf(os.Stderr, "azuregen: left out %s: %s\n", key, skipped[key])
	}
	if len(locations) == 0 {
		return objprice.Card{}, errors.New("no account settings have prices")
	}

	// The card's definition is the embedded one's; only its date, sources
	// and prices are read from the API.
	card, err := objprice.EmbeddedCard(objprice.ServiceAzureBlob)
	if err != nil {
		return objprice.Card{}, err
	}

	card.Fetched = now.Format(time.DateOnly)
	card.Sources = []objprice.Source{{URL: source, Published: published}}
	card.Locations = locations

	return card, nil
}

// storagePrices reads the first-band price of each tier at each location key,
// and the newest effective date among all it read.
func storagePrices(items []item) (map[string]map[string]string, string, error) {
	locations := map[string]map[string]string{}
	var published string
	for _, it := range items {
		settings, ok := products[it.ProductName]
		meter := storageMeter.FindStringSubmatch(it.MeterName)
		if !ok || meter == nil || it.ServiceName != "Storage" || it.Type != "Consumption" {
			continue
		}
		if it.TierMinimumUnits != 0 {
			continue
		}

		price, err := checkPrice(it)
		if err != nil {
			return nil, "", err
		}
		tier, redundancy := meter[1], meter[2]
		key := objprice.AzureLocationKey(it.ARMRegionName, settings.kind, redundancy, settings.hierarchicalNamespace)
		if locations[key] == nil {
			locations[key] = map[string]string{}
		}
		if existing, ok := locations[key][tier]; ok && existing != price {
			return nil, "", fmt.Errorf("%s %s has two prices, %s and %s", key, tier, existing, price)
		}
		locations[key][tier] = price
		published = max(published, it.EffectiveStartDate)
	}

	return locations, published, nil
}

// checkPrice returns an item's price as a decimal string, or why it cannot be
// read as USD per GiB-month in a known region.
func checkPrice(it item) (string, error) {
	line := it.ProductName + " " + it.MeterName + " in " + it.ARMRegionName
	if !armRegion.MatchString(it.ARMRegionName) {
		return "", fmt.Errorf("%s has a malformed region %q", line, it.ARMRegionName)
	}
	if it.CurrencyCode != "USD" {
		return "", fmt.Errorf("%s is priced in %q, not USD", line, it.CurrencyCode)
	}
	if it.UnitOfMeasure != "1 GB/Month" {
		return "", fmt.Errorf("%s is priced per %q, not 1 GB/Month", line, it.UnitOfMeasure)
	}
	if !decimalPrice.MatchString(string(it.RetailPrice)) {
		return "", fmt.Errorf("%s has a malformed price %q", line, it.RetailPrice)
	}

	return trimZeros(string(it.RetailPrice)), nil
}

// leaveOutIncomplete deletes each key missing a required tier and returns why.
func leaveOutIncomplete(locations map[string]map[string]string) map[string]string {
	skipped := map[string]string{}
	for key, prices := range locations {
		for _, tier := range requiredTiers {
			if _, ok := prices[tier]; !ok {
				delete(locations, key)
				skipped[key] = "no " + tier + " price"
				break
			}
		}
	}

	return skipped
}

// trimZeros writes 0.0230 as 0.023 and 0.0 as 0.
func trimZeros(price string) string {
	if !strings.Contains(price, ".") {
		return price
	}
	price = strings.TrimRight(price, "0")

	return strings.TrimSuffix(price, ".")
}

func fetch(ctx context.Context, link string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		io.Copy(io.Discard, response.Body)
		return fmt.Errorf("GET %s: %s", link, response.Status)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		return fmt.Errorf("GET %s: %w", link, err)
	}

	return nil
}
