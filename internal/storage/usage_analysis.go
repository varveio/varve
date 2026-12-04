// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"math"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/usage"
)

// UsageQuery is what a usage report asks besides its path. Depth and
// Largest are getUsage's depth and view=largest. Parts are the panels
// to count, none for the base figures alone, and PanelPath has the panels
// look from the sole child the path leads down to. AnyPart says the
// request names a part, which a Bucket object has none of, even one that
// needs neither Parts nor PanelPath. Filter keeps the files every figure
// counts but for the facts of the listing; Resolution is the unit of the
// timeline.
type UsageQuery struct {
	Depth      int
	Largest    bool
	Parts      usage.Parts
	PanelPath  bool
	AnyPart    bool
	Filter     usage.Filter
	Resolution usage.Resolution
}

// panels reports whether the query reads more than the base figures: a
// panel or a filter, which need the registrations above the path and the
// listing's end.
func (query UsageQuery) panels() bool {
	return query.Parts != 0 || query.PanelPath || !query.Filter.IsEmpty()
}

// validate refuses a filter that names no size band or an empty range.
func (query UsageQuery) validate() error {
	err := query.Filter.Validate()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, usage.ErrUnknownSizeBand):
		return apierr.Wrap(apierr.CodeInvalidRequest, "invalid usage report filter", map[string]any{"field": "size_band"}, err)
	default:
		return apierr.New(apierr.CodeInvalidRequest, "invalid usage report filter", nil)
	}
}

// apply sets the query on input, with every child at each requested level.
// input.Registrations hold every registered path of the storage: the base
// figures alone read those at or under path.
func (query UsageQuery) apply(input *usage.Request, path string) {
	input.TopChildren = math.MaxInt
	input.ChildDepth = query.Depth
	input.Largest = query.Largest
	input.Parts = query.Parts
	input.CollapseSingleChild = query.PanelPath
	input.Filter = query.Filter
	input.Resolution = query.Resolution
	if query.panels() {
		input.DescribeRoot = true
		return
	}
	input.Registrations = registrationsAtOrUnder(input.Registrations, input.Scope, path)
}

// UsagePanels are the panels of a usage report from the same read as its
// base figures: Result is the engine's at the panel path, Space the
// listing's measurement of a Filesystem, and Tags the files by tag value
// with their cost.
type UsagePanels struct {
	Result usage.Result
	Space  *usage.FilesystemSpace
	Tags   []UsageTag
}

// UsageTag holds the measures and cost of a tag's disjoint groups.
type UsageTag struct {
	Key      string
	Distinct int
	Values   []UsageTagValue
	None     UsageTagValue
	Other    UsageTagValue
}

// UsageTagValue is one tag selection's measure and estimated cost.
type UsageTagValue struct {
	Value            string
	Subtree          SummaryMeasure
	Cost             *objprice.Estimate
	ObjectsAtMinimum int64
}

func (panels *UsagePanels) addTags(cost *storageCost, filesystem bool) error {
	overflow := false
	amount := func(measure usage.Measure, classes []usage.ClassGroup) UsageTagValue {
		value := UsageTagValue{Subtree: filePatternMeasure(measure, filesystem)}
		if cost != nil {
			estimate, minimum := cost.sumClasses(classes)
			overflow = overflow || estimate.Overflow
			value.Cost = &estimate
			value.ObjectsAtMinimum = minimum
		}
		return value
	}

	panels.Tags = make([]UsageTag, 0, len(panels.Result.Tags))
	for _, tag := range panels.Result.Tags {
		row := UsageTag{
			Key: tag.Key, Distinct: tag.Distinct,
			Other:  amount(tag.Other, tag.OtherClasses),
			None:   amount(tag.None, tag.NoneClasses),
			Values: make([]UsageTagValue, 0, len(tag.Values)),
		}
		for _, group := range tag.Values {
			value := amount(group.Measure, group.Classes)
			value.Value = group.Label
			row.Values = append(row.Values, value)
		}
		panels.Tags = append(panels.Tags, row)
	}
	if overflow {
		return apierr.New(apierr.CodeUnavailable, "storage usage report cost estimate overflowed", nil)
	}

	return nil
}
