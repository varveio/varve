// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"math/big"
	"strings"
)

// The GCS location types, which with a location name a GCS price line.
const (
	GCSLocationRegion      = "region"
	GCSLocationDualRegion  = "dual-region"
	GCSLocationMultiRegion = "multi-region"
)

// gcsPrices returns the prices for a GCS Bucket at a location of a location
// type, or nil when no price line applies: no location, no location type, or
// one the card lacks. A configurable dual-region, which names its two regions,
// bills each of them at that region's dual-region price, so its price is
// their sum; a predefined dual-region such as nam4 has a price of its own.
// The location and its regions are read in lowercase.
func (gcs *card) gcsPrices(facts BucketFacts) *Prices {
	if facts.Region == nil || facts.LocationType == nil {
		return nil
	}

	location := strings.ToLower(*facts.Region)
	if *facts.LocationType != GCSLocationDualRegion || len(facts.DualRegions) == 0 {
		// A region's dual-region share is a component, not a dual-region's
		// price; only a predefined dual-region, which names no region, has one.
		if *facts.LocationType == GCSLocationDualRegion && gcs.isRegion(location) {
			return nil
		}
		facts.Region = &location
		return gcs.rowPrices(facts)
	}
	if len(facts.DualRegions) != 2 {
		return nil
	}

	first := strings.ToLower(facts.DualRegions[0])
	second := strings.ToLower(facts.DualRegions[1])
	// A configurable dual-region's two members are regions; a predefined
	// dual-region such as nam4 has its own price and names no pair.
	if gcs.isPredefinedDualRegion(location) || !gcs.isRegion(first) || !gcs.isRegion(second) {
		return nil
	}

	dimensions := map[string]string{
		"location_type": *facts.LocationType,
		"dual_regions":  first + "," + second,
	}
	prices := gcs.prices(GCSLocationDualRegion+"/"+first, location, dimensions)
	secondRates, ok := gcs.rows[GCSLocationDualRegion+"/"+second]
	if prices == nil || !ok {
		return nil
	}

	// Each class both shares have costs the sum of their rates.
	rates := make(map[string]*big.Rat, len(prices.rates))
	for class, rate := range prices.rates {
		if other, ok := secondRates[class]; ok {
			rates[class] = new(big.Rat).Add(rate, other)
		}
	}
	prices.rates = rates

	return prices
}

// GCSPredefinedDualRegion reports whether location is a predefined GCS
// dual-region such as nam4, which has a price of its own and names no pair of
// regions. It reads the embedded card and is false if the card cannot be read.
func GCSPredefinedDualRegion(location string) bool {
	cards, err := loadCatalog()
	if err != nil || cards[ServiceGCS] == nil {
		return false
	}

	return cards[ServiceGCS].isPredefinedDualRegion(strings.ToLower(location))
}

// isPredefinedDualRegion reports whether the card prices location as a
// dual-region of its own rather than as a region's share of one.
func (gcs *card) isPredefinedDualRegion(location string) bool {
	_, ok := gcs.rows[GCSLocationDualRegion+"/"+location]

	return ok && !gcs.isRegion(location)
}

// isRegion reports whether the card prices location as a region.
func (gcs *card) isRegion(location string) bool {
	_, ok := gcs.rows[GCSLocationRegion+"/"+location]

	return ok
}
