// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"encoding/json"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file is the oracle for the conversion to version-1 cards: the three
// provider selectors and the estimate of commit 28aee4dd, kept apart from the
// code they are compared with, on that commit's rate cards, which
// testdata/legacy-28aee4dd holds as committed (git show
// 28aee4dd:internal/objprice/rates/NAME.json). It reads nothing of the
// converted cards. Only its names differ from the original.

type legacyCard struct {
	Service   string                       `json:"service"`
	Unit      string                       `json:"unit"`
	Fetched   string                       `json:"fetched"`
	Sources   []Source                     `json:"sources"`
	Locations map[string]map[string]string `json:"locations"`

	fetched time.Time
}

type legacyOverhead struct {
	bytes int64
	class string
}

type legacyBilling struct {
	minimums  map[string]int64
	overheads map[string][]legacyOverhead
}

type legacyPrices struct {
	Service    string
	Region     string
	Dimensions map[string]string
	RatesAsOf  time.Time
	Assumed    bool

	rates map[string]*big.Rat
	rules legacyBilling
}

var legacyCards = sync.OnceValues(func() (map[string]legacyCard, error) {
	cards := map[string]legacyCard{}
	for _, service := range []string{"aws-s3", "gcp-gcs", "azure-blob"} {
		data, err := os.ReadFile("testdata/legacy-28aee4dd/" + service + ".json")
		if err != nil {
			return nil, err
		}
		var card legacyCard
		if err := json.Unmarshal(data, &card); err != nil {
			return nil, err
		}
		card.fetched, err = time.Parse(time.DateOnly, card.Fetched)
		if err != nil {
			return nil, err
		}
		cards[service] = card
	}

	return cards, nil
})

func legacyCardFor(t *testing.T, service string) legacyCard {
	t.Helper()

	cards, err := legacyCards()
	if err != nil {
		t.Fatal(err)
	}

	return cards[service]
}

func (card legacyCard) prices(key, region string, dimensions map[string]string, rules legacyBilling) *legacyPrices {
	classes, ok := card.Locations[key]
	if !ok {
		return nil
	}

	rates := make(map[string]*big.Rat, len(classes))
	for class, price := range classes {
		rate, ok := new(big.Rat).SetString(price)
		if !ok || rate.Sign() < 0 {
			panic("legacy card has an invalid price " + price)
		}
		rates[class] = rate
	}
	if dimensions == nil {
		dimensions = map[string]string{}
	}

	return &legacyPrices{
		Service:    card.Service,
		Region:     region,
		Dimensions: dimensions,
		RatesAsOf:  card.fetched,
		rates:      rates,
		rules:      rules,
	}
}

var legacyS3Billing = legacyBilling{
	minimums: map[string]int64{
		"STANDARD_IA": 128 * 1024,
		"ONEZONE_IA":  128 * 1024,
		"GLACIER_IR":  128 * 1024,
	},
	overheads: map[string][]legacyOverhead{
		"GLACIER":      {{bytes: 32 * 1024}, {bytes: 8 * 1024, class: "STANDARD"}},
		"DEEP_ARCHIVE": {{bytes: 32 * 1024}, {bytes: 8 * 1024, class: "STANDARD"}},
	},
}

func legacyS3(t *testing.T, region, endpoint *string) *legacyPrices {
	if endpoint == nil && region == nil {
		return nil
	}

	card := legacyCardFor(t, "aws-s3")
	if endpoint != nil {
		prices := card.prices("us-east-1", "us-east-1", nil, legacyS3Billing)
		if prices != nil {
			prices.Assumed = true
		}
		return prices
	}

	return card.prices(*region, *region, nil, legacyS3Billing)
}

func legacyGCS(t *testing.T, region, locationType *string, dualRegions []string) *legacyPrices {
	if region == nil || locationType == nil {
		return nil
	}

	card := legacyCardFor(t, "gcp-gcs")
	isRegion := func(location string) bool {
		_, ok := card.Locations["region/"+location]
		return ok
	}
	isPredefined := func(location string) bool {
		_, ok := card.Locations["dual-region/"+location]
		return ok && !isRegion(location)
	}

	location := strings.ToLower(*region)
	dimensions := map[string]string{"location_type": *locationType}
	if *locationType != "dual-region" || len(dualRegions) == 0 {
		if *locationType == "dual-region" && isRegion(location) {
			return nil
		}
		return card.prices(*locationType+"/"+location, location, dimensions, legacyBilling{})
	}
	if len(dualRegions) != 2 {
		return nil
	}

	first := strings.ToLower(dualRegions[0])
	second := strings.ToLower(dualRegions[1])
	if isPredefined(location) || !isRegion(first) || !isRegion(second) {
		return nil
	}
	dimensions["dual_regions"] = first + "," + second
	firstPrices := card.prices("dual-region/"+first, location, dimensions, legacyBilling{})
	secondPrices := card.prices("dual-region/"+second, location, dimensions, legacyBilling{})
	if firstPrices == nil || secondPrices == nil {
		return nil
	}

	rates := make(map[string]*big.Rat, len(firstPrices.rates))
	for class, rate := range firstPrices.rates {
		if other, ok := secondPrices.rates[class]; ok {
			rates[class] = new(big.Rat).Add(rate, other)
		}
	}
	firstPrices.rates = rates

	return firstPrices
}

func legacyAzure(t *testing.T, region, accountKind, redundancy string, hierarchicalNamespace bool) *legacyPrices {
	key := region + "/" + accountKind + "/" + strconv.FormatBool(hierarchicalNamespace) + "/" + redundancy
	dimensions := map[string]string{
		"account_kind":           accountKind,
		"hierarchical_namespace": strconv.FormatBool(hierarchicalNamespace),
		"redundancy":             redundancy,
	}

	return legacyCardFor(t, "azure-blob").prices(key, region, dimensions, legacyBilling{})
}

// legacyLookup is the storage adapter of 28aee4dd (bucketStorageCost) over
// the facts. That adapter priced an Azure Bucket only when its region,
// account kind and redundancy were all known; it always supplied a
// hierarchical namespace, which is here unknown only when nil.
func legacyLookup(t *testing.T, facts BucketFacts) *legacyPrices {
	switch facts.Provider {
	case "s3":
		return legacyS3(t, facts.Region, facts.EndpointURL)
	case "gcs":
		return legacyGCS(t, facts.Region, facts.LocationType, facts.DualRegions)
	case "azblob":
		if facts.Region == nil || facts.AccountKind == nil || facts.Redundancy == nil || facts.HierarchicalNamespace == nil {
			return nil
		}
		return legacyAzure(t, *facts.Region, *facts.AccountKind, *facts.Redundancy, *facts.HierarchicalNamespace)
	}

	return nil
}

// class is Prices.Class of 28aee4dd.
func (prices *legacyPrices) class(class string, objects, bytes, billable int64) Estimate {
	if prices == nil {
		return Unpriced(objects, bytes)
	}
	rate, ok := prices.rates[class]
	if !ok || class == "" {
		return Unpriced(objects, bytes)
	}

	cost := legacyPerGiB(billable, rate)
	for _, extra := range prices.rules.overheads[class] {
		extraRate := rate
		if extra.class != "" {
			extraRate, ok = prices.rates[extra.class]
			if !ok {
				return Unpriced(objects, bytes)
			}
		}
		extraBytes, fits := legacyMultiply(extra.bytes, objects)
		if fits {
			billable, fits = legacyAdd(billable, extraBytes)
		}
		if !fits {
			return Estimate{Overflow: true}
		}
		cost.Add(cost, legacyPerGiB(extraBytes, extraRate))
	}

	return Estimate{MonthlyUSD: cost, BillableBytes: billable, Assumed: prices.Assumed}
}

func legacyMultiply(a, b int64) (int64, bool) {
	if a != 0 && b > math.MaxInt64/a {
		return 0, false
	}

	return a * b, true
}

func legacyAdd(a, b int64) (int64, bool) {
	if b > math.MaxInt64-a {
		return 0, false
	}

	return a + b, true
}

func legacyPerGiB(bytes int64, rate *big.Rat) *big.Rat {
	cost := new(big.Rat).SetFrac64(bytes, 1<<30)

	return cost.Mul(cost, rate)
}
