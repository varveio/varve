// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	openapi "github.com/oapi-codegen/runtime/types"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/objprice"
)

func estimatedCostFromDomain(estimate *objprice.Estimate) *apiv1.EstimatedStorageCost {
	if estimate == nil {
		return nil
	}

	cost := &apiv1.EstimatedStorageCost{
		BillableBytes:    estimate.BillableBytes,
		UnpricedObjects:  estimate.UnpricedObjects,
		ObjectsAtMinimum: new(int64(0)),
	}
	if estimate.UnsizedObjects == 0 || estimate.UnsizedObjects < estimate.UnpricedObjects {
		cost.UnpricedBytes = new(estimate.UnpricedBytes)
	}
	if estimate.MonthlyUSD != nil {
		cost.MonthlyUsd = new(objprice.FormatUSD(estimate.MonthlyUSD))
		basis := apiv1.PriceBasisProvider
		if estimate.Assumed {
			basis = apiv1.PriceBasisAssumed
		}
		cost.PriceBasis = &basis
	}

	return cost
}

func pricingFromDomain(prices *objprice.Prices) *apiv1.StoragePricing {
	if prices == nil {
		return nil
	}

	basis := apiv1.PriceBasisProvider
	if prices.Assumed {
		basis = apiv1.PriceBasisAssumed
	}

	return &apiv1.StoragePricing{
		Service:    prices.Service,
		Region:     prices.Region,
		Dimensions: prices.Dimensions,
		Currency:   apiv1.StoragePricingCurrencyUSD,
		RatesAsOf:  openapi.Date{Time: prices.RatesAsOf},
		PriceBasis: basis,
	}
}

// usageCost is a cost with the count of its priced objects billed at
// their class's least size, which every cost on the wire has.
func usageCost(estimate *objprice.Estimate, minimum int64) *apiv1.EstimatedStorageCost {
	cost := estimatedCostFromDomain(estimate)
	if cost != nil {
		cost.ObjectsAtMinimum = &minimum
	}

	return cost
}
