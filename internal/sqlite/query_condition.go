// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// matchesInGo reports whether some of the request's conditions are checked
// in Go over the rows SQL selects: effective and missing tags, which SQL
// could only find by reading every tag of their key for each row, and a
// PathCondition SQL does not check whole. Every read of matching rows
// takes this path when it holds.
func matchesInGo(request storage.PathQuery) bool {
	return len(request.Tags) > 0 || len(request.Filter.TagsMissing) > 0 || goCondition(request.Filter.Condition) != nil
}

// goCondition is the condition Go checks on the rows SQL selects: none
// when SQL checks all of it, as its attribute conjuncts.
func goCondition(condition storage.PathCondition) storage.PathCondition {
	if condition == nil {
		return nil
	}
	if _, whole := condition.AttributeConjuncts(); whole {
		return nil
	}

	return condition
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
// cursor that hold the row's own value of each key condition reads, as
// its JSON text. Each is a primary-key read for each candidate.
func appendConditionAttributes(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	for _, key := range condition.AttributeKeys() {
		statement.WriteString(`,
  (
    SELECT attribute.value_json
    FROM path_attributes AS attribute
    WHERE attribute.storage_pk = paths.storage_pk
      AND attribute.path = paths.path
      AND attribute.key = ?
  )`)
		*arguments = append(*arguments, key)
	}
}

// appendAttributeConjuncts keeps the rows that meet each attribute test
// the filter's condition implies. The rows of the storage that meet one
// are one uncorrelated set, read once. Each test admits exactly what the
// condition's leaf does, as values are stored: a number as the float64
// it was given as, and text with no U+0000.
func appendAttributeConjuncts(statement *strings.Builder, arguments *[]any, storagePK int64, condition storage.PathCondition) {
	if condition == nil {
		return
	}
	terms, _ := condition.AttributeConjuncts()
	for _, term := range terms {
		statement.WriteString(`
    AND paths.path IN (
      SELECT attribute.path
      FROM path_attributes AS attribute
      WHERE attribute.storage_pk = ?
        AND attribute.key = ?`)
		*arguments = append(*arguments, storagePK, term.Key)
		appendAttributeTest(statement, arguments, term)
		statement.WriteString("\n    )")
	}
}

// attributeValue and attributeType read an attribute's stored value.
const (
	attributeValue = "json_extract(attribute.value_json, '$')"
	attributeType  = "json_type(attribute.value_json)"
)

// appendAttributeTest writes what term asks of an attribute's value, as
// the condition's leaf compares it: a value of another type never meets
// it. The values of a list are bound as one set of each kind, so a long
// list stays one shallow expression.
func appendAttributeTest(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	if term.Operator != "" {
		statement.WriteString("\n        AND " + typeTest(term.Bound) + " AND " + attributeValue + " " + comparisonOperator(term.Operator) + " ?")
		*arguments = append(*arguments, term.Bound)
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
			tests = append(tests, attributeType+" = '"+strconv.FormatBool(value)+"'")
		case float64:
			if !math.IsInf(value, 0) && !math.IsNaN(value) {
				numbers = append(numbers, value)
			}
		case string:
			texts = append(texts, value)
		default:
			panic("sqlite: an attribute value is neither a number, text nor a boolean")
		}
	}
	inSet := " AND " + attributeValue + " IN (SELECT value FROM json_each(?)))"
	if len(numbers) > 0 {
		tests = append(tests, "("+typeTest(0.0)+inSet)
		*arguments = append(*arguments, jsonArgument(numbers))
	}
	if len(texts) > 0 {
		tests = append(tests, "("+typeTest("")+inSet)
		*arguments = append(*arguments, jsonArgument(texts))
	}
	if len(term.Globs) > 0 {
		patterns := make([]string, len(term.Globs))
		for index, parts := range term.Globs {
			patterns[index] = globPattern(parts)
		}
		tests = append(tests, "("+typeTest("")+" AND EXISTS (SELECT 1 FROM json_each(?) AS pattern WHERE "+attributeValue+" GLOB pattern.value))")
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

// typeTest admits the stored values of value's type: a number for a
// float64, and text for a string.
func typeTest(value any) string {
	switch value.(type) {
	case float64:
		return attributeType + " IN ('integer', 'real')"
	case string:
		return attributeType + " = 'text'"
	}
	panic("sqlite: an attribute bound is neither a number nor text")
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
  kind,
  coverage,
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
			value, err := decodeAttribute(stored.String)
			if err != nil {
				return storage.ConditionRow{}, fmt.Errorf("attribute %q of %q: %w", key, path, err)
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

// decodeAttribute is a stored attribute value as JSON decodes it: text,
// true, false or a number, which the schema requires it to be.
func decodeAttribute(stored string) (any, error) {
	switch stored {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if strings.HasPrefix(stored, `"`) {
		var text string
		if json.Unmarshal([]byte(stored), &text) != nil {
			return nil, errors.New("database contains invalid attribute text")
		}
		return text, nil
	}
	number, err := strconv.ParseFloat(stored, 64)
	if err != nil {
		return nil, errors.New("database contains invalid attribute number")
	}

	return number, nil
}
