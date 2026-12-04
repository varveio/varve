// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEndpointHostMatches(t *testing.T) {
	for _, test := range []struct {
		name, pattern, endpoint string
		want                    bool
	}{
		{"exact", "example.com", "https://example.com", true},
		{"exact excludes child", "example.com", "https://bucket.example.com", false},
		{"suffix", "*.example.com", "https://s3.region.example.com", true},
		{"suffix excludes apex", "*.example.com", "https://example.com", false},
		{"evil prefix", "*.example.com", "https://evilexample.com", false},
		{"single-letter prefix", "*.example.com", "https://xexample.com", false},
		{"evil suffix", "*.example.com", "https://example.com.evil.example", false},
		{"empty label", "*.example.com", "https://bucket..example.com", false},
		{"path and userinfo", "*.example.com", "https://bucket.example.com@other.test/bucket.example.com", false},
		{"case port and final dot", "*.example.com", "https://BUCKET.EXAMPLE.COM.:9443", true},
		{"IP literal", "2001:db8::10", "http://[2001:DB8::10]:9000", true},
		{"IP address is not a DNS name", "*.0.0.1", "http://127.0.0.1:9000", false},
		{"invalid URL", "example.com", "https://example.com:invalid", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := matchesHost(test.pattern, endpointHost(test.endpoint)); got != test.want {
				t.Errorf("match %q against %q = %t, want %t", test.pattern, test.endpoint, got, test.want)
			}
		})
	}
}

func TestCatalogChecksEndpointOverlap(t *testing.T) {
	for _, test := range []struct {
		name, first, second string
		overlap             bool
	}{
		{"same exact", "api.example.com", "API.EXAMPLE.COM.", true},
		{"same suffix", "*.example.com", "*.EXAMPLE.COM", true},
		{"exact within suffix", "*.example.com", "api.example.com", true},
		{"nested suffixes", "*.api.example.com", "*.example.com", true},
		{"nested numeric suffixes", "*.127.0.0.1", "*.0.0.1", true},
		{"IP literal and numeric suffix", "*.0.0.1", "127.0.0.1", false},
		{"separate suffixes", "*.notexample.com", "*.example.com", false},
		{"apex and suffix", "example.com", "*.example.com", false},
		{"exact lookalike", "*.example.com", "badexample.com", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			definition := func(service, pattern string) []byte {
				data := strings.Replace(sampleCard, `"sample"`, `"`+service+`"`, 1)
				return []byte(strings.Replace(data, `{"provider": "s3"}`, `{"provider": "s3", "hosts": ["`+pattern+`"]}`, 1))
			}
			files := fstest.MapFS{
				"rates/first.json":  {Data: definition("first", test.first)},
				"rates/second.json": {Data: definition("second", test.second)},
			}

			_, err := readCatalog(files, "rates")
			if test.overlap && (err == nil || !strings.Contains(err.Error(), "overlapping host patterns")) {
				t.Fatalf("catalog error = %v, want overlapping host patterns", err)
			}
			if !test.overlap && err != nil {
				t.Fatalf("catalog error = %v, want disjoint host patterns", err)
			}
		})
	}
}

func TestEmbeddedHostPrices(t *testing.T) {
	data, err := os.ReadFile("testdata/endpoint-prices.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Host       string
		Service    string
		Region     string
		Bytes      int64
		MonthlyUSD string `json:"monthly_usd"`
		Assumed    bool
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}

	if len(cases) == 0 {
		t.Fatal("no endpoint price cases")
	}

	for _, test := range cases {
		t.Run(test.Host, func(t *testing.T) {
			prices, err := S3(new("us-west-004"), new("https://"+test.Host))
			if err != nil {
				t.Fatal(err)
			}
			if prices == nil {
				t.Fatal("no prices for endpoint")
			}
			if prices.Service != test.Service || prices.Region != test.Region || prices.Assumed != test.Assumed {
				t.Fatalf("endpoint price basis = %s/%s assumed=%t, want %s/%s assumed=%t",
					prices.Service, prices.Region, prices.Assumed, test.Service, test.Region, test.Assumed)
			}

			cost := prices.Class("STANDARD", 1, test.Bytes, test.Bytes)
			if got := usd(cost); got != test.MonthlyUSD || cost.Assumed != test.Assumed {
				t.Fatalf("monthly cost = %s assumed=%t, want %s assumed=%t", got, cost.Assumed, test.MonthlyUSD, test.Assumed)
			}
		})
	}
}

func TestEmbeddedEndpointPrices(t *testing.T) {
	prices, err := S3(nil, new("https://account.eu.r2.cloudflarestorage.com"))
	if err != nil {
		t.Fatal(err)
	}

	if prices == nil || prices.Region != "global" || prices.Assumed {
		t.Fatalf("endpoint prices = %+v, want global provider prices", prices)
	}
	const bytes = 1_000_000_000
	if got := prices.Class("STANDARD_IA", 1, bytes, bytes); got.MonthlyUSD == nil || got.MonthlyUSD.FloatString(6) != "0.010000" || got.BillableBytes != bytes {
		t.Fatalf("IA cost = %+v, want USD 0.010000 for %d bytes", got, bytes)
	}
	if prices.ClassMinimums()["STANDARD_IA"] != 0 {
		t.Fatal("IA has a per-object minimum")
	}

	lookalike, err := S3(nil, new("https://evilr2.cloudflarestorage.com"))
	if err != nil {
		t.Fatal(err)
	}
	if lookalike == nil || !lookalike.Assumed {
		t.Fatalf("R2 lookalike prices = %+v, want assumed AWS prices", lookalike)
	}
}
