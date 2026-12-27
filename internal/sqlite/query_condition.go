// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// matchesInGo reports whether some of the request's conditions are checked
// in Go over the rows SQL selects: effective and missing tags, which SQL
// could only find by reading every tag of their key for each row, and a
// PathCondition SQL does not check whole. Every read of matching rows
// takes this path when it holds.
func matchesInGo(request storage.PathQuery) bool {
	return len(request.Tags) > 0 || len(request.Filter.TagsMissing) > 0 || storage.UnselectedCondition(request.Filter.Condition) != nil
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
// row's own value of each attribute key the condition reads, and the
// row's facts when the condition reads them; then, with order, the key of
// that value sort.
type candidateColumns struct {
	condition storage.PathCondition
	order     *sortOrder
}

// candidateValues are one row's values of its candidateColumns.
type candidateValues struct {
	attributes []sql.NullString
	facts      factColumns
	sortKey    any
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
	if columns.order != nil {
		statement.WriteString(",\n  ")
		columns.order.appendKey(statement, arguments)
	}
}

// destinations are where a row's columns are scanned into values.
func (columns candidateColumns) destinations(values *candidateValues) []any {
	var destinations []any
	if columns.attributes() {
		values.attributes = make([]sql.NullString, len(columns.condition.AttributeKeys()))
		for index := range values.attributes {
			destinations = append(destinations, &values.attributes[index])
		}
	}
	if columns.facts() {
		destinations = append(destinations, values.facts.destinations()...)
	}
	if columns.order != nil {
		destinations = append(destinations, &values.sortKey)
	}

	return destinations
}

// appendConditionAttributes writes the selected columns of a candidate
// cursor that hold the row's own value of each key condition reads, encoded
// as one canonical JSON value for Go evaluation via storage.DecodeAttributeValue.
func appendConditionAttributes(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	for _, key := range condition.AttributeKeys() {
		statement.WriteString(`,
  (
    SELECT CASE
      WHEN count(*) = 0 THEN NULL
      WHEN min(attribute.kind) <> max(attribute.kind) THEN '!'
      WHEN min(attribute.kind) = 'm' THEN json_group_array(attribute.value)
      WHEN min(attribute.kind) = 's' THEN json_quote(min(attribute.value))
      ELSE min(attribute.value)
    END
    FROM path_attributes AS attribute
    WHERE attribute.path_pk = paths.path_pk
      AND attribute.key = ?
  )`)
		*arguments = append(*arguments, key)
	}
}

// appendAttributeConjuncts keeps the rows that meet each attribute test
// the filter's condition implies, using Option C's covering B-tree indexes.
func appendAttributeConjuncts(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	if condition == nil {
		return
	}
	terms, _ := condition.AttributeConjuncts()
	for _, term := range terms {
		statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?`)
		*arguments = append(*arguments, term.Key)
		appendAttributeTest(statement, arguments, term)
		statement.WriteString("\n    )")
	}
}

// appendAttributeTest writes what term asks of an attribute's value, as
// the condition's leaf compares it: a value of another type never meets
// it.
func appendAttributeTest(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	if term.Operator != "" {
		switch bound := term.Bound.(type) {
		case float64:
			if math.IsInf(bound, 0) || math.IsNaN(bound) {
				statement.WriteString("\n        AND 0")
				return
			}
			if bound == 0 {
				bound = 0
			}
			statement.WriteString("\n        AND attribute.kind = 'n' AND attribute.num IS NOT NULL AND attribute.num " + comparisonOperator(term.Operator) + " ?")
			*arguments = append(*arguments, bound)
		case string:
			statement.WriteString("\n        AND attribute.kind IN ('s', 'm') AND attribute.value " + comparisonOperator(term.Operator) + " ?")
			*arguments = append(*arguments, bound)
		default:
			panic("sqlite: an attribute bound is neither a number nor text")
		}
		return
	}
	if len(term.Values)+len(term.Globs) == 0 {
		return
	}

	var tests []string
	numbers, texts := []float64{}, []string{}
	for _, value := range term.Values {
		switch value := value.(type) {
		case bool:
			tests = append(tests, "(attribute.kind = 'b' AND attribute.value = '"+strconv.FormatBool(value)+"')")
		case float64:
			if !math.IsInf(value, 0) && !math.IsNaN(value) {
				if value == 0 {
					value = 0
				}
				numbers = append(numbers, value)
			}
		case string:
			texts = append(texts, value)
		default:
			panic("sqlite: an attribute value is neither a number, text nor a boolean")
		}
	}
	if len(numbers) > 0 {
		tests = append(tests, "(attribute.kind = 'n' AND attribute.num IS NOT NULL AND attribute.num IN (SELECT value FROM json_each(?)))")
		*arguments = append(*arguments, jsonArgument(numbers))
	}
	if len(texts) > 0 {
		tests = append(tests, "(attribute.kind IN ('s', 'm') AND attribute.value IN (SELECT value FROM json_each(?)))")
		*arguments = append(*arguments, jsonArgument(texts))
	}
	if len(term.Globs) > 0 {
		patterns := make([]string, len(term.Globs))
		for index, parts := range term.Globs {
			patterns[index] = globPattern(parts)
		}
		tests = append(tests, "(attribute.kind IN ('s', 'm') AND EXISTS (SELECT 1 FROM json_each(?) AS pattern WHERE attribute.value GLOB pattern.value))")
		*arguments = append(*arguments, jsonArgument(patterns))
	}
	if len(tests) == 0 {
		tests = append(tests, "FALSE")
	}
	statement.WriteString("\n        AND (" + strings.Join(tests, " OR ") + ")")
}

// comparisonOperator is the SQL of a comparison's operator.
func comparisonOperator(operator string) string {
	switch operator {
	case ">", ">=", "<", "<=":
		return operator
	}
	panic("sqlite: an attribute comparison's operator is not one of >, >=, < and <=")
}

// globEscaper writes text that GLOB reads literally.
var globEscaper = strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]")

// globPattern is the GLOB pattern of a glob's parts: each literal, any
// text between them.
func globPattern(parts []string) string {
	escaped := make([]string, len(parts))
	for index, part := range parts {
		escaped[index] = globEscaper.Replace(part)
	}

	return strings.Join(escaped, "*")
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
  observed_kind,
  observation_coverage,
  registration_method`)
}

// factColumns are the columns appendConditionFacts writes, as scanned.
type factColumns struct {
	shownBytes, sizeBytes, allocatedBytes, fileCount sql.NullInt64
	modifiedAt, observedAt                           sql.NullString
	registeredAt                                     string
	kind, coverage                                   sql.NullString
	registrationMethod                               string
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
		&columns.registrationMethod,
	}
}

// pathFacts reads the columns as the row's facts, its refresh state from
// kind and coverage as observedStateConditions tells the four apart.
func (columns *factColumns) pathFacts() (*storage.PathFacts, error) {
	facts := &storage.PathFacts{
		ShownBytes:         int64Pointer(columns.shownBytes),
		SizeBytes:          int64Pointer(columns.sizeBytes),
		AllocatedBytes:     int64Pointer(columns.allocatedBytes),
		FileCount:          int64Pointer(columns.fileCount),
		RegistrationMethod: storage.RegistrationMethod(columns.registrationMethod),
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

	facts.Refresh = storage.ObservedStateOf(observation.Kind(columns.kind.String), observation.Coverage(columns.coverage.String))

	return facts, nil
}

// conditionHolds reports whether the row at path meets condition, given
// the tags loaded for it in direct, which hold its direct tags and from
// which its effective ones are found, and its candidate columns; nil
// holds for every row. Its only error is a column that does not decode.
func conditionHolds(condition storage.PathCondition, path string, tags *storageTags, values *candidateValues) (bool, error) {
	if condition == nil {
		return true, nil
	}
	row, err := conditionRow(condition, path, tags, values)
	if err != nil {
		return false, err
	}

	return condition.Matches(row), nil
}

// conditionRow is what condition reads of the row at path, as
// conditionHolds reads it.
func conditionRow(condition storage.PathCondition, path string, tags *storageTags, values *candidateValues) (storage.ConditionRow, error) {
	row := storage.ConditionRow{Path: path}
	if keys := condition.TagKeys(); len(keys) > 0 {
		row.Tags = make(map[string]string, len(keys))
		for _, key := range keys {
			if value, found := tags.value(path, key); found {
				row.Tags[key] = value
			}
		}
	}
	if keys := condition.DirectTagKeys(); len(keys) > 0 {
		row.DirectTags = make(map[string]string, len(keys))
		for _, key := range keys {
			if value, set := tags.direct[path][key]; set {
				row.DirectTags[key] = value
			}
		}
	}
	for index, stored := range values.attributes {
		if stored.Valid {
			key := condition.AttributeKeys()[index]
			value, err := storage.DecodeAttributeValue(stored.String)
			if err != nil {
				return storage.ConditionRow{}, fmt.Errorf("attribute %q of %q: %w", key, path, err)
			}
			if num, isNumber := value.(json.Number); isNumber {
				f, err := num.Float64()
				if err != nil {
					return storage.ConditionRow{}, fmt.Errorf("attribute %q of %q: %w", key, path, err)
				}
				value = f
			}
			if row.Attributes == nil {
				row.Attributes = make(map[string]any, len(values.attributes))
			}
			row.Attributes[key] = value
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
