// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// bucketContentsCost returns how a Bucket's contents rows are priced, or nil
// when the embedded cards have no line for its provider and placement.
func bucketContentsCost(bucket storage.BucketRecord) (*storageCost, error) {
	cost, err := bucketStorageCost(bucket)
	if err != nil {
		return nil, apierr.Wrap(apierr.CodeUnavailable, "bucket contents could not read their rate card", nil, err)
	}
	if cost == nil || cost.prices == nil {
		return nil, nil
	}

	return cost, nil
}

// split asks for each row's objects by class and by size bands bounded at
// every class minimum, so each band lies wholly below, or wholly at or
// above, each class's minimum. A nil cost asks for no split.
func (cost *storageCost) split() *ClassSplit {
	if cost == nil {
		return nil
	}

	var bounds []int64
	for _, minimum := range cost.prices.ClassMinimums() {
		if minimum > 0 {
			bounds = append(bounds, minimum)
		}
	}
	slices.Sort(bounds)

	return &ClassSplit{SizeBounds: slices.Compact(bounds), Pricing: cost.identity()}
}

// identity names the price line of cost, "" for none: its service, region,
// rates date, whether it is assumed, and other dimensions. A walk's cursor keeps it, so one walk never
// mixes estimates of two price lines.
func (cost *storageCost) identity() string {
	if cost == nil {
		return ""
	}
	pricing := cost.prices
	if pricing == nil {
		return ""
	}

	parts := []string{pricing.Service, pricing.Region, pricing.RatesAsOf.Format("2006-01-02"), "assumed=" + strconv.FormatBool(pricing.Assumed)}
	for _, key := range slices.Sorted(maps.Keys(pricing.Dimensions)) {
		parts = append(parts, key+"="+pricing.Dimensions[key])
	}
	return strings.Join(parts, "\x00")
}

// row prices one contents row's objects (BucketChild.Classes) as the
// usage report prices a folder: in a band below its class's minimum each object
// bills the minimum and counts at it; every other object bills its size.
// A row without a split, or whose billable bytes overflow, has no estimate.
func (cost *storageCost) row(bands []ClassBand) (*objprice.Estimate, int64) {
	if bands == nil {
		return nil, 0
	}

	minimums := cost.prices.ClassMinimums()
	groups := make([]usage.ClassGroup, 0, len(bands))
	for _, band := range bands {
		group := usage.ClassGroup{
			Group:    usage.Group{Label: band.Class, Measure: usage.Measure{Objects: band.Objects, Bytes: band.Bytes}},
			Billable: band.Bytes,
		}
		if minimum := minimums[band.Class]; band.Below != 0 && band.Below <= minimum {
			billable, ok := atMinimum(band.Objects, minimum)
			if !ok {
				return nil, 0
			}
			group.Billable, group.AtMinimum = billable, band.Objects
		}
		groups = append(groups, group)
	}

	sum, minimum := cost.sumClasses(groups)
	if sum.Overflow {
		return nil, 0
	}
	return &sum, minimum
}

// atMinimum is the bytes billed for objects each billed at minimum, and
// false when they exceed int64.
func atMinimum(objects, minimum int64) (int64, bool) {
	if minimum != 0 && objects > math.MaxInt64/minimum {
		return 0, false
	}

	return objects * minimum, true
}
