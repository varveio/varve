// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command s3gen writes objprice's Amazon S3 rate card from the AWS Price List
// bulk files: the first-tier USD storage price of each storage class in each
// region. It is run by hand, with go generate in internal/objprice, and its
// output is committed.
//
// It fails rather than guess. A price line is taken only on an exact usage
// type, after the region prefix, and no operation, so neither
// Tables-TimedStorage-ByteHrs nor an Intelligent-Tiering overhead line is read
// as STANDARD. Each line must have exactly one first band in GB-Mo, which AWS
// bills as 2^30 bytes, so prices are USD per GiB-month as written. A region
// priced in another currency, such as the China regions in CNY, is left out,
// and so is one missing a price for a class every region has (requiredClasses).
// A class priced twice, in one offer or across offers, stops the run.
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
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/objprice"
)

const priceListHost = "https://pricing.us-east-1.amazonaws.com"

// offers are the price lists that hold S3 storage prices. Deep Archive has
// its own offer.
var offers = []string{"AmazonS3", "AmazonS3GlacierDeepArchive"}

// usageTypes maps a storage usage type, without its region prefix, to the
// storage class an object listing reports. Intelligent-Tiering is priced at
// its Frequent Access tier, since a listing does not report the access tier.
var usageTypes = map[string]string{
	"TimedStorage-ByteHrs":        "STANDARD",
	"TimedStorage-SIA-ByteHrs":    "STANDARD_IA",
	"TimedStorage-ZIA-ByteHrs":    "ONEZONE_IA",
	"TimedStorage-GIR-ByteHrs":    "GLACIER_IR",
	"TimedStorage-GlacierByteHrs": "GLACIER",
	"TimedStorage-GDA-ByteHrs":    "DEEP_ARCHIVE",
	"TimedStorage-INT-FA-ByteHrs": "INTELLIGENT_TIERING",
	"TimedStorage-RRS-ByteHrs":    "REDUCED_REDUNDANCY",
	"TimedStorage-XZ-ByteHrs":     "EXPRESS_ONEZONE",
}

// requiredClasses must have a price in every region the card keeps; a region
// missing one is left out rather than leaving that class unpriced there.
var requiredClasses = []string{"STANDARD", "STANDARD_IA", "ONEZONE_IA", "GLACIER_IR", "GLACIER", "DEEP_ARCHIVE", "INTELLIGENT_TIERING"}

// regionPrefix is the usage type prefix of a region other than us-east-1,
// such as USW2- or EUC1-.
var regionPrefix = regexp.MustCompile(`^[A-Z]{2,4}[0-9]*-`)

// decimalPrice is a non-negative price as the price list writes it.
var decimalPrice = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func main() {
	output := flag.String("o", "", "the rate card file to write")
	flag.Parse()
	if *output == "" {
		fmt.Fprintln(os.Stderr, "usage: s3gen -o FILE")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	card, err := build(ctx, time.Now().UTC())
	if err == nil {
		err = objprice.WriteCard(*output, card)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "s3gen:", err)
		os.Exit(1)
	}
}

// regionIndex is an offer's list of per-region price files.
type regionIndex struct {
	PublicationDate string `json:"publicationDate"`
	Regions         map[string]struct {
		CurrentVersionURL string `json:"currentVersionUrl"`
	} `json:"regions"`
}

// offerFile is the part of one region's price file the card needs.
type offerFile struct {
	Products map[string]struct {
		Attributes struct {
			UsageType  string `json:"usagetype"`
			Operation  string `json:"operation"`
			RegionCode string `json:"regionCode"`
		} `json:"attributes"`
	} `json:"products"`
	Terms struct {
		OnDemand map[string]map[string]offerTerm `json:"OnDemand"`
	} `json:"terms"`
}

type offerTerm struct {
	PriceDimensions map[string]struct {
		BeginRange   string            `json:"beginRange"`
		Unit         string            `json:"unit"`
		PricePerUnit map[string]string `json:"pricePerUnit"`
	} `json:"priceDimensions"`
}

func build(ctx context.Context, now time.Time) (objprice.Card, error) {
	// The card's definition is the embedded one's; only its date, sources
	// and prices are read from the price list.
	card, err := objprice.EmbeddedCard(objprice.ServiceS3)
	if err != nil {
		return objprice.Card{}, err
	}

	card.Fetched = now.Format(time.DateOnly)
	card.Sources = nil
	card.Locations = map[string]map[string]string{}

	skipped := map[string]string{}

	for _, offer := range offers {
		indexURL := fmt.Sprintf("%s/offers/v1.0/aws/%s/current/region_index.json", priceListHost, offer)
		var index regionIndex
		if err := fetch(ctx, indexURL, &index); err != nil {
			return objprice.Card{}, err
		}
		card.Sources = append(card.Sources, objprice.Source{URL: indexURL, Published: index.PublicationDate})

		for _, region := range slices.Sorted(maps.Keys(index.Regions)) {
			var file offerFile
			if err := fetch(ctx, priceListHost+index.Regions[region].CurrentVersionURL, &file); err != nil {
				return objprice.Card{}, err
			}
			prices, err := storagePrices(file, region)
			var currency *otherCurrencyError
			if errors.As(err, &currency) {
				skipped[region] = err.Error()
				continue
			}
			if err != nil {
				return objprice.Card{}, fmt.Errorf("%s %s: %w", offer, region, err)
			}
			if len(prices) == 0 {
				continue
			}
			if card.Locations[region] == nil {
				card.Locations[region] = map[string]string{}
			}
			for class, price := range prices {
				if existing, ok := card.Locations[region][class]; ok && existing != price {
					return objprice.Card{}, fmt.Errorf("%s %s: %s has two prices, %s and %s", offer, region, class, existing, price)
				}
				card.Locations[region][class] = price
			}
		}
	}

	for region, prices := range card.Locations {
		for _, class := range requiredClasses {
			if _, ok := prices[class]; !ok {
				delete(card.Locations, region)
				skipped[region] = "no " + class + " price"
				break
			}
		}
	}
	for _, region := range slices.Sorted(maps.Keys(skipped)) {
		fmt.Fprintf(os.Stderr, "s3gen: left out %s: %s\n", region, skipped[region])
	}
	if len(card.Locations) == 0 {
		return objprice.Card{}, errors.New("no region has prices")
	}

	return card, nil
}

type otherCurrencyError struct {
	usageType string
}

func (err *otherCurrencyError) Error() string {
	return fmt.Sprintf("%s is not priced in USD", err.usageType)
}

// storagePrices reads the first-band USD price of each storage class in one
// region's file. Two lines for one class must agree.
func storagePrices(file offerFile, region string) (map[string]string, error) {
	prices := map[string]string{}
	for sku, product := range file.Products {
		usageType := regionPrefix.ReplaceAllString(product.Attributes.UsageType, "")
		class, ok := usageTypes[usageType]
		// A line with an operation is a charge under the same usage type,
		// such as Intelligent-Tiering's per-object overhead, not storage.
		if !ok || product.Attributes.Operation != "" || product.Attributes.RegionCode != region {
			continue
		}

		price, err := firstBand(file.Terms.OnDemand[sku], usageType)
		if err != nil {
			return nil, err
		}
		if existing, ok := prices[class]; ok && existing != price {
			return nil, fmt.Errorf("%s has two prices, %s and %s", class, existing, price)
		}
		prices[class] = price
	}

	return prices, nil
}

func firstBand(terms map[string]offerTerm, usageType string) (string, error) {
	var found []string
	for _, term := range terms {
		for _, dimension := range term.PriceDimensions {
			if dimension.BeginRange != "0" {
				continue
			}
			if dimension.Unit != "GB-Mo" {
				return "", fmt.Errorf("%s is priced per %q, not GB-Mo", usageType, dimension.Unit)
			}
			price, ok := dimension.PricePerUnit["USD"]
			if !ok {
				return "", &otherCurrencyError{usageType: usageType}
			}
			if !decimalPrice.MatchString(price) {
				return "", fmt.Errorf("%s has a malformed price %q", usageType, price)
			}
			found = append(found, trimZeros(price))
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%s has %d first bands, want 1", usageType, len(found))
	}

	return found[0], nil
}

// trimZeros writes 0.0230000000 as 0.023.
func trimZeros(price string) string {
	if !strings.Contains(price, ".") {
		return price
	}
	price = strings.TrimRight(price, "0")

	return strings.TrimSuffix(price, ".")
}

func fetch(ctx context.Context, url string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
		return fmt.Errorf("GET %s: %s", url, response.Status)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		return fmt.Errorf("GET %s: %w", url, err)
	}

	return nil
}
