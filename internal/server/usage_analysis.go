// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// usageAsked is what one usage report request asks besides its path: the
// read the service makes, the order of its rows and the parts it answers.
type usageAsked struct {
	query explore.UsageQuery
	sort  apiv1.UsageSort
	parts usageParts
	// readsNow is set when the query reads the time now.
	readsNow bool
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

// usagePartOrder is every part in the order of UsagePart.
var usagePartOrder = []apiv1.UsagePart{
	apiv1.UsagePartPanelPath,
	apiv1.UsagePartUnfiltered,
	apiv1.UsagePartTimeline,
	apiv1.UsagePartAges,
	apiv1.UsagePartSizeBands,
	apiv1.UsagePartTypes,
	apiv1.UsagePartLargestFiles,
	apiv1.UsagePartLargestOnePercentSizeBytes,
	apiv1.UsagePartMedianBytes,
	apiv1.UsagePartDescribed,
	apiv1.UsagePartInspection,
	apiv1.UsagePartTags,
	apiv1.UsagePartHints,
	apiv1.UsagePartKinds,
	apiv1.UsagePartSpace,
}

// usageSizeBands are the keys of the engine's size bands, in the order
// of Result.Sizes.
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
	asked := usageAsked{query: explore.UsageQuery{Depth: 1}, sort: apiv1.UsageSortSize, parts: usageParts{}}
	if params.Depth != nil {
		asked.query.Depth = *params.Depth
		if asked.query.Depth < 0 {
			return usageAsked{}, invalidParameter("depth", "depth must be a whole number of 0 or more")
		}
	}
	if params.Sort != nil {
		asked.sort = *params.Sort
		if !asked.sort.Valid() {
			return usageAsked{}, sortRefusal(asked.sort, "sort is not a field usage report rows are ordered by")
		}
	}
	asked.query.OtherOrder = asked.sort != apiv1.UsageSortSize && asked.sort != apiv1.UsageSortFileSize
	asked.query.AllChildren = params.AllChildren != nil && *params.AllChildren
	if params.View != nil {
		if !params.View.Valid() {
			return usageAsked{}, invalidParameter("view", "view is not a list a usage report answers")
		}
		asked.query.Largest = *params.View == apiv1.UsageViewLargest
	}
	for _, part := range params.Parts() {
		engine, known := usageEngineParts[part]
		if !known {
			return usageAsked{}, invalidParameter("include", "include names a part a usage report does not have")
		}
		asked.parts[part] = true
		asked.query.Parts |= engine
	}
	asked.query.AnyPart = len(asked.parts) > 0
	asked.query.PanelPath = asked.parts[apiv1.UsagePartPanelPath] || asked.parts[apiv1.UsagePartInspection] || asked.parts[apiv1.UsagePartHints]

	var err error
	asked.query.Filter, asked.readsNow, err = usageFilter(params)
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

// usageFilter is the filter of a usage report request: its query,
// read as its request's time, and whether it reads the time now; no
// query keeps every file.
func usageFilter(params apiv1.GetUsageParams) (usage.Filter, bool, error) {
	if params.Query == nil {
		return usage.Filter{}, false, nil
	}
	query, err := readQueryText("query", *params.Query, time.Now(), pathquery.ParseFiles)
	if err != nil {
		return usage.Filter{}, false, err
	}

	return fileFilter(query), query.ReadsNow, nil
}

// fileFilter is the usage report's filter a query lowers to. No tag has
// an empty value, so a key that allows only that keeps no file, and
// neither does a key both given and missing.
func fileFilter(query pathquery.FileQuery) usage.Filter {
	filter := usage.Filter{
		FileSize: usageRange(query.FileSize),
		OnDisk:   usageRange(query.OnDisk),
		Size:     usageRange(query.Size),
		Types:    query.Ext,
		Nothing:  query.MatchesNothing,
	}
	if query.Modified.Given {
		filter.Modified = &usage.Range[time.Time]{GTE: query.Modified.GTE, LT: query.Modified.LT}
	}
	for key, values := range query.Tags {
		values = slices.DeleteFunc(slices.Clone(values), func(value string) bool { return value == "" })
		if len(values) == 0 || slices.Contains(query.Missing, key) {
			filter.Nothing = true
		}
		for _, value := range values {
			filter.Tags = append(filter.Tags, usage.TagFilter{Key: key, Value: value})
		}
	}
	for _, key := range query.Missing {
		if _, given := query.Tags[key]; !given {
			filter.Tags = append(filter.Tags, usage.TagFilter{Key: key})
		}
	}
	// A nil *Condition in the interface would not be nil.
	if query.Condition != nil {
		filter.Condition = query.Condition
	}

	return filter
}

// usageRange is a usage report's range of a figure, nil when not given.
func usageRange(given storage.ByteRange) *usage.Range[int64] {
	if !given.Given {
		return nil
	}

	return &usage.Range[int64]{GTE: given.GTE, LT: given.LT}
}

// writeUsageResponse writes body, a usage report, as encoding/json's
// Encoder writes it, but a piece at a time: the answer of a read of many
// folders, about 370 bytes for each, is not also held whole by its
// encoder. Its status is written first, so that an encoding failure, which
// these types do not meet, ends the answer short.
func writeUsageResponse(w http.ResponseWriter, body any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := jsonv2.MarshalWrite(w, body, json.DefaultOptionsV1()); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}
