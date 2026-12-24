// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// maxTagSpans is the most runs of the path order a request's effective
// and missing tags may match in one storage for SQL to select them. It is
// a variable so that tests can take both ways.
var maxTagSpans = 8000

// tagInterval is a run [Low, High) of the path order over which one tag
// key's effective value is Value, or, unless Set, there is none. An
// empty High is the end of the order.
type tagInterval struct {
	Low, High string
	Value     string
	Set       bool
}

// compareEnds orders two ends of runs, the empty end last.
func compareEnds(left, right string) int {
	switch {
	case left == right:
		return 0
	case left == "":
		return 1
	case right == "":
		return -1
	}
	return strings.Compare(left, right)
}

// storageTags are the tags of some keys read for one storage's paths
// under scope, or all of them when it is nil.
type storageTags struct {
	resourceType extid.Type
	keys         []string
	scope        *string
	direct       directTagIndex
}

// value is path's effective value of key, which was read: its own, or
// its nearest ancestor's.
func (tags *storageTags) value(path, key string) (string, bool) {
	return effectiveTagValue(tags.resourceType, path, tags.direct, key)
}

// effective is value of path, by key.
func (tags *storageTags) effective(path string) func(key string) (string, bool) {
	return func(key string) (string, bool) { return tags.value(path, key) }
}

// tagged are the paths key is set on; false when more than limit of them
// hold a value counted admits.
func (tags *storageTags) tagged(key string, limit int, counted func(value string) bool) ([]string, bool) {
	var paths []string
	count := 0
	for path, values := range tags.direct {
		value, set := values[key]
		if !set {
			continue
		}
		paths = append(paths, path)
		if counted(value) {
			if count++; count > limit {
				return nil, false
			}
		}
	}

	return paths, true
}

// everyValue counts every value.
func everyValue(string) bool { return true }

// intervals is key's effective value over the whole path order, as
// consecutive intervals, from the paths it is set on. It changes only
// where one of their runs begins or ends: at the path and past it, and,
// for a Filesystem path or a Bucket key ending in /, at the paths below
// it and past them. So each run between two such places has its first
// path's value, as the walk up its ancestors finds it, and runs of one
// value join.
func (tags *storageTags) intervals(key string, paths []string) []tagInterval {
	bounds := make([]string, 1, 1+4*len(paths))
	for _, path := range paths {
		bounds = append(bounds, path, path+"\x00")
		if under := storage.PrefixUnder(tags.resourceType, path); path != "" && under != nil {
			lower, upper := prefixRange(*under)
			bounds = append(bounds, lower, upper)
		}
	}
	slices.Sort(bounds)
	bounds = slices.Compact(bounds)

	var intervals []tagInterval
	for index, low := range bounds {
		high := ""
		if index+1 < len(bounds) {
			high = bounds[index+1]
		}
		value, set := tags.value(low, key)
		if last := len(intervals) - 1; last >= 0 && intervals[last].Set == set && intervals[last].Value == value {
			intervals[last].High = high
			continue
		}
		intervals = append(intervals, tagInterval{Low: low, High: high, Value: value, Set: set})
	}

	return intervals
}

// spans are the runs of the path order whose effective values meet
// filter, in order; false when SQL should not select them: when one of
// its keys has more than maxTagSpans rows that can meet it, whose
// intervals would cost more to find than a walk up each path's
// ancestors, or when the runs are more than maxTagSpans.
func (tags *storageTags) spans(filter effectiveTagFilter) ([]tagInterval, bool) {
	tagged := make([][]string, len(filter))
	for index, requested := range filter {
		var few bool
		if tagged[index], few = tags.tagged(requested.Key, maxTagSpans, func(value string) bool { return requested.Missing || requested.Meets(value, true) }); !few {
			return nil, false
		}
	}

	spans := []tagInterval{{}}
	for index, requested := range filter {
		var meets []tagInterval
		for _, interval := range tags.intervals(requested.Key, tagged[index]) {
			if requested.Meets(interval.Value, interval.Set) {
				meets = appendSpan(meets, interval)
			}
		}
		spans = intersectSpans(spans, meets)
		if len(spans) > maxTagSpans {
			return nil, false
		}
	}

	return spans, true
}

// tagValueRuns are the runs of the path order where a key's effective
// value is key's, or, unless key.found, where it has none.
type tagValueRuns struct {
	key  tagSorted
	runs []tagInterval
}

// valueRuns are the runs of each value of key, set on paths, in the
// order of a sort by tag, the runs with no value last; false when the key
// has more than maxTagSpans intervals.
func (tags *storageTags) valueRuns(key string, paths []string, descending bool) ([]tagValueRuns, bool) {
	intervals := tags.intervals(key, paths)
	if len(intervals) > maxTagSpans {
		return nil, false
	}

	byValue := map[tagInterval]int{}
	var result []tagValueRuns
	for _, interval := range intervals {
		group := tagInterval{Value: interval.Value, Set: interval.Set}
		index, seen := byValue[group]
		if !seen {
			index = len(result)
			byValue[group] = index
			result = append(result, tagValueRuns{key: tagSorted{value: storage.NewTagOrder(interval.Value), found: interval.Set}})
		}
		result[index].runs = appendSpan(result[index].runs, interval)
	}
	slices.SortFunc(result, func(left, right tagValueRuns) int { return compareTagSorted(left.key, right.key, descending) })

	return result, true
}

// intersectSpans is the runs both of two lists of runs in order hold.
func intersectSpans(left, right []tagInterval) []tagInterval {
	var result []tagInterval
	for len(left) > 0 && len(right) > 0 {
		low := max(left[0].Low, right[0].Low)
		high := left[0].High
		if compareEnds(right[0].High, high) < 0 {
			high = right[0].High
		}
		if high == "" || high > low {
			result = appendSpan(result, tagInterval{Low: low, High: high})
		}
		if compareEnds(left[0].High, high) == 0 {
			left = left[1:]
		}
		if compareEnds(right[0].High, high) == 0 {
			right = right[1:]
		}
	}

	return result
}

// appendSpan adds a run to runs in order, joining it to the last when
// they meet.
func appendSpan(spans []tagInterval, span tagInterval) []tagInterval {
	span.Value, span.Set = "", false
	if last := len(spans) - 1; last >= 0 && spans[last].High == span.Low {
		spans[last].High = span.High
		return spans
	}

	return append(spans, span)
}

// appendTagSpans keeps the storage's rows in spans, each by a range of
// the paths index.
func appendTagSpans(statement *strings.Builder, arguments *[]any, storagePK int64, spans []tagInterval) {
	runs := make([][2]any, len(spans))
	for index, span := range spans {
		runs[index] = [2]any{span.Low, runEnd(span.High)}
	}
	statement.WriteString(`
    AND paths.path IN (
      SELECT spanned.path
      FROM json_each(?) AS span
      CROSS JOIN paths AS spanned
        ON spanned.storage_pk = ?
        AND spanned.path >= span.value ->> 0
        AND spanned.path < coalesce(span.value ->> 1, x'')
    )`)
	*arguments = append(*arguments, jsonArgument(runs), storagePK)
}

// runEnd is the end of a run as a statement's runs carry it: null for the
// end of the order, which the statement reads as the empty blob, past
// every text.
func runEnd(high string) any {
	if high == "" {
		return nil
	}

	return high
}

// tagsInSQL lets SQL select a request's effective and missing tags,
// when it has no condition Go checks: each storage's runs of the path
// order that meet them become a condition of its own, and the request
// loses its tags. A storage none of whose paths can meet them is left
// out. When a storage has more than maxTagSpans runs, the request is
// kept, and each storage carries the tags read, for Go to match.
func tagsInSQL(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, extraKeys ...string) ([]selectedStorage, storage.PathQuery, error) {
	if len(request.Tags)+len(request.Filter.TagsMissing) == 0 || storage.UnselectedCondition(request.Filter.Condition) != nil {
		return resources, request, nil
	}

	filter := storage.TagConditions(request.Tags, request.Filter.TagsMissing)
	keys := loadedTagKeys(request, extraKeys...)
	read := make([]selectedStorage, len(resources))
	spanned := make([]selectedStorage, 0, len(resources))
	inSQL := true
	for index, resource := range resources {
		tags, err := resource.readTags(ctx, tx, keys, request.Filter)
		if err != nil {
			return nil, storage.PathQuery{}, err
		}
		resource.tags = tags
		read[index] = resource
		if !inSQL {
			continue
		}
		resource.spans, inSQL = tags.spans(filter)
		if len(resource.spans) > 0 {
			spanned = append(spanned, resource)
		}
	}
	if !inSQL {
		return read, request, nil
	}

	request.Tags, request.Filter.TagsMissing = nil, nil
	return spanned, request, nil
}
