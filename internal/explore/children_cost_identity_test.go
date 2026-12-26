// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestAnAssumedPriceLineIsAnotherOne: asserting an Azure container's flat
// namespace changes whether its prices are assumed and nothing else of its
// price line, and no kept answer or cursor of the one serves the other. The
// identity is unexported, and only a second read of a large level would show it.
func TestAnAssumedPriceLineIsAnotherOne(t *testing.T) {
	line := func(options map[string]string) string {
		cost, err := bucketContentsCost(storage.BucketRecord{
			Provider: storage.BucketProviderAzure, Options: options,
			Pricing: storage.BucketPricing{Region: new("eastus"), AccountKind: new("StorageV2"), Redundancy: new("LRS")},
		})
		if err != nil {
			t.Fatal(err)
		}
		return cost.identity()
	}
	if assumed, asserted := line(nil), line(map[string]string{"assume_flat": "true"}); assumed == "" || assumed == asserted {
		t.Errorf("the price line is %q assumed and %q asserted, want two", assumed, asserted)
	}
}
