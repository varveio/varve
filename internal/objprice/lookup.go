// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"strconv"
	"strings"
)

// The services of the embedded cards.
const (
	ServiceS3        = "aws-s3"
	ServiceGCS       = "gcp-gcs"
	ServiceAzureBlob = "azure-blob"
)

// Azure account kinds whose block blobs have access tiers, as Azure Resource
// Manager names them: general-purpose v2 and the legacy Blob Storage account.
const (
	AzureStorageV2   = "StorageV2"
	AzureBlobStorage = "BlobStorage"
)

// The Bucket protocols the embedded cards match.
const (
	providerS3    = "s3"
	providerAzure = "azblob"
)

// assumedRegion is the row of Amazon S3's card that prices a Bucket at an
// S3-compatible endpoint, whose endpoint matches no rate card.
const assumedRegion = "us-east-1"

// BucketFacts are the settings of a Bucket that select its price line. Each
// is as the Bucket records it; nil is unknown.
type BucketFacts struct {
	// Provider is the Bucket's protocol: s3, gcs or azblob.
	Provider    string
	EndpointURL *string

	Region       *string
	LocationType *string
	DualRegions  []string

	AccountKind           *string
	HierarchicalNamespace *bool
	Redundancy            *string
}

// factNames are the facts a card's key may name.
var factNames = []string{"region", "location_type", "account_kind", "hierarchical_namespace", "redundancy"}

// fact returns a key fact's value, or false when it is unknown, empty, or
// would join into another row's key.
func (facts BucketFacts) fact(name string) (string, bool) {
	var value *string
	switch name {
	case "region":
		value = facts.Region
	case "location_type":
		value = facts.LocationType
	case "account_kind":
		value = facts.AccountKind
	case "redundancy":
		value = facts.Redundancy
	case "hierarchical_namespace":
		if facts.HierarchicalNamespace == nil {
			return "", false
		}
		return strconv.FormatBool(*facts.HierarchicalNamespace), true
	}

	if value == nil || *value == "" || strings.Contains(*value, "/") {
		return "", false
	}

	return *value, true
}

// Lookup returns the prices for a Bucket, or nil when no price line applies:
// a provider no card matches, a fact its card's key needs is unknown, or the
// card has no row for the Bucket's facts. The facts are as recorded; none is
// checked with the provider.
//
// An S3 Bucket at an unmatched endpoint uses Amazon S3's us-east-1 list
// regardless of signing region, and its prices are Assumed. So are those of
// an Azure container whose account's namespace is unknown, at the rates of a
// flat one.
func Lookup(facts BucketFacts) (*Prices, error) {
	cards, err := loadCatalog()
	if err != nil {
		return nil, err
	}

	return lookup(cards, facts), nil
}

// Estimated reports whether an embedded card prices Buckets of the
// protocol provider (BucketFacts.Provider). A Bucket of any other protocol
// has no list price to estimate: none is shown, rather than its objects
// as unpriced.
func Estimated(provider string) (bool, error) {
	cards, err := loadCatalog()
	if err != nil {
		return false, err
	}

	for _, matched := range cards {
		if matched.Match.Provider == provider {
			return true, nil
		}
	}

	return false, nil
}

// PriceListNote returns the display phrase for a price line's service and basis.
func PriceListNote(service string, assumed bool) string {
	cards, err := loadCatalog()
	if err != nil {
		return ""
	}
	matched := cards[service]
	if matched == nil {
		return ""
	}
	if assumed {
		return matched.AssumedNote
	}
	return matched.ProviderNote
}

func lookup(cards map[string]*card, facts BucketFacts) *Prices {
	if facts.Provider == providerS3 && facts.EndpointURL != nil {
		host := endpointHost(*facts.EndpointURL)
		for _, matched := range cards {
			for _, pattern := range matched.hosts {
				if matchesHost(pattern, host) {
					return matched.rowPrices(facts)
				}
			}
		}

		amazon := cards[ServiceS3]
		if amazon == nil {
			return nil
		}
		prices := amazon.prices(assumedRegion, assumedRegion, map[string]string{})
		if prices != nil {
			prices.Assumed = true
		}
		return prices
	}

	assumeFlat := facts.Provider == providerAzure && facts.HierarchicalNamespace == nil
	if assumeFlat {
		facts.HierarchicalNamespace = new(false)
	}
	for _, matched := range cards {
		if matched.Match.Provider != facts.Provider || len(matched.hosts) != 0 {
			continue
		}
		if matched.Rule == ruleGCSDualRegion {
			return matched.gcsPrices(facts)
		}
		prices := matched.rowPrices(facts)
		if prices != nil && assumeFlat {
			prices.Assumed = true
		}
		return prices
	}

	return nil
}

// rowPrices returns the prices at the row the card's key selects. The
// region fact names the price line, global when the key has none, and the
// other key facts are its dimensions.
func (matched *card) rowPrices(facts BucketFacts) *Prices {
	values := make([]string, len(matched.Key))
	region := "global"
	dimensions := map[string]string{}
	for i, name := range matched.Key {
		value, ok := facts.fact(name)
		if !ok {
			return nil
		}
		values[i] = value
		if name == "region" {
			region = value
		} else {
			dimensions[name] = value
		}
	}

	key := strings.Join(values, "/")
	if len(values) == 0 {
		key = "global"
	}
	return matched.prices(key, region, dimensions)
}

// prices returns the prices at one row of a card, or nil when the card lacks
// it. region and dimensions name the price line in a response.
func (matched *card) prices(key, region string, dimensions map[string]string) *Prices {
	rates, ok := matched.rows[key]
	if !ok {
		return nil
	}

	return &Prices{
		Service:    matched.Service,
		Region:     region,
		Dimensions: dimensions,
		RatesAsOf:  matched.fetched,
		Assumed:    matched.Assumed,
		rates:      rates,
		minimums:   matched.MinimumBytes,
		overheads:  matched.Overheads,
	}
}

// S3 returns the prices for an S3 Bucket by its region and endpoint (Lookup).
func S3(region, endpoint *string) (*Prices, error) {
	return Lookup(BucketFacts{Provider: providerS3, Region: region, EndpointURL: endpoint})
}

// Azure returns the prices for a container in a storage account by its
// settings (Lookup).
func Azure(region, accountKind, redundancy string, hierarchicalNamespace bool) (*Prices, error) {
	return Lookup(BucketFacts{
		Provider:              providerAzure,
		Region:                &region,
		AccountKind:           &accountKind,
		HierarchicalNamespace: &hierarchicalNamespace,
		Redundancy:            &redundancy,
	})
}

// AzureLocationKey is the Azure card's key for one storage account's
// settings: region, account kind, hierarchical namespace and redundancy,
// joined by slashes, such as eastus/StorageV2/false/LRS.
func AzureLocationKey(region, accountKind, redundancy string, hierarchicalNamespace bool) string {
	return region + "/" + accountKind + "/" + strconv.FormatBool(hierarchicalNamespace) + "/" + redundancy
}
