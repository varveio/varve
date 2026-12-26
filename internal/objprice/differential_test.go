// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestConvertedCardsKeepEveryPrice compares each converted card with the
// card it was converted from (legacy_test.go), price by price in both
// directions, with its date, unit and sources.
func TestConvertedCardsKeepEveryPrice(t *testing.T) {
	for service, want := range map[string][2]int{
		ServiceS3:        {36, 307},
		ServiceGCS:       {82, 382},
		ServiceAzureBlob: {725, 2598},
	} {
		legacy := legacyCardFor(t, service)
		converted := embedded(t, service)
		if converted.Fetched != legacy.Fetched || converted.Unit != legacy.Unit || !slices.Equal(converted.Sources, legacy.Sources) {
			t.Errorf("%s: fetched %s %s %v, want %s %s %v", service, converted.Fetched, converted.Unit, converted.Sources, legacy.Fetched, legacy.Unit, legacy.Sources)
		}

		rows, cells := comparePrices(t, service+" legacy→converted", legacy.Locations, converted.Locations)
		backRows, backCells := comparePrices(t, service+" converted→legacy", converted.Locations, legacy.Locations)
		if rows != want[0] || cells != want[1] || backRows != want[0] || backCells != want[1] {
			t.Errorf("%s: compared %d/%d and %d/%d rows/cells, want %d/%d", service, rows, cells, backRows, backCells, want[0], want[1])
		}
		t.Logf("%s: %d rows, %d cells, both directions", service, rows, cells)
	}
}

// comparePrices reports each price of from that to lacks or writes otherwise.
func comparePrices(t *testing.T, name string, from, to map[string]map[string]string) (rows, cells int) {
	t.Helper()

	for key, classes := range from {
		rows++
		for class, price := range classes {
			cells++
			if other, ok := to[key][class]; !ok || other != price {
				t.Errorf("%s: %s %s is %q, want %q", name, key, class, other, price)
			}
		}
	}

	return rows, cells
}

// TestLookupMatchesLegacySelectors compares Lookup with the selectors of
// 28aee4dd (legacy_test.go) on every row of each card and on the settings
// around them, line by line and estimate by estimate.
func TestLookupMatchesLegacySelectors(t *testing.T) {
	var cases []BucketFacts
	cases = append(cases, s3Cases(t)...)
	cases = append(cases, gcsCases(t)...)
	cases = append(cases, azureCases(t)...)
	for _, provider := range []string{"", "ftp", "S3", "azure"} {
		cases = append(cases, BucketFacts{Provider: provider, Region: new("us-east-1"), LocationType: new("region"), AccountKind: new("StorageV2"), Redundancy: new("LRS"), HierarchicalNamespace: new(false)})
	}

	priced, estimates := 0, 0
	for _, facts := range cases {
		legacy := legacyLookup(t, facts)
		got, err := Lookup(facts)
		if err != nil {
			t.Fatalf("%s: %v", describe(facts), err)
		}
		if !sameLine(t, describe(facts), legacy, got) || got == nil {
			continue
		}
		priced++
		estimates += sameEstimates(t, describe(facts), legacy, got)
	}

	t.Logf("%d settings compared, %d priced, %d estimates", len(cases), priced, estimates)
}

func s3Cases(t *testing.T) []BucketFacts {
	var cases []BucketFacts
	for region := range legacyCardFor(t, ServiceS3).Locations {
		cases = append(cases, BucketFacts{Provider: "s3", Region: new(region)})
	}

	for _, region := range []*string{nil, new(""), new("US-EAST-1"), new("mars-north-1"), new("us-east-1/x")} {
		cases = append(cases, BucketFacts{Provider: "s3", Region: region})
	}

	// A custom host, with and without a signing region, and one that names AWS.
	for _, endpoint := range []string{"https://minio.example", "", "https://s3.us-west-2.amazonaws.com"} {
		for _, region := range []*string{nil, new("sa-east-1"), new("us-west-2"), new("mars-north-1")} {
			cases = append(cases, BucketFacts{Provider: "s3", EndpointURL: new(endpoint), Region: region})
		}
	}

	return cases
}

func gcsCases(t *testing.T) []BucketFacts {
	gcs := func(locationType, location *string, pair ...string) BucketFacts {
		return BucketFacts{Provider: "gcs", LocationType: locationType, Region: location, DualRegions: pair}
	}

	var cases []BucketFacts
	names := map[string]bool{}
	for key := range legacyCardFor(t, ServiceGCS).Locations {
		locationType, location, _ := strings.Cut(key, "/")
		names[location] = true
		cases = append(cases,
			gcs(new(locationType), new(location)),
			gcs(new(locationType), new(strings.ToUpper(location))),
			gcs(new(GCSLocationDualRegion), new(location)),
		)
	}

	// Every ordered pair of every location the card names, eligible or
	// not, reversed and repeated: a configurable dual-region in us, eu and
	// asia, and on a predefined dual-region, which names no pair.
	sorted := slices.Sorted(maps.Keys(names))
	for _, first := range sorted {
		for _, second := range sorted {
			cases = append(cases, gcs(new(GCSLocationDualRegion), new("us"), first, second))
		}
	}
	for _, location := range []string{"EU", "asia", "", "nam4", "eur4", "us-central1"} {
		cases = append(cases,
			gcs(new(GCSLocationDualRegion), new(location), "us-central1", "us-east1"),
			gcs(new(GCSLocationDualRegion), new(location), "asia-east1", "asia-south1"),
			gcs(new(GCSLocationDualRegion), new(location), "europe-west1", "europe-west2"),
		)
	}

	return append(cases,
		gcs(nil, new("us")),
		gcs(new(GCSLocationRegion), nil),
		gcs(nil, nil, "us-central1", "us-east1"),
		gcs(new(GCSLocationDualRegion), nil, "us-central1", "us-east1"),
		gcs(new(GCSLocationDualRegion), new("us"), "US-CENTRAL1", "Us-East1"),
		gcs(new(GCSLocationDualRegion), new("us"), "us-central1"),
		gcs(new(GCSLocationDualRegion), new("us"), "us-central1", "us-east1", "us-east4"),
		gcs(new(GCSLocationMultiRegion), new("us"), "us-central1", "us-east1"),
		gcs(new("DUAL-REGION"), new("nam4")),
		gcs(new(""), new("us")),
		gcs(new(GCSLocationRegion), new("")),
		gcs(new(GCSLocationRegion), new("us-central1/x")),
	)
}

// azureCases leaves out an unknown namespace, which has no line in the
// legacy selectors and is assumed flat now (TestAzureNamespaceSelectsTheRates).
func azureCases(t *testing.T) []BucketFacts {
	azure := func(region, kind *string, namespace *bool, redundancy *string) BucketFacts {
		return BucketFacts{Provider: "azblob", Region: region, AccountKind: kind, HierarchicalNamespace: namespace, Redundancy: redundancy}
	}

	var cases []BucketFacts
	for key := range legacyCardFor(t, ServiceAzureBlob).Locations {
		parts := strings.Split(key, "/")
		namespace := parts[2] == "true"
		cases = append(cases,
			azure(new(parts[0]), new(parts[1]), new(namespace), new(parts[3])),
			azure(new(parts[0]), new(parts[1]), new(!namespace), new(parts[3])),
			azure(new(strings.ToUpper(parts[0])), new(parts[1]), new(namespace), new(parts[3])),
		)
	}

	return append(cases,
		azure(nil, new("StorageV2"), new(false), new("LRS")),
		azure(new("eastus"), nil, new(false), new("LRS")),
		azure(new("eastus"), new("StorageV2"), new(false), nil),
		azure(new("eastus"), new("BlockBlobStorage"), new(false), new("LRS")),
		azure(new("eastus"), new("StorageV2"), new(false), new("Standard_LRS")),
		azure(new(""), new("StorageV2"), new(false), new("LRS")),
		azure(new("eastus/StorageV2"), new("false"), new(false), new("LRS")),
	)
}

func describe(facts BucketFacts) string {
	text := func(value *string) string {
		if value == nil {
			return "nil"
		}
		return strconv.Quote(*value)
	}

	namespace := "nil"
	if facts.HierarchicalNamespace != nil {
		namespace = strconv.FormatBool(*facts.HierarchicalNamespace)
	}

	return fmt.Sprintf("%s endpoint=%s region=%s type=%s pair=%q kind=%s hns=%s redundancy=%s",
		facts.Provider, text(facts.EndpointURL), text(facts.Region), text(facts.LocationType), facts.DualRegions,
		text(facts.AccountKind), namespace, text(facts.Redundancy))
}

// sameLine reports whether Lookup chose the legacy price line: its
// presence, name, date, basis, exact rates and minimums.
func sameLine(t *testing.T, name string, legacy *legacyPrices, got *Prices) bool {
	t.Helper()

	if (legacy == nil) != (got == nil) {
		t.Errorf("%s: priced %t, want %t", name, got != nil, legacy != nil)
		return false
	}
	if got == nil {
		return true
	}

	same := true
	if got.Service != legacy.Service || got.Region != legacy.Region || !got.RatesAsOf.Equal(legacy.RatesAsOf) || got.Assumed != legacy.Assumed {
		t.Errorf("%s: line %s %s %s assumed %t, want %s %s %s assumed %t", name,
			got.Service, got.Region, got.RatesAsOf, got.Assumed, legacy.Service, legacy.Region, legacy.RatesAsOf, legacy.Assumed)
		same = false
	}
	if got.Dimensions == nil || !maps.Equal(got.Dimensions, legacy.Dimensions) {
		t.Errorf("%s: dimensions %v, want %v", name, got.Dimensions, legacy.Dimensions)
		same = false
	}
	if minimums := got.ClassMinimums(); (minimums == nil) != (legacy.rules.minimums == nil) || !maps.Equal(minimums, legacy.rules.minimums) {
		t.Errorf("%s: minimums %v, want %v", name, minimums, legacy.rules.minimums)
		same = false
	}
	for _, class := range slices.Sorted(maps.Keys(legacy.rates)) {
		if rate, ok := got.rates[class]; !ok || rate.Cmp(legacy.rates[class]) != 0 {
			t.Errorf("%s: %s rate %v, want %v", name, class, rate, legacy.rates[class])
			same = false
		}
	}
	for class := range got.rates {
		if _, ok := legacy.rates[class]; !ok {
			t.Errorf("%s: %s has a rate, want none", name, class)
			same = false
		}
	}

	return same
}

// sameEstimates compares the estimates of each class of a line, of an
// unknown and an empty class, at the sizes around each class's minimum and
// overhead, and returns how many it compared.
func sameEstimates(t *testing.T, name string, legacy *legacyPrices, got *Prices) int {
	t.Helper()

	const most = math.MaxInt64
	classes := append(slices.Sorted(maps.Keys(legacy.rates)), "", "NOT_A_CLASS")
	compared := 0
	for _, class := range classes {
		least := legacy.rules.minimums[class]
		sizes := [][2]int64{
			{0, 0},
			{1, 1},
			{1, gib},
			{3, 3 * gib},
			{1_000_000, 1_000_000 * kib},
			{most / kib, most / kib},
			{1, most},
		}
		if least > 0 {
			sizes = append(sizes, [2]int64{1, least - 1}, [2]int64{1, least}, [2]int64{1, least + 1})
		}
		for _, size := range sizes {
			objects, bytes := size[0], size[1]
			billable := max(bytes, objects*least)
			if objects != 0 && least > most/objects {
				billable = bytes
			}
			want := legacy.class(class, objects, bytes, billable)
			estimate := got.Class(class, objects, bytes, billable)
			compared++

			sameAmount := (want.MonthlyUSD == nil) == (estimate.MonthlyUSD == nil) &&
				(want.MonthlyUSD == nil || want.MonthlyUSD.Cmp(estimate.MonthlyUSD) == 0)
			if !sameAmount || usd(estimate) != usd(want) ||
				estimate.BillableBytes != want.BillableBytes ||
				estimate.UnpricedObjects != want.UnpricedObjects ||
				estimate.UnpricedBytes != want.UnpricedBytes ||
				estimate.Assumed != want.Assumed ||
				estimate.Overflow != want.Overflow {
				t.Errorf("%s: %q of %d objects, %d bytes (%d billable) = %+v (%s), want %+v (%s)",
					name, class, objects, bytes, billable, estimate, usd(estimate), want, usd(want))
			}
		}
	}

	return compared
}
