// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"github.com/varveio/varve/internal/objprice"
)

// sameEstimate reports whether two estimates have one amount, as the wire
// writes it, and the same counters.
func sameEstimate(got, want objprice.Estimate) bool {
	if (got.MonthlyUSD == nil) != (want.MonthlyUSD == nil) {
		return false
	}
	if got.MonthlyUSD != nil && objprice.FormatUSD(got.MonthlyUSD) != objprice.FormatUSD(want.MonthlyUSD) {
		return false
	}

	return got.BillableBytes == want.BillableBytes && got.UnpricedObjects == want.UnpricedObjects && got.UnpricedBytes == want.UnpricedBytes
}
