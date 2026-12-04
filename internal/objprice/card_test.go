// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"math/big"
	"strings"
	"testing"
	"testing/fstest"
)

const sampleCard = `{
  "version": 1,
  "service": "sample",
  "match": {"provider": "s3"},
  "key": ["region"],
  "minimum_bytes": {"IA": 10},
  "overheads": {"COLD": [{"bytes": 5, "class": "HOT"}]},
  "unit": "USD per TB-month",
  "fetched": "2026-11-29",
  "sources": [{"url": "https://example.com", "published": ""}],
  "locations": {"here": {"HOT": "6.95", "COLD": "1", "IA": "2"}}
}`

// TestCardRatesArePerGiB reads a price in another unit as an exact rate per
// GiB-month.
func TestCardRatesArePerGiB(t *testing.T) {
	parsed, err := parseCard([]byte(sampleCard), "sample")
	if err != nil {
		t.Fatal(err)
	}

	want := new(big.Rat).Mul(big.NewRat(695, 100), big.NewRat(1<<30, 1_000_000_000_000))
	if got := parsed.rows["here"]["HOT"]; got.Cmp(want) != 0 {
		t.Fatalf("HOT = %s per GiB, want %s", got, want)
	}
}

func TestParseCardRejectsWhatItCannotApply(t *testing.T) {
	for name, edit := range map[string][2]string{
		"another version":  {`"version": 1`, `"version": 2`},
		"another service":  {`"service": "sample"`, `"service": "other"`},
		"unknown field":    {`"version": 1,`, `"version": 1, "currency": "EUR",`},
		"no provider":      {`{"provider": "s3"}`, `{}`},
		"unknown key fact": {`["region"]`, `["bucket"]`},
		"no key":           {`["region"]`, `[]`},
		"unknown rule":     {`"key": ["region"],`, `"key": ["region"], "rule": "guess",`},
		"unknown unit":     {`USD per TB-month`, `EUR per TB-month`},
		"malformed date":   {`2026-11-29`, `29 November 2026`},
		"negative minimum": {`"IA": 10`, `"IA": -1`},
		"negative bytes":   {`"bytes": 5`, `"bytes": -5`},
		"fraction price":   {`"1"`, `"1/3"`},
		"exponent price":   {`"1"`, `"1e3"`},
		"negative price":   {`"1"`, `"-1"`},
		"no prices":        {`{"here": {"HOT": "6.95", "COLD": "1", "IA": "2"}}`, `{}`},
	} {
		data := strings.Replace(sampleCard, edit[0], edit[1], 1)
		if data == sampleCard {
			t.Fatalf("%s: edit does not apply", name)
		}
		if _, err := parseCard([]byte(data), "sample"); err == nil {
			t.Errorf("%s: parsed, want an error", name)
		}
	}
}

func TestCatalogRejectsTwoCardsForOneProvider(t *testing.T) {
	files := fstest.MapFS{
		"rates/sample.json": {Data: []byte(sampleCard)},
		"rates/other.json":  {Data: []byte(strings.Replace(sampleCard, `"sample"`, `"other"`, 1))},
	}

	if _, err := readCatalog(files, "rates"); err == nil || !strings.Contains(err.Error(), "both match provider s3") {
		t.Fatalf("catalog error = %v, want two cards for s3", err)
	}

	delete(files, "rates/other.json")
	if cards, err := readCatalog(files, "rates"); err != nil || cards["sample"] == nil {
		t.Fatalf("catalog = %v, %v, want the sample card", cards, err)
	}
}
