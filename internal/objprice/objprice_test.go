// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"math/big"
	"os"
	"strings"
	"testing"
)

const (
	kib = 1024
	gib = 1 << 30
)

// embedded returns an embedded card.
func embedded(t *testing.T, service string) *card {
	t.Helper()

	cards, err := loadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cards[service] == nil {
		t.Fatalf("no %s card", service)
	}

	return cards[service]
}

func usEast1(t *testing.T) *Prices {
	t.Helper()

	region := "us-east-1"
	prices, err := S3(&region, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prices == nil {
		t.Fatal("no prices for us-east-1")
	}

	return prices
}

// usd formats an estimate's amount, or "null".
func usd(estimate Estimate) string {
	if estimate.MonthlyUSD == nil {
		return "null"
	}

	return FormatUSD(estimate.MonthlyUSD)
}

func TestEmbeddedCardCoversTheMainRegions(t *testing.T) {
	card := embedded(t, ServiceS3)
	for _, region := range []string{"us-east-1", "us-west-2", "eu-west-1", "ap-southeast-2"} {
		for _, class := range []string{"STANDARD", "STANDARD_IA", "GLACIER", "DEEP_ARCHIVE", "INTELLIGENT_TIERING"} {
			price, ok := card.Locations[region][class]
			if !ok {
				t.Fatalf("%s has no %s price", region, class)
			}
			if _, ok := new(big.Rat).SetString(price); !ok {
				t.Fatalf("%s %s price %q is not a decimal", region, class, price)
			}
		}
	}
}

// TestNoticeNamesEachCardsFetchDate holds the price data notice in NOTICE to
// the embedded cards: each provider's line ends with its card's fetch date.
func TestNoticeNamesEachCardsFetchDate(t *testing.T) {
	notice, err := os.ReadFile("../../NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(notice), "\n")

	for provider, service := range map[string]string{
		"Amazon S3":            ServiceS3,
		"Google Cloud Storage": ServiceGCS,
		"Azure Blob Storage":   ServiceAzureBlob,
	} {
		parsed := embedded(t, service)

		var line string
		for _, candidate := range lines {
			if strings.HasPrefix(candidate, "  "+provider+": ") {
				line = candidate
			}
		}
		if want := ", fetched " + parsed.Fetched; !strings.HasSuffix(line, want) {
			t.Errorf("NOTICE line for %s is %q, want it to end %q", provider, line, want)
		}
	}
}

func TestStandardPricesBillableGiB(t *testing.T) {
	estimate := usEast1(t).Class("STANDARD", 2, gib, gib)

	if got := usd(estimate); got != "0.023000" {
		t.Fatalf("1 GiB of STANDARD in us-east-1 = %s, want 0.023000", got)
	}
	if estimate.BillableBytes != gib || estimate.UnpricedObjects != 0 {
		t.Fatalf("estimate = %+v", estimate)
	}
}

func TestArchiveAddsPerObjectOverhead(t *testing.T) {
	prices := usEast1(t)

	// A million 1 KiB objects: 1 KiB + 32 KiB at the Glacier rate and 8 KiB at
	// the STANDARD rate each.
	objects := int64(1_000_000)
	estimate := prices.Class("GLACIER", objects, objects*kib, objects*kib)

	want := new(big.Rat).Mul(new(big.Rat).SetFrac64(objects*33*kib, gib), prices.rates["GLACIER"])
	want.Add(want, new(big.Rat).Mul(new(big.Rat).SetFrac64(objects*8*kib, gib), prices.rates["STANDARD"]))
	if estimate.MonthlyUSD.Cmp(want) != 0 {
		t.Fatalf("Glacier = %s, want %s", usd(estimate), FormatUSD(want))
	}
	if estimate.BillableBytes != objects*41*kib {
		t.Fatalf("billable = %d, want %d", estimate.BillableBytes, objects*41*kib)
	}
}

func TestMinimumClassesBillTheirBillableBytes(t *testing.T) {
	prices := usEast1(t)
	if prices.ClassMinimums()["STANDARD_IA"] != 128*kib {
		t.Fatalf("minimums = %v", prices.ClassMinimums())
	}

	// The usage report counts each small object as 128 KiB; the price follows it.
	estimate := prices.Class("STANDARD_IA", 8192, 8192, 8192*128*kib)
	if got := usd(estimate); got != "0.012500" {
		t.Fatalf("8192 small IA objects = %s, want 0.012500 (1 GiB billed)", got)
	}
}

func TestUnknownAndMissingClassesAreUnpriced(t *testing.T) {
	prices := usEast1(t)

	for _, class := range []string{"", "OUTPOSTS", "SNOW", "NOT_A_CLASS"} {
		estimate := prices.Class(class, 3, 100, 100)
		if estimate.MonthlyUSD != nil || estimate.UnpricedObjects != 3 || estimate.UnpricedBytes != 100 || estimate.BillableBytes != 0 {
			t.Fatalf("class %q estimate = %+v, want unpriced", class, estimate)
		}
	}
}

// TestS3CompatibleEndpointIsAssumedAtUSEast1 prices a Bucket at an endpoint
// of its own at Amazon S3's list for us-east-1, whatever its region, and
// marks every amount at it as assumed, in a sum as well.
func TestS3CompatibleEndpointIsAssumedAtUSEast1(t *testing.T) {
	endpoint := "https://minio.example"
	region := "sa-east-1"
	amazon := usEast1(t)

	for name, region := range map[string]*string{"a region": &region, "no region": nil} {
		prices, err := S3(region, &endpoint)
		if err != nil || prices == nil {
			t.Fatalf("%s: prices = %+v, %v, want the assumed line", name, prices, err)
		}
		if prices.Service != ServiceS3 || prices.Region != "us-east-1" || !prices.Assumed {
			t.Fatalf("%s: prices = %s %s assumed %t, want aws-s3 us-east-1 assumed", name, prices.Service, prices.Region, prices.Assumed)
		}

		estimate := prices.Class("STANDARD", 1, 1<<30, 1<<30)
		want := amazon.Class("STANDARD", 1, 1<<30, 1<<30)
		if estimate.MonthlyUSD == nil || estimate.MonthlyUSD.Cmp(want.MonthlyUSD) != 0 || !estimate.Assumed {
			t.Fatalf("%s: STANDARD = %+v, want %v assumed", name, estimate, want.MonthlyUSD)
		}
		if unpriced := prices.Class("ARCHIVE", 1, 10, 10); unpriced.MonthlyUSD != nil || unpriced.Assumed {
			t.Fatalf("%s: ARCHIVE = %+v, want unpriced and not assumed", name, unpriced)
		}
		if sum := want.Plus(estimate); !sum.Assumed {
			t.Fatalf("%s: a sum with an assumed part = %+v, want assumed", name, sum)
		}
	}

	if amazon.Assumed || amazon.Class("STANDARD", 1, 10, 10).Assumed {
		t.Fatal("Amazon's own line is assumed")
	}
}

func TestNoPriceLineMeansNoPrices(t *testing.T) {
	unknown := "mars-north-1"

	for name, prices := range map[string]func() (*Prices, error){
		"no region":      func() (*Prices, error) { return S3(nil, nil) },
		"unknown region": func() (*Prices, error) { return S3(&unknown, nil) },
	} {
		got, err := prices()
		if err != nil || got != nil {
			t.Fatalf("%s: prices = %+v, %v, want none", name, got, err)
		}
	}

	var none *Prices
	if estimate := none.Class("STANDARD", 1, 10, 10); estimate.MonthlyUSD != nil || estimate.UnpricedObjects != 1 {
		t.Fatalf("estimate without prices = %+v", estimate)
	}
}

func TestPlusKeepsAPartialSumPriced(t *testing.T) {
	prices := usEast1(t)
	sum := prices.Class("STANDARD", 1, gib, gib).Plus(prices.Class("", 2, 5, 5))

	if usd(sum) != "0.023000" || sum.UnpricedObjects != 2 || sum.UnpricedBytes != 5 || sum.BillableBytes != gib {
		t.Fatalf("sum = %+v", sum)
	}
	if got := Unpriced(1, 1).Plus(Unpriced(2, 2)); got.MonthlyUSD != nil {
		t.Fatalf("unpriced sum = %+v, want no amount", got)
	}
}

func TestEstimateOverflowIsReportedNotWrapped(t *testing.T) {
	prices := usEast1(t)
	const most = int64(^uint64(0) >> 1)

	// Each GLACIER object adds 40 KiB, which past this many objects exceeds
	// int64.
	if estimate := prices.Class("GLACIER", most/kib, 1, 1); !estimate.Overflow || estimate.MonthlyUSD != nil {
		t.Fatalf("overhead past int64 = %+v, want an overflow", estimate)
	}
	if sum := prices.Class("STANDARD", 1, most, most).Plus(prices.Class("STANDARD", 1, 1, 1)); !sum.Overflow {
		t.Fatalf("billable bytes past int64 = %+v, want an overflow", sum)
	}
	if sum := Unpriced(most, 0).Plus(Unpriced(1, 0)); !sum.Overflow {
		t.Fatalf("unpriced objects past int64 = %+v, want an overflow", sum)
	}
	if sum := (Estimate{Overflow: true}).Plus(Zero()); !sum.Overflow {
		t.Fatalf("sum with an overflow = %+v, want an overflow", sum)
	}
	if sum := prices.Class("STANDARD", 1, most-1, most-1).Plus(prices.Class("STANDARD", 1, 1, 1)); sum.Overflow || sum.BillableBytes != most {
		t.Fatalf("billable bytes at int64's limit = %+v, want no overflow", sum)
	}
}

func TestFormatUSDRoundsOnceToSixPlaces(t *testing.T) {
	for _, test := range []struct {
		amount *big.Rat
		want   string
	}{
		{big.NewRat(1, 3), "0.333333"},
		{big.NewRat(5, 10_000_000), "0.000001"},
		{big.NewRat(4, 10_000_000), "0.000000"},
		{big.NewRat(41237, 100), "412.370000"},
	} {
		if got := FormatUSD(test.amount); got != test.want {
			t.Fatalf("FormatUSD(%s) = %s, want %s", test.amount, got, test.want)
		}
	}
}
