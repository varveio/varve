// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:generate go run ./s3gen -o rates/aws-s3.json
//go:generate go run ./gcsgen -o rates/gcp-gcs.json
//go:generate go run ./azuregen -o rates/azure-blob.json

//go:embed rates/*.json
var embeddedCards embed.FS

// Card is one service's rate card, version 1: which Buckets it prices, the
// facts that name a row of its prices, its per-object billing rules, and the
// first-tier price of each storage class at each row, as decimal strings in
// its unit. A row's key is the Bucket's values of Key joined by slashes.
type Card struct {
	Version int    `json:"version"`
	Service string `json:"service"`
	Match   Match  `json:"match"`

	// Key names the Bucket facts, in order, whose values select a row:
	// region, location_type, account_kind, hierarchical_namespace and
	// redundancy. An empty key on an endpoint card selects its global row.
	Key []string `json:"key"`

	// Rule names an exception to selecting a row by Key: gcs-dual-region.
	Rule string `json:"rule,omitempty"`

	// MinimumBytes is the least bytes the service bills for one object of
	// a class.
	MinimumBytes map[string]int64 `json:"minimum_bytes,omitempty"`

	// Overheads are the bytes the service adds to each object of a class.
	Overheads map[string][]Overhead `json:"overheads,omitempty"`

	// Assumed marks prices that use a tariff assumption documented in Sources.
	Assumed bool `json:"assumed,omitempty"`

	// The optional phrases identify the list used for each price basis.
	ProviderNote string `json:"provider_note,omitempty"`
	AssumedNote  string `json:"assumed_note,omitempty"`

	Unit      string                       `json:"unit"`
	Fetched   string                       `json:"fetched"`
	Sources   []Source                     `json:"sources"`
	Locations map[string]map[string]string `json:"locations"`
}

// Match names the Bucket protocol and, for an endpoint card, its host patterns.
type Match struct {
	Provider string   `json:"provider"`
	Hosts    []string `json:"hosts,omitempty"`
}

// Overhead is bytes added to each object of a class, billed at the rate of
// Class or, when it is empty, at the object's own.
type Overhead struct {
	Bytes int64  `json:"bytes"`
	Class string `json:"class,omitempty"`
}

// Source is one price list a card was read from.
type Source struct {
	URL         string `json:"url"`
	Published   string `json:"published"`
	Attribution string `json:"attribution,omitempty"`
	LicenseURL  string `json:"license_url,omitempty"`
}

// WriteCard writes the rate card as indented JSON with a trailing newline.
func WriteCard(path string, card Card) error {
	data, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// EmbeddedCard returns the definition of an embedded card, for a generator
// to replace its date, sources and prices.
func EmbeddedCard(service string) (Card, error) {
	cards, err := loadCatalog()
	if err != nil {
		return Card{}, err
	}

	parsed, ok := cards[service]
	if !ok {
		return Card{}, fmt.Errorf("no embedded %s rate card", service)
	}

	return parsed.Card, nil
}

// ruleGCSDualRegion prices a GCS configurable dual-region as the sum of its
// two regions' shares (gcs_dual.go).
const ruleGCSDualRegion = "gcs-dual-region"

// unitBytes is the bytes in the priced unit of each card unit.
var unitBytes = map[string]int64{
	"USD per GiB-month": 1 << 30,
	"USD per GB-month":  1_000_000_000,
	"USD per TB-month":  1_000_000_000_000,
}

// decimalPrice is a nonnegative decimal, as a card writes a price.
var decimalPrice = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// card is a validated card with its prices read: each row's rates in USD
// per GiB-month. Nothing changes it after loading.
type card struct {
	Card
	fetched time.Time
	rows    map[string]map[string]*big.Rat
	hosts   []string
}

// loadCatalog reads every embedded card once, by service.
var loadCatalog = sync.OnceValues(func() (map[string]*card, error) {
	return readCatalog(embeddedCards, "rates")
})

func readCatalog(files fs.FS, dir string) (map[string]*card, error) {
	names, err := fs.Glob(files, dir+"/*.json")
	if err != nil {
		return nil, err
	}

	cards := map[string]*card{}
	for _, name := range names {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		parsed, err := parseCard(data, strings.TrimSuffix(path.Base(name), ".json"))
		if err != nil {
			return nil, err
		}
		if err := checkCardOverlap(cards, parsed); err != nil {
			return nil, err
		}
		cards[parsed.Service] = parsed
	}

	return cards, nil
}

// checkCardOverlap checks the native and endpoint selectors independently.
func checkCardOverlap(cards map[string]*card, parsed *card) error {
	for _, other := range cards {
		if other.Match.Provider != parsed.Match.Provider {
			continue
		}
		if len(other.hosts) == 0 && len(parsed.hosts) == 0 {
			return fmt.Errorf("rate cards %s and %s both match provider %s", other.Service, parsed.Service, parsed.Match.Provider)
		}
		for _, first := range other.hosts {
			for _, second := range parsed.hosts {
				if overlappingHosts(first, second) {
					return fmt.Errorf("rate cards %s and %s have overlapping host patterns %q and %q", other.Service, parsed.Service, first, second)
				}
			}
		}
	}
	return nil
}

// parseCard reads and checks one card, whose file is named for its service.
func parseCard(data []byte, service string) (*card, error) {
	var parsed card
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&parsed.Card); err != nil {
		return nil, fmt.Errorf("parse %s rate card: %w", service, err)
	}
	if err := parsed.check(service); err != nil {
		return nil, fmt.Errorf("%s rate card: %w", service, err)
	}

	fetched, err := time.Parse(time.DateOnly, parsed.Fetched)
	if err != nil {
		return nil, fmt.Errorf("%s rate card has no fetch date: %w", service, err)
	}
	parsed.fetched = fetched

	rows, err := parsed.readRates()
	if err != nil {
		return nil, fmt.Errorf("%s rate card: %w", service, err)
	}
	parsed.rows = rows

	return &parsed, nil
}

// check rejects a card definition this package cannot apply as written.
func (parsed *card) check(service string) error {
	switch {
	case parsed.Version != 1:
		return fmt.Errorf("version %d, want 1", parsed.Version)
	case parsed.Service != service:
		return fmt.Errorf("service %q, want its file name", parsed.Service)
	case parsed.Match.Provider == "":
		return errors.New("no provider to match")
	case len(parsed.Match.Hosts) != 0 && parsed.Match.Provider != providerS3:
		return errors.New("host patterns require the s3 provider")
	case parsed.Rule != "" && parsed.Rule != ruleGCSDualRegion:
		return fmt.Errorf("unknown rule %q", parsed.Rule)
	case parsed.Rule != "" && len(parsed.Match.Hosts) != 0:
		return errors.New("endpoint cards cannot use a row selection rule")
	case unitBytes[parsed.Unit] == 0:
		return fmt.Errorf("unknown unit %q", parsed.Unit)
	case len(parsed.Key) == 0 && len(parsed.Match.Hosts) == 0:
		return errors.New("no key")
	case len(parsed.Locations) == 0:
		return errors.New("no prices")
	}

	for _, pattern := range parsed.Match.Hosts {
		host := normalizeHost(pattern)
		if err := checkHostPattern(host); err != nil {
			return err
		}
		parsed.hosts = append(parsed.hosts, host)
	}

	for _, name := range parsed.Key {
		if !slices.Contains(factNames, name) {
			return fmt.Errorf("unknown key fact %q", name)
		}
	}

	for class, least := range parsed.MinimumBytes {
		if least < 0 {
			return fmt.Errorf("negative minimum for %s", class)
		}
	}

	for class, extras := range parsed.Overheads {
		for _, extra := range extras {
			if extra.Bytes < 0 {
				return fmt.Errorf("negative overhead for %s", class)
			}
		}
	}

	return nil
}

// readRates converts each price to an exact rate in USD per GiB-month.
func (parsed *card) readRates() (map[string]map[string]*big.Rat, error) {
	perGiB := big.NewRat(1<<30, unitBytes[parsed.Unit])
	rows := make(map[string]map[string]*big.Rat, len(parsed.Locations))
	for key, classes := range parsed.Locations {
		rates := make(map[string]*big.Rat, len(classes))
		for class, price := range classes {
			rate, ok := new(big.Rat).SetString(price)
			if !decimalPrice.MatchString(price) || !ok {
				return nil, fmt.Errorf("invalid price %q for %s at %s", price, class, key)
			}
			rates[class] = rate.Mul(rate, perGiB)
		}
		rows[key] = rates
	}

	return rows, nil
}
