// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/usage"
)

// TestUnsizedObjectsAreUnpriced prices the objects of a class whose length
// is known and leaves those of unknown length unpriced, adding nothing to
// the unpriced bytes; a class of nothing but such objects has no amount.
func TestUnsizedObjectsAreUnpriced(t *testing.T) {
	prices, err := objprice.S3(new("us-east-1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cost := &storageCost{prices: prices}
	class := func(objects, bytes, unsized int64) usage.ClassGroup {
		measure := usage.Measure{Objects: objects, Bytes: bytes, Unsized: unsized}
		return usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: measure}, Billable: bytes}
	}

	mixed, _ := cost.sumClasses([]usage.ClassGroup{class(3, 2048, 1)})
	if mixed.MonthlyUSD == nil || mixed.BillableBytes != 2048 || mixed.UnpricedObjects != 1 || mixed.UnsizedObjects != 1 || mixed.UnpricedBytes != 0 {
		t.Errorf("two sized objects and one unsized = %+v, want 2048 bytes priced and one object unpriced", mixed)
	}
	unsized, _ := cost.sumClasses([]usage.ClassGroup{class(1, 0, 1)})
	if unsized.MonthlyUSD != nil || unsized.UnpricedObjects != 1 || unsized.UnsizedObjects != 1 {
		t.Errorf("one unsized object = %+v, want it unpriced and no amount", unsized)
	}
}
