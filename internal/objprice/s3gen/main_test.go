// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestStoragePricesUsesZeroBand(t *testing.T) {
	const offer = `{
		"products": {"sku": {"attributes": {"usagetype": "TimedStorage-ByteHrs", "regionCode": "us-east-1"}}},
		"terms": {"OnDemand": {"sku": {"term": {"priceDimensions": {
			"first": {"beginRange": "0", "unit": "GB-Mo", "pricePerUnit": {"USD": "0.0230000000"}},
			"next": {"beginRange": "51200", "unit": "GB-Mo", "pricePerUnit": {"USD": "0.0220000000"}}
		}}}}}
	}`
	var file offerFile
	if err := json.Unmarshal([]byte(offer), &file); err != nil {
		t.Fatal(err)
	}

	got, err := storagePrices(file, "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"STANDARD": "0.023"}
	if !maps.Equal(got, want) {
		t.Fatalf("storagePrices = %v, want %v", got, want)
	}
}
