// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package objprice estimates what keeping a Bucket's objects stored costs a
// month at its provider's public list price. It holds one generated rate card
// per priced service, embedded at build time, and each provider's per-object
// billing rules, which come from its documentation rather than its price list.
//
// An estimate is storage only: first-tier prices, no requests, retrieval,
// egress, discounts, free tiers, or early-deletion charges. Objects it cannot
// price are counted and carry no price; it never prices them at another
// class's rate.
//
// A card (card.go) holds a service's prices and its billing rules as data;
// Lookup (lookup.go) picks a Bucket's price line from the card that matches
// it, and a GCS configurable dual-region sums two of its rows (gcs_dual.go).
package objprice

import (
	"maps"
	"math"
	"math/big"
	"time"
)

// Prices are the rates for one Bucket: a service at one location.
type Prices struct {
	Service string
	Region  string

	// Dimensions are the other settings the service prices by, such as a
	// location type or a redundancy; empty for S3.
	Dimensions map[string]string

	// RatesAsOf is the day the rates were read, at midnight UTC.
	RatesAsOf time.Time

	// Assumed reports that these prices use a fallback provider or a tariff
	// that the Bucket's recorded facts do not establish.
	Assumed bool

	rates     map[string]*big.Rat
	minimums  map[string]int64
	overheads map[string][]Overhead
}

// ClassMinimums returns the least bytes the service bills for one object of
// each class, for a usage report to count billable bytes. Nil prices have none.
func (prices *Prices) ClassMinimums() map[string]int64 {
	if prices == nil {
		return nil
	}

	return maps.Clone(prices.minimums)
}

// Estimate is the cost of one group of objects. MonthlyUSD is nil when none of
// them could be priced. BillableBytes are the bytes the provider bills for the
// priced objects; unpriced objects are counted only in UnpricedObjects and
// UnpricedBytes. UnsizedObjects counts the unpriced objects of unknown
// length, unpriced for that reason, which add nothing to UnpricedBytes.
type Estimate struct {
	MonthlyUSD      *big.Rat
	BillableBytes   int64
	UnpricedObjects int64
	UnpricedBytes   int64
	UnsizedObjects  int64

	// Assumed reports that a part of MonthlyUSD, or all, is at Assumed
	// prices. It is false when MonthlyUSD is nil.
	Assumed bool

	// Overflow reports that a byte or object count of the estimate, or of
	// one it was summed from, exceeded int64. Its other fields are then not
	// the group's, and the estimate must not be shown.
	Overflow bool
}

// Unpriced is the estimate of objects no price line covers.
func Unpriced(objects, bytes int64) Estimate {
	return Estimate{UnpricedObjects: objects, UnpricedBytes: bytes}
}

// Class estimates the objects of one storage class. billable is their bytes
// with each object counted as at least its class minimum (ClassMinimums). An
// empty class, one the card has no price for, or one whose overhead is priced
// at a class the card lacks is unpriced. An overhead whose bytes exceed int64
// gives an estimate that overflows.
func (prices *Prices) Class(class string, objects, bytes, billable int64) Estimate {
	if prices == nil {
		return Unpriced(objects, bytes)
	}
	rate, ok := prices.rates[class]
	if !ok || class == "" {
		return Unpriced(objects, bytes)
	}

	cost := perGiB(billable, rate)
	for _, extra := range prices.overheads[class] {
		extraRate := rate
		if extra.Class != "" {
			extraRate, ok = prices.rates[extra.Class]
			if !ok {
				return Unpriced(objects, bytes)
			}
		}
		extraBytes, fits := multiply(extra.Bytes, objects)
		if fits {
			billable, fits = add(billable, extraBytes)
		}
		if !fits {
			return Estimate{Overflow: true}
		}
		cost.Add(cost, perGiB(extraBytes, extraRate))
	}

	return Estimate{MonthlyUSD: cost, BillableBytes: billable, Assumed: prices.Assumed}
}

// Plus adds two estimates. The sum is priced when either is, and overflows
// when either does or a count of the sum would.
func (estimate Estimate) Plus(other Estimate) Estimate {
	billable, billableOK := add(estimate.BillableBytes, other.BillableBytes)
	objects, objectsOK := add(estimate.UnpricedObjects, other.UnpricedObjects)
	bytes, bytesOK := add(estimate.UnpricedBytes, other.UnpricedBytes)
	if estimate.Overflow || other.Overflow || !billableOK || !objectsOK || !bytesOK {
		return Estimate{Overflow: true}
	}

	sum := Estimate{
		BillableBytes:   billable,
		UnpricedObjects: objects,
		UnpricedBytes:   bytes,
		UnsizedObjects:  estimate.UnsizedObjects + other.UnsizedObjects,
		Assumed:         estimate.Assumed || other.Assumed,
	}
	switch {
	case estimate.MonthlyUSD != nil && other.MonthlyUSD != nil:
		sum.MonthlyUSD = new(big.Rat).Add(estimate.MonthlyUSD, other.MonthlyUSD)
	case estimate.MonthlyUSD != nil:
		sum.MonthlyUSD = new(big.Rat).Set(estimate.MonthlyUSD)
	case other.MonthlyUSD != nil:
		sum.MonthlyUSD = new(big.Rat).Set(other.MonthlyUSD)
	}

	return sum
}

// Unsized is the estimate of objects of unknown length, which no price
// covers.
func Unsized(objects int64) Estimate {
	return Estimate{UnpricedObjects: objects, UnsizedObjects: objects}
}

// Zero is the estimate of no objects at a known price.
func Zero() Estimate {
	return Estimate{MonthlyUSD: new(big.Rat)}
}

// FormatUSD writes an amount with six decimal places, rounded once, halves
// away from zero.
func FormatUSD(amount *big.Rat) string {
	return amount.FloatString(6)
}

// multiply returns a × b for counts that are not negative, and false when the
// product exceeds int64.
func multiply(a, b int64) (int64, bool) {
	if a != 0 && b > math.MaxInt64/a {
		return 0, false
	}

	return a * b, true
}

// add returns a + b for counts that are not negative, and false when the sum
// exceeds int64.
func add(a, b int64) (int64, bool) {
	if b > math.MaxInt64-a {
		return 0, false
	}

	return a + b, true
}

func perGiB(bytes int64, rate *big.Rat) *big.Rat {
	cost := new(big.Rat).SetFrac64(bytes, 1<<30)

	return cost.Mul(cost, rate)
}
