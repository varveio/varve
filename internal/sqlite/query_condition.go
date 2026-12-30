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
	"github.com/varveio/varve/internal/pathcond"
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
// as one canonical JSON value (string, string array, number, or boolean) for
// Go evaluation via storage.DecodeAttributeValue. Each is a PK prefix seek
// on path_attributes(path_pk, key, value).
func appendConditionAttributes(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	for _, key := range condition.AttributeKeys() {
		statement.WriteString(`,
  (
    SELECT CASE
      WHEN count(*) = 0 THEN NULL
      -- Sentinel '!' forces storage.DecodeAttributeValue to fail on corrupt
      -- mixed-kind rows for one (path_pk, key).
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
// the filter's condition implies, using Option C's covering B-tree indexes
// path_attributes_key_value_idx(key, value, kind) and
// path_attributes_key_num_idx(key, num).
func appendAttributeConjuncts(statement *strings.Builder, arguments *[]any, condition storage.PathCondition) {
	if condition == nil {
		return
	}
	terms, _ := condition.AttributeConjuncts()
	for _, term := range terms {
		appendAttributeTermCondition(statement, arguments, term)
	}
}

func appendAttributeTermCondition(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	if term.Lower != nil || term.Upper != nil {
		appendAttributeRangeCondition(statement, arguments, term)
		return
	}

	if term.Operator != "" {
		appendAttributeComparisonCondition(statement, arguments, term)
		return
	}

	if len(term.Values)+len(term.Globs) == 0 {
		if term.Negated {
			statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
    )`)
			*arguments = append(*arguments, term.Key)
			return
		}
		statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
    )`)
		*arguments = append(*arguments, term.Key)
		return
	}

	if term.Negated {
		appendNegatedAttributeValueCondition(statement, arguments, term)
		return
	}

	appendPositiveAttributeValueCondition(statement, arguments, term)
}

// appendAttributeRangeCondition compiles an atomic inclusive range
// (Lower <= v <= Upper) tested against a single path_attributes row, or its
// path-level NOT EXISTS negation when term.Negated is true.
func appendAttributeRangeCondition(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	switch lower := term.Lower.(type) {
	case float64:
		upper, ok := term.Upper.(float64)
		if !ok {
			panic("sqlite: an attribute range mixes bound types")
		}
		if math.IsInf(lower, 0) || math.IsNaN(lower) || math.IsInf(upper, 0) || math.IsNaN(upper) || lower > upper {
			if !term.Negated {
				statement.WriteString("\n    AND 0")
			}
			return
		}
		if lower == 0 {
			lower = 0
		}
		if upper == 0 {
			upper = 0
		}
		if term.Negated {
			statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num >= ?
        AND attribute.num <= ?
    )`)
		} else {
			statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num >= ?
        AND attribute.num <= ?
    )`)
		}
		*arguments = append(*arguments, term.Key, lower, upper)
	case string:
		upper, ok := term.Upper.(string)
		if !ok {
			panic("sqlite: an attribute range mixes bound types")
		}
		if lower > upper {
			if !term.Negated {
				statement.WriteString("\n    AND 0")
			}
			return
		}
		if term.Negated {
			statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?
        AND attribute.value <= ?
    )`)
		} else {
			statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?
        AND attribute.value <= ?
    )`)
		}
		*arguments = append(*arguments, term.Key, lower, upper)
	default:
		panic("sqlite: an attribute range bound is neither a number nor text")
	}
}

func appendAttributeComparisonCondition(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	switch bound := term.Bound.(type) {
	case float64:
		if math.IsInf(bound, 0) || math.IsNaN(bound) {
			if !term.Negated {
				statement.WriteString("\n    AND 0")
			}
			return
		}
		if bound == 0 {
			bound = 0
		}
		if term.Negated {
			statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num ` + comparisonOperator(term.Operator) + ` ?
    )`)
		} else {
			statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num ` + comparisonOperator(term.Operator) + ` ?
    )`)
		}
		*arguments = append(*arguments, term.Key, bound)
	case string:
		if term.Negated {
			statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value ` + comparisonOperator(term.Operator) + ` ?
    )`)
		} else {
			statement.WriteString(`
    AND paths.path_pk IN (
      SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value ` + comparisonOperator(term.Operator) + ` ?
    )`)
		}
		*arguments = append(*arguments, term.Key, bound)
	default:
		panic("sqlite: an attribute bound is neither a number nor text")
	}
}

func splitAttributeTermValues(values []any) (bools []string, numbers []float64, texts []string) {
	for _, value := range values {
		switch value := value.(type) {
		case bool:
			bools = append(bools, strconv.FormatBool(value))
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
	slices.Sort(bools)
	bools = slices.Compact(bools)
	return bools, numbers, texts
}

// appendNegatedAttributeValueCondition compiles a path-level negated value/glob
// test into one correlated NOT EXISTS over path_attributes(path_pk, key, value),
// matching paths with no satisfying attribute row (including paths missing Key).
func appendNegatedAttributeValueCondition(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	bools, numbers, texts := splitAttributeTermValues(term.Values)

	var predicates []string
	var predArgs []any

	if len(bools) == 1 && len(texts) == 1 && bools[0] == texts[0] {
		predicates = append(predicates, "(attribute.kind IN ('b', 's', 'm') AND attribute.value = ?)")
		predArgs = append(predArgs, bools[0])
	} else {
		if len(bools) == 1 {
			predicates = append(predicates, "(attribute.kind = 'b' AND attribute.value = ?)")
			predArgs = append(predArgs, bools[0])
		} else if len(bools) > 1 {
			predicates = append(predicates, "(attribute.kind = 'b' AND attribute.value IN ('false', 'true'))")
		}

		if len(texts) == 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND attribute.value = ?)")
			predArgs = append(predArgs, texts[0])
		} else if len(texts) > 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND attribute.value IN (SELECT value FROM json_each(?)))")
			predArgs = append(predArgs, jsonArgument(texts))
		}
	}

	if len(numbers) == 1 {
		predicates = append(predicates, "(attribute.kind = 'n' AND attribute.num IS NOT NULL AND attribute.num = ?)")
		predArgs = append(predArgs, numbers[0])
	} else if len(numbers) > 1 {
		predicates = append(predicates, "(attribute.kind = 'n' AND attribute.num IS NOT NULL AND attribute.num IN (SELECT value FROM json_each(?)))")
		predArgs = append(predArgs, jsonArgument(numbers))
	}

	var (
		anyString       bool
		boundedPrefixes [][2]string
		unboundedPrefix []string
		globPatterns    []string
	)
	for _, parts := range term.Globs {
		normalized := pathcond.NormalizeAttributeGlob(parts)
		switch normalized.Kind {
		case pathcond.GlobImpossible:
			continue
		case pathcond.GlobAny:
			anyString = true
		case pathcond.GlobPrefix:
			if normalized.Bounded {
				boundedPrefixes = append(boundedPrefixes, [2]string{normalized.Prefix, normalized.Upper})
			} else {
				unboundedPrefix = append(unboundedPrefix, normalized.Prefix)
			}
		case pathcond.GlobAnchored, pathcond.GlobGeneral:
			globPatterns = append(globPatterns, globPattern(normalized.Parts))
		}
		if anyString {
			break
		}
	}

	if anyString {
		predicates = append(predicates, "attribute.kind IN ('s', 'm')")
	} else {
		if len(boundedPrefixes) == 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND attribute.value >= ? AND attribute.value < ?)")
			predArgs = append(predArgs, boundedPrefixes[0][0], boundedPrefixes[0][1])
		} else if len(boundedPrefixes) > 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND EXISTS (SELECT 1 FROM json_each(?) AS g WHERE attribute.value >= json_extract(g.value, '$[0]') AND attribute.value < json_extract(g.value, '$[1]')))")
			predArgs = append(predArgs, jsonArgument(boundedPrefixes))
		}
		if len(unboundedPrefix) == 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND attribute.value >= ?)")
			predArgs = append(predArgs, unboundedPrefix[0])
		} else if len(unboundedPrefix) > 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND EXISTS (SELECT 1 FROM json_each(?) AS g WHERE attribute.value >= g.value))")
			predArgs = append(predArgs, jsonArgument(unboundedPrefix))
		}
		if len(globPatterns) == 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND attribute.value GLOB ?)")
			predArgs = append(predArgs, globPatterns[0])
		} else if len(globPatterns) > 1 {
			predicates = append(predicates, "(attribute.kind IN ('s', 'm') AND EXISTS (SELECT 1 FROM json_each(?) AS pattern WHERE attribute.value GLOB pattern.value))")
			predArgs = append(predArgs, jsonArgument(globPatterns))
		}
	}

	if len(predicates) == 0 {
		// No value can satisfy the positive predicate, so NOT EXISTS always holds.
		return
	}

	statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM path_attributes AS attribute
      WHERE attribute.path_pk = paths.path_pk
        AND attribute.key = ?
        AND (` + strings.Join(predicates, " OR ") + `)
    )`)
	*arguments = append(*arguments, term.Key)
	*arguments = append(*arguments, predArgs...)
}

func appendPositiveAttributeValueCondition(statement *strings.Builder, arguments *[]any, term storage.AttributeTerm) {
	bools, numbers, texts := splitAttributeTermValues(term.Values)

	var branches []string
	var branchArgs []any

	// Fast path for unquoted boolean literal (@k:true or @k:false): one
	// index probe on path_attributes_key_value_idx(key, value, kind).
	if len(bools) == 1 && len(texts) == 1 && bools[0] == texts[0] {
		branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('b', 's', 'm')
        AND attribute.value = ?`)
		branchArgs = append(branchArgs, term.Key, bools[0])
	} else {
		if len(bools) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'b'
        AND attribute.value = ?`)
			branchArgs = append(branchArgs, term.Key, bools[0])
		} else if len(bools) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'b'
        AND attribute.value IN ('false', 'true')`)
			branchArgs = append(branchArgs, term.Key)
		}

		if len(texts) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value = ?`)
			branchArgs = append(branchArgs, term.Key, texts[0])
		} else if len(texts) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value IN (SELECT value FROM json_each(?))`)
			branchArgs = append(branchArgs, term.Key, jsonArgument(texts))
		}
	}

	if len(numbers) == 1 {
		branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num = ?`)
		branchArgs = append(branchArgs, term.Key, numbers[0])
	} else if len(numbers) > 1 {
		branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind = 'n'
        AND attribute.num IS NOT NULL
        AND attribute.num IN (SELECT value FROM json_each(?))`)
		branchArgs = append(branchArgs, term.Key, jsonArgument(numbers))
	}

	var (
		anyString       bool
		boundedPrefixes [][2]string
		unboundedPrefix []string
		boundedGlobs    [][3]string
		unboundedGlobs  [][2]string
		generalGlobs    []string
	)
	for _, parts := range term.Globs {
		normalized := pathcond.NormalizeAttributeGlob(parts)
		switch normalized.Kind {
		case pathcond.GlobImpossible:
			continue
		case pathcond.GlobAny:
			anyString = true
		case pathcond.GlobPrefix:
			if normalized.Bounded {
				boundedPrefixes = append(boundedPrefixes, [2]string{normalized.Prefix, normalized.Upper})
			} else {
				unboundedPrefix = append(unboundedPrefix, normalized.Prefix)
			}
		case pathcond.GlobAnchored:
			pattern := globPattern(normalized.Parts)
			if normalized.Bounded {
				boundedGlobs = append(boundedGlobs, [3]string{normalized.Prefix, normalized.Upper, pattern})
			} else {
				unboundedGlobs = append(unboundedGlobs, [2]string{normalized.Prefix, pattern})
			}
		case pathcond.GlobGeneral:
			generalGlobs = append(generalGlobs, globPattern(normalized.Parts))
		}
		if anyString {
			break
		}
	}

	if anyString {
		branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')`)
		branchArgs = append(branchArgs, term.Key)
	} else {
		if len(boundedPrefixes) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?
        AND attribute.value < ?`)
			branchArgs = append(branchArgs, term.Key, boundedPrefixes[0][0], boundedPrefixes[0][1])
		} else if len(boundedPrefixes) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM json_each(?) AS g
      CROSS JOIN path_attributes AS attribute
        ON attribute.key = ?
       AND attribute.value >= json_extract(g.value, '$[0]')
       AND attribute.value < json_extract(g.value, '$[1]')
      WHERE attribute.kind IN ('s', 'm')`)
			branchArgs = append(branchArgs, jsonArgument(boundedPrefixes), term.Key)
		}

		if len(unboundedPrefix) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?`)
			branchArgs = append(branchArgs, term.Key, unboundedPrefix[0])
		} else if len(unboundedPrefix) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM json_each(?) AS g
      CROSS JOIN path_attributes AS attribute
        ON attribute.key = ?
       AND attribute.value >= g.value
      WHERE attribute.kind IN ('s', 'm')`)
			branchArgs = append(branchArgs, jsonArgument(unboundedPrefix), term.Key)
		}

		if len(boundedGlobs) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?
        AND attribute.value < ?
        AND attribute.value GLOB ?`)
			branchArgs = append(branchArgs, term.Key, boundedGlobs[0][0], boundedGlobs[0][1], boundedGlobs[0][2])
		} else if len(boundedGlobs) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM json_each(?) AS g
      CROSS JOIN path_attributes AS attribute
        ON attribute.key = ?
       AND attribute.value >= json_extract(g.value, '$[0]')
       AND attribute.value < json_extract(g.value, '$[1]')
      WHERE attribute.kind IN ('s', 'm')
        AND attribute.value GLOB json_extract(g.value, '$[2]')`)
			branchArgs = append(branchArgs, jsonArgument(boundedGlobs), term.Key)
		}

		if len(unboundedGlobs) == 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND attribute.value >= ?
        AND attribute.value GLOB ?`)
			branchArgs = append(branchArgs, term.Key, unboundedGlobs[0][0], unboundedGlobs[0][1])
		} else if len(unboundedGlobs) > 1 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM json_each(?) AS g
      CROSS JOIN path_attributes AS attribute
        ON attribute.key = ?
       AND attribute.value >= json_extract(g.value, '$[0]')
      WHERE attribute.kind IN ('s', 'm')
        AND attribute.value GLOB json_extract(g.value, '$[1]')`)
			branchArgs = append(branchArgs, jsonArgument(unboundedGlobs), term.Key)
		}

		if len(generalGlobs) > 0 {
			branches = append(branches, `SELECT attribute.path_pk
      FROM path_attributes AS attribute
      WHERE attribute.key = ?
        AND attribute.kind IN ('s', 'm')
        AND EXISTS (SELECT 1 FROM json_each(?) AS pattern WHERE attribute.value GLOB pattern.value)`)
			branchArgs = append(branchArgs, term.Key, jsonArgument(generalGlobs))
		}
	}

	if len(branches) == 0 {
		statement.WriteString("\n    AND 0")
		return
	}
	statement.WriteString("\n    AND paths.path_pk IN (\n      " + strings.Join(branches, "\n      UNION\n      ") + "\n    )")
	*arguments = append(*arguments, branchArgs...)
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
// observed_kind and observation_coverage as observedStateConditions tells the
// four apart.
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
