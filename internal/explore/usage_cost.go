// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// storageCost prices a Bucket's usage report. prices is nil when no price line
// applies, and then every object is unpriced.
type storageCost struct {
	prices *objprice.Prices
}

// bucketStorageCost returns how a Bucket is priced, or nil for a provider
// whose list price is not estimated: one no embedded card prices
// (objprice.Estimated).
func bucketStorageCost(bucket storage.BucketRecord) (*storageCost, error) {
	estimated, err := objprice.Estimated(string(bucket.Provider))
	if err != nil || !estimated {
		return nil, err
	}

	prices, err := storage.BucketPrices(bucket)
	if err != nil {
		return nil, err
	}
	return &storageCost{prices: prices}, nil
}

// sumClasses keeps the amount exact until the wire representation is built.
func (cost *storageCost) sumClasses(classes []usage.ClassGroup) (objprice.Estimate, int64) {
	var sum objprice.Estimate
	var atMinimum int64
	for _, class := range classes {
		// An object of unknown length is unpriced (Measure.Unsized).
		estimate := objprice.Unsized(class.Unsized)
		if sized := class.Objects - class.Unsized; sized > 0 {
			estimate = estimate.Plus(cost.prices.Class(class.Label, sized, class.Bytes, class.Billable))
		}
		if estimate.MonthlyUSD != nil {
			atMinimum += class.AtMinimum
		}
		sum = sum.Plus(estimate)
	}
	if !sum.Overflow && cost.prices != nil && sum.MonthlyUSD == nil && sum.UnpricedObjects == 0 {
		sum = objprice.Zero()
		sum.Assumed = cost.prices.Assumed
	}

	return sum, atMinimum
}
