// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// usageAsked is what one usage report request asks besides its path: the
// read the service makes, the order of its rows and the parts it answers.
type usageAsked struct {
	query storage.UsageQuery
	sort  apiv1.UsageSort
	parts usageParts
}

// usageEngineParts are the panels the engine counts for each part. A
// part that needs none is drawn from what every read counts.
var usageEngineParts = map[apiv1.UsagePart]usage.Parts{
	apiv1.UsagePartPanelPath:                  0,
	apiv1.UsagePartUnfiltered:                 0,
	apiv1.UsagePartTimeline:                   usage.PartTimeline,
	apiv1.UsagePartAges:                       usage.PartAges,
	apiv1.UsagePartSizeBands:                  usage.PartSizes,
	apiv1.UsagePartTypes:                      usage.PartTypes,
	apiv1.UsagePartLargestFiles:               usage.PartLargestFiles,
	apiv1.UsagePartLargestOnePercentSizeBytes: usage.PartTopPercentBytes,
	apiv1.UsagePartMedianBytes:                usage.PartMedianSize,
	apiv1.UsagePartDescribed:                  usage.PartDescribed,
	apiv1.UsagePartInspection:                 usage.PartInspection,
	apiv1.UsagePartTags:                       usage.PartTags,
	apiv1.UsagePartHints:                      usage.PartHints,
	apiv1.UsagePartKinds:                      usage.PartKinds,
	apiv1.UsagePartSpace:                      0,
}

// usageSizeBands are the keys of the engine's size bands, in the order
// of Result.Sizes and usage report.SizeBandLabels.
var usageSizeBands = [...]apiv1.UsageSizeBand{
	apiv1.UsageSizeBandEmpty,
	apiv1.UsageSizeBandUnder16Kib,
	apiv1.UsageSizeBandN16KibTo1Mib,
	apiv1.UsageSizeBandN1MibTo64Mib,
	apiv1.UsageSizeBandN64MibAndOver,
}

var usageResolutions = [...]string{"auto", "hour", "day", "week", "month", "quarter", "year"}

// usageAskedOf reads the parameters getUsage and getMachineUsage
// share, refusing any it cannot read before anything is looked up.
func usageAskedOf(params apiv1.GetUsageParams) (usageAsked, error) {
	asked := usageAsked{query: storage.UsageQuery{Depth: 1}, sort: apiv1.UsageSortSizeBytes, parts: usageParts{}}
	if params.Depth != nil {
		asked.query.Depth = *params.Depth
		if asked.query.Depth < 0 {
			return usageAsked{}, invalidParameter("depth", "depth must be a whole number of 0 or more")
		}
	}
	if params.Sort != nil {
		asked.sort = *params.Sort
		if !asked.sort.Valid() {
			return usageAsked{}, invalidParameter("sort", "sort is not a field usage report rows are ordered by")
		}
	}
	if params.View != nil {
		if !params.View.Valid() {
			return usageAsked{}, invalidParameter("view", "view is not a list a usage report answers")
		}
		asked.query.Largest = *params.View == apiv1.UsageViewLargest
	}
	// An empty include asks for no part; an empty token in a list is no part.
	if params.Include != nil && !slices.Equal(*params.Include, []apiv1.UsagePart{""}) {
		for _, part := range *params.Include {
			engine, known := usageEngineParts[part]
			if !known {
				return usageAsked{}, invalidParameter("include", "include names a part a usage report does not have")
			}
			asked.parts[part] = true
			asked.query.Parts |= engine
		}
		asked.query.AnyPart = len(asked.parts) > 0
	}
	asked.query.PanelPath = asked.parts[apiv1.UsagePartPanelPath] || asked.parts[apiv1.UsagePartInspection] || asked.parts[apiv1.UsagePartHints]

	var err error
	asked.query.Filter, err = usageFilter(params)
	if err != nil {
		return usageAsked{}, err
	}
	if params.Resolution != nil {
		for resolution, name := range usageResolutions {
			if string(*params.Resolution) == name {
				asked.query.Resolution = usage.Resolution(resolution)
				return asked, nil
			}
		}
		return usageAsked{}, invalidParameter("resolution", "unknown usage report timeline resolution")
	}

	return asked, nil
}

// usageFilter is the filters of a usage report request, every one of
// which a file must match.
func usageFilter(params apiv1.GetUsageParams) (usage.Filter, error) {
	filter := usage.Filter{Type: params.Extension}
	if params.SizeBand != nil {
		labels := usage.SizeBandLabels()
		for index, band := range usageSizeBands {
			if *params.SizeBand == band {
				filter.Size = &labels[index]
			}
		}
		if filter.Size == nil {
			return usage.Filter{}, invalidParameter("size_band", "size_band is not a size band of a usage report")
		}
	}
	if params.ModifiedAtGte != nil {
		filter.ModifiedFrom = &params.ModifiedAtGte.Time
	}
	if params.ModifiedAtLt != nil {
		filter.ModifiedBefore = &params.ModifiedAtLt.Time
	}
	if params.Tag != nil {
		for _, tag := range *params.Tag {
			if !utf8.ValidString(tag) {
				return usage.Filter{}, invalidParameter("tag", "tag must be valid UTF-8")
			}
			key, value, found := strings.Cut(tag, "=")
			if !found || storage.CheckReadKey(key) != nil {
				return usage.Filter{}, invalidParameter("tag", "tag must be KEY=VALUE with a valid key")
			}
			if strings.ContainsRune(value, '\x00') {
				return usage.Filter{}, invalidParameter("tag", "tag value must not contain U+0000")
			}
			filter.Tags = append(filter.Tags, usage.TagFilter{Key: key, Value: value})
		}
	}

	return filter, nil
}

func writeUsageResponse(w http.ResponseWriter, body any) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return err
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := buf.WriteTo(w)
	return err
}
