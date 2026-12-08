// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// matchesInGo reports whether some of the request's conditions are checked
// in Go over the rows SQL selects: effective and missing tags, which SQL
// could only find by reading every tag of their key for each row, and a
// PathCondition, whatever fields it reads. Every read of matching rows takes this path when it holds.
func matchesInGo(request storage.PathQuery) bool {
	return len(request.Tags) > 0 || len(request.Filter.TagsMissing) > 0 || request.Filter.Condition != nil
}

// loadedTagKeys is each tag key a read of the request's matching rows
// loads, sorted and once each: those its tag conditions and its
// PathCondition read, effective or direct, and extra.
func loadedTagKeys(request storage.PathQuery, extra ...string) []string {
	keys := slices.Concat(slices.Collect(maps.Keys(request.Tags)), request.Filter.TagsMissing, extra)
	if condition := request.Filter.Condition; condition != nil {
		keys = append(keys, slices.Concat(condition.TagKeys(), condition.DirectTagKeys())...)
	}
	slices.Sort(keys)

	return slices.Compact(keys)
}

// candidateColumns are the columns a cursor of candidate rows selects
// after its own, for the PathCondition checked in Go over its rows: the
// row's own attributes of the keys the condition reads, as one JSON
// object, and the row's facts when the condition reads them.
type candidateColumns struct {
	condition storage.PathCondition
}

// candidateValues are one row's values of its candidateColumns.
type candidateValues struct {
	attributes sql.NullString
	facts      factColumns
}

// attributes reports whether the columns carry the row's attributes.
func (columns candidateColumns) attributes() bool {
	return columns.condition != nil && len(columns.condition.AttributeKeys()) > 0
}

// facts reports whether the columns carry the row's facts.
func (columns candidateColumns) facts() bool {
	return columns.condition != nil && columns.condition.ReadsFacts()
}

// write writes the selected columns, each after a comma.
func (columns candidateColumns) write(statement *strings.Builder, arguments *[]any) {
	if columns.attributes() {
		appendConditionAttributes(statement, arguments, columns.condition)
	}
	if columns.facts() {
		appendConditionFacts(statement)
	}
}

// destinations are where a row's columns are scanned into values.
func (columns candidateColumns) destinations(values *candidateValues) []any {
	var destinations []any
	if columns.attributes() {
		destinations = append(destinations, &values.attributes)
	}
	if columns.facts() {
		destinations = append(destinations, values.facts.destinations()...)
	}

	return destinations
}

// appendConditionAttributes writes the selected column of a candidate
// cursor that holds, as one JSON object, the row's own attributes of the
// keys condition reads. It is a primary-key read for each candidate.
func appendConditionAttributes(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	statement.WriteString(`,
  (
    SELECT json_group_object(attribute.key, json(attribute.value_json))
    FROM path_attributes AS attribute
    WHERE attribute.storage_pk = paths.storage_pk
      AND attribute.path = paths.path
      AND attribute.key IN (SELECT value FROM json_each(?))
  )`)
	*arguments = append(*arguments, jsonArgument(condition.AttributeKeys()))
}

// appendConditionFacts writes the selected columns of a candidate cursor
// that hold the row's facts, by the expressions the filter's members
// compare, so a condition and a member on one field read the same value.
func appendConditionFacts(statement *strings.Builder) {
	statement.WriteString(`,
  ` + shownBytesExpression + `,
  ` + sizeBytesExpression + `,
  ` + allocatedBytesExpression + `,
  ` + fileCountExpression + `,
  ` + modifiedSortExpression + `,
  observed_at,
  registered_at,
  kind,
  coverage`)
}

// factColumns are the columns appendConditionFacts writes, as scanned.
type factColumns struct {
	shownBytes, sizeBytes, allocatedBytes, fileCount sql.NullInt64
	modifiedAt, observedAt                           sql.NullString
	registeredAt                                     string
	kind, coverage                                   sql.NullString
}

func (columns *factColumns) destinations() []any {
	return []any{
		&columns.shownBytes,
		&columns.sizeBytes,
		&columns.allocatedBytes,
		&columns.fileCount,
		&columns.modifiedAt,
		&columns.observedAt,
		&columns.registeredAt,
		&columns.kind,
		&columns.coverage,
	}
}

// pathFacts reads the columns as the row's facts, its refresh state from
// kind and coverage as observedStateConditions tells the four apart.
func (columns *factColumns) pathFacts() (*storage.PathFacts, error) {
	facts := &storage.PathFacts{
		ShownBytes:     int64Pointer(columns.shownBytes),
		SizeBytes:      int64Pointer(columns.sizeBytes),
		AllocatedBytes: int64Pointer(columns.allocatedBytes),
		FileCount:      int64Pointer(columns.fileCount),
	}
	var err error
	if facts.ModifiedAt, err = parseStoredTime(nullStringValue(columns.modifiedAt)); err != nil {
		return nil, fmt.Errorf("parse modified time: %w", err)
	}
	if facts.RefreshedAt, err = parseStoredTime(nullStringValue(columns.observedAt)); err != nil {
		return nil, fmt.Errorf("parse observed time: %w", err)
	}
	if facts.RegisteredAt, err = time.Parse(time.RFC3339Nano, columns.registeredAt); err != nil {
		return nil, fmt.Errorf("parse registered time: %w", err)
	}

	switch {
	case !columns.kind.Valid:
		facts.Refresh = storage.ObservedNever
	case columns.kind.String == "absent":
		facts.Refresh = storage.ObservedAbsent
	case columns.coverage.String == "truncated":
		facts.Refresh = storage.ObservedTruncated
	default:
		facts.Refresh = storage.ObservedFull
	}

	return facts, nil
}

// conditionHolds reports whether the row at path meets condition, given
// the tags loaded for it in direct, which hold its direct tags and from
// which its effective ones are found, and its candidate columns; nil
// holds for every row. Its only error is a column that does not decode.
func conditionHolds(condition storage.PathCondition, resourceType extid.Type, path string, direct directTagIndex, values *candidateValues) (bool, error) {
	if condition == nil {
		return true, nil
	}
	row, err := conditionRow(condition, resourceType, path, direct, values)
	if err != nil {
		return false, err
	}

	return condition.Matches(row), nil
}

// conditionRow is what condition reads of the row at path, as
// conditionHolds reads it.
func conditionRow(condition storage.PathCondition, resourceType extid.Type, path string, direct directTagIndex, values *candidateValues) (storage.ConditionRow, error) {
	row := storage.ConditionRow{Path: path}
	if keys := condition.TagKeys(); len(keys) > 0 {
		row.Tags = make(map[string]string, len(keys))
		for _, key := range keys {
			if value, found := effectiveTagValue(resourceType, path, direct, key); found {
				row.Tags[key] = value
			}
		}
	}
	if keys := condition.DirectTagKeys(); len(keys) > 0 {
		row.DirectTags = make(map[string]string, len(keys))
		for _, key := range keys {
			if value, set := direct[path][key]; set {
				row.DirectTags[key] = value
			}
		}
	}
	// A row with none of the keys carries the empty object, or null.
	if values.attributes.Valid && values.attributes.String != "{}" {
		if err := json.Unmarshal([]byte(values.attributes.String), &row.Attributes); err != nil {
			return storage.ConditionRow{}, fmt.Errorf("decode attributes of %q: %w", path, err)
		}
	}
	if condition.ReadsFacts() {
		facts, err := values.facts.pathFacts()
		if err != nil {
			return storage.ConditionRow{}, fmt.Errorf("facts of %q: %w", path, err)
		}
		row.Facts = facts
	}

	return row, nil
}
