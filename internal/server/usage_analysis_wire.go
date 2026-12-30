// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/usage"
)

// usageAnalysisMeasures converts the panels' measures. A Filesystem's
// measures carry the space on disk where the listing records it for
// everything counted; a Bucket's never do.
type usageAnalysisMeasures struct {
	aboveScope bool
	filesystem bool
}

// usageParts is the set of parts a usage report request names in include.
type usageParts map[apiv1.UsagePart]bool

// usageEstimates are the two estimates of an answer: absent when not
// asked for, and an explicit null where no file is kept or the length of
// one kept is not recorded.
type usageEstimates struct {
	median  **int64
	largest **int64
}

// available splits the parts asked for into those the summary answers and
// those it leaves out (explore.Summary.Missing), in the order of
// UsagePart.
func (asked usageParts) available(summary explore.Summary) (usageParts, []apiv1.UsagePart) {
	if summary.Missing == 0 && !summary.MissingPanelPath {
		return asked, nil
	}
	answered := usageParts{}
	var missing []apiv1.UsagePart
	for _, part := range usagePartOrder {
		if !asked[part] {
			continue
		}
		if usageEngineParts[part]&summary.Missing != 0 || part == apiv1.UsagePartPanelPath && summary.MissingPanelPath {
			missing = append(missing, part)
			continue
		}
		answered[part] = true
	}
	return answered, missing
}

// fromDomain is the parts asked for of a usage report read. absolute maps a
// key of a machine's tree to its absolute path, and is nil for a storage.
func (asked usageParts) fromDomain(summary explore.Summary, filesystem bool, absolute func(string) string) (apiv1.UsageParts, usageEstimates) {
	result := summary.Panels.Result
	measures := usageAnalysisMeasures{aboveScope: summary.AboveScope, filesystem: filesystem}

	path := func(key string) string {
		if filesystem {
			key = strings.TrimSuffix(key, "/")
		}
		if absolute != nil {
			key = absolute(key)
		}
		return key
	}
	var answer apiv1.UsageParts
	if scope := path(result.Scope); asked[apiv1.UsagePartPanelPath] && (absolute == nil || utf8.ValidString(scope)) {
		answer.PanelPath = &scope
	}
	if asked[apiv1.UsagePartUnfiltered] {
		answer.Unfiltered = new(measures.analysisMeasure(result.Scoped))
	}
	if asked[apiv1.UsagePartTimeline] {
		answer.Timeline = new(measures.analysisTimeline(result))
	}
	if asked[apiv1.UsagePartAges] {
		answer.Ages = new(measures.analysisGroups(result.Ages))
	}
	if asked[apiv1.UsagePartSizeBands] {
		answer.SizeBands = new(measures.sizeBands(result.Sizes))
	}
	if asked[apiv1.UsagePartTypes] {
		answer.Types = new(measures.analysisRollup(result.Types))
	}
	// A listing that records no file's length ranks no file by it.
	if asked[apiv1.UsagePartLargestFiles] && result.Scoped.SizeKnown() {
		answer.LargestFiles = new(analysisFiles(result.Largest, measures.filesystem, path))
	}
	if asked[apiv1.UsagePartDescribed] {
		answer.Described = new(measures.analysisMeasure(result.Described))
	}
	if asked[apiv1.UsagePartInspection] {
		answer.Inspection = new(measures.analysisInspection(result.Inspection, path))
	}
	if asked[apiv1.UsagePartTags] {
		answer.Tags = new(measures.analysisTags(summary.Panels.Tags))
	}
	if asked[apiv1.UsagePartHints] {
		answer.Hints = new(analysisHints(result, path))
	}
	if asked[apiv1.UsagePartKinds] && filesystem {
		answer.Kinds = new(analysisKinds(result.Kinds))
	}
	if space := summary.Panels.Space; asked[apiv1.UsagePartSpace] && space != nil {
		answer.Space = &apiv1.MeasuredSpace{
			TotalBytes: space.TotalBytes, FreeBytes: space.FreeBytes, AvailableBytes: space.AvailableBytes,
			MeasuredAt: timestamp(space.MeasuredAt),
		}
	}

	var median, largest *int64
	if result.Total.Objects != 0 && result.Total.Unsized == 0 {
		median, largest = &result.MedianSize, &result.TopPercentBytes
	}
	var estimates usageEstimates
	if asked[apiv1.UsagePartMedianBytes] {
		estimates.median = &median
	}
	if asked[apiv1.UsagePartLargestOnePercentSizeBytes] {
		estimates.largest = &largest
	}

	return answer, estimates
}

func (measures usageAnalysisMeasures) analysisMeasure(measure usage.Measure) apiv1.Measure {
	value := apiv1.Measure{FileCount: new(measure.Objects), UnsizedFiles: measure.Unsized}
	if measure.SizeKnown() {
		value.SizeBytes = &measure.Bytes
	}
	if measures.filesystem {
		value.UnmeasuredEntries = measure.Allocation.Missing
		if measure.Allocation.Recorded() {
			value.AllocatedBytes = &measure.Allocation.Bytes
		}
	}

	if measures.aboveScope {
		return lowerBoundMeasure(value)
	}
	return value
}

func (measures usageAnalysisMeasures) analysisTimeline(result usage.Result) apiv1.UsageTimeline {
	timeline := result.Timeline
	answer := apiv1.UsageTimeline{
		Resolution:   apiv1.UsageTimelineResolution(usageResolutions[timeline.Resolution]),
		Bins:         make([]apiv1.UsageTimeBin, 0, len(timeline.Bins)),
		Older:        measures.analysisMeasure(timeline.Older),
		UndatedCount: result.Total.Objects - timeline.Older.Objects,
	}
	for _, bin := range timeline.Bins {
		answer.Bins = append(answer.Bins, apiv1.UsageTimeBin{
			Start: timestamp(bin.Start), End: timestamp(bin.End), Subtree: measures.analysisMeasure(bin.Measure),
		})
		answer.UndatedCount -= bin.Objects
	}

	return answer
}

func (measures usageAnalysisMeasures) analysisGroups(groups []usage.Group) []apiv1.UsageGroup {
	rows := make([]apiv1.UsageGroup, 0, len(groups))
	for _, group := range groups {
		rows = append(rows, apiv1.UsageGroup{Label: group.Label, Subtree: measures.analysisMeasure(group.Measure)})
	}

	return rows
}

// sizeBands are the size band rows, each with the key of its band.
func (measures usageAnalysisMeasures) sizeBands(groups []usage.Group) []apiv1.UsageSizeBandGroup {
	rows := make([]apiv1.UsageSizeBandGroup, 0, len(groups))
	for index, group := range groups {
		rows = append(rows, apiv1.UsageSizeBandGroup{Band: usageSizeBands[index], Label: group.Label, Subtree: measures.analysisMeasure(group.Measure)})
	}

	return rows
}

func (measures usageAnalysisMeasures) analysisRollup(rollup usage.Rollup) apiv1.UsageRollup {
	return apiv1.UsageRollup{
		Top: measures.analysisGroups(rollup.Top), Other: measures.analysisMeasure(rollup.Other),
		Distinct: int64(rollup.Distinct), Capped: rollup.Capped,
	}
}

// allocatedBytes is a Filesystem file's space on disk when the listing
// records it, and nil otherwise and for a Bucket.
func allocatedBytes(allocation usage.Allocation, filesystem bool) *int64 {
	if !filesystem || !allocation.Recorded() {
		return nil
	}
	return &allocation.Bytes
}

func analysisFiles(files []usage.File, filesystem bool, path func(string) string) []apiv1.UsageFile {
	rows := make([]apiv1.UsageFile, 0, len(files))
	for _, file := range files {
		address := usageAddress(path(file.Key))
		rows = append(rows, apiv1.UsageFile{
			Path: address.Path, RawKey: address.RawKey, DisplayName: address.DisplayName,
			SizeBytes: file.Size, AllocatedBytes: allocatedBytes(file.Allocation, filesystem),
			LastModifiedAt: optionalTimestamp(file.Modified),
		})
	}

	return rows
}

func (measures usageAnalysisMeasures) analysisInspection(inspection usage.Inspection, path func(string) string) apiv1.UsageInspection {
	return apiv1.UsageInspection{
		NoRecentWrites: measures.analysisFolders(inspection.NoRecentWrites, path),
		ManySmallFiles: measures.analysisFolders(inspection.ManySmallFiles, path),
		NoDescription:  measures.analysisFolders(inspection.NoDescription, path),
		Capped:         inspection.Capped,
	}
}

// analysisFolders names each folder by a path other operations accept: a
// Bucket key prefix keeps the slash that ends it, and a Filesystem directory
// has none.
func (measures usageAnalysisMeasures) analysisFolders(folders []usage.Folder, path func(string) string) []apiv1.UsageFolder {
	rows := make([]apiv1.UsageFolder, 0, len(folders))
	for _, folder := range folders {
		address := usageAddress(path(folder.Label))
		rows = append(rows, apiv1.UsageFolder{
			Path: address.Path, RawKey: address.RawKey, DisplayName: address.DisplayName,
			Subtree: measures.analysisMeasure(folder.Measure), LastModifiedAt: optionalTimestamp(folder.Newest),
		})
	}

	return rows
}

func (measures usageAnalysisMeasures) analysisTags(tags []explore.UsageTag) []apiv1.UsageTag {
	rows := make([]apiv1.UsageTag, 0, len(tags))
	for _, tag := range tags {
		row := apiv1.UsageTag{
			Key: tag.Key, Distinct: int64(tag.Distinct),
			None: measures.analysisTagAmount(tag.None), Other: measures.analysisTagAmount(tag.Other),
			Values: make([]apiv1.UsageTagValue, 0, len(tag.Values)),
		}
		for _, value := range tag.Values {
			amount := measures.analysisTagAmount(value)
			row.Values = append(row.Values, apiv1.UsageTagValue{
				Value: value.Value, Subtree: amount.Subtree, EstimatedStorageCost: amount.EstimatedStorageCost,
			})
		}

		rows = append(rows, row)
	}

	return rows
}

func (measures usageAnalysisMeasures) analysisTagAmount(amount explore.UsageTagValue) apiv1.UsageTagAmount {
	subtree := measureFromDomain(amount.Subtree)
	if measures.aboveScope {
		subtree = lowerBoundMeasure(subtree)
	}
	return apiv1.UsageTagAmount{
		Subtree:              subtree,
		EstimatedStorageCost: usageCost(amount.Cost, amount.ObjectsAtMinimum),
	}
}

func analysisHints(result usage.Result, address func(string) string) map[string]string {
	hints := map[string]string{}
	for _, folder := range result.Children {
		path := address(result.Scope + folder.Label)
		if folder.Hint != "" && usageRawKey(path) == nil {
			hints[path] = folder.Hint
		}
	}

	return hints
}

// analysisKinds is the kinds part in the order of EntryKind. An entry of
// a kind the listing did not read is `other`, as listEntries lists it.
func analysisKinds(groups []usage.Group) []apiv1.UsageKind {
	order := [...]struct {
		labels []string
		kind   apiv1.EntryKind
	}{
		{[]string{"file"}, apiv1.EntryKindFile},
		{[]string{"dir"}, apiv1.EntryKindDirectory},
		{[]string{"symlink"}, apiv1.EntryKindSymlink},
		{[]string{"other", "unknown", "hardlink"}, apiv1.EntryKindOther},
	}
	rows := make([]apiv1.UsageKind, 0, len(groups))
	for _, entry := range order {
		var count int64
		found := false
		for _, group := range groups {
			if slices.Contains(entry.labels, group.Label) {
				count += group.Objects
				found = true
			}
		}
		if found {
			rows = append(rows, apiv1.UsageKind{Kind: entry.kind, EntryCount: count})
		}
	}

	return rows
}
