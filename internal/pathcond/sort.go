// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// PathQuerySortField selects the primary storage-query ordering key.
type PathQuerySortField string

const (
	// PathQuerySortPath orders by storage ID and path.
	PathQuerySortPath PathQuerySortField = "path"
	// PathQuerySortRegisteredAt orders by registration time, with nulls last.
	PathQuerySortRegisteredAt PathQuerySortField = "registered_at"
	// PathQuerySortSize orders by kind-governed bytes (a Filesystem's space on disk): inclusive stats
	// bytes for a navigable path, exact bytes for a file or object, and null
	// for every other or unobserved kind.
	PathQuerySortSize PathQuerySortField = "size"
	// PathQuerySortStatsCount orders by inclusive stats count, null when the row
	// has no stats.
	PathQuerySortStatsCount PathQuerySortField = "stats.count"
	// PathQuerySortObservedAt orders by retained observation time, null when
	// unobserved.
	PathQuerySortObservedAt PathQuerySortField = "observed_at"
	// PathQuerySortModifiedAt orders by kind-governed newest source modification
	// time: inclusive stats time for a navigable path, exact time for a file
	// or object, and null for every other kind or unknown time.
	PathQuerySortModifiedAt PathQuerySortField = "modified_at"
	// PathQuerySortSizeBytes orders by the sum of lengths: the entry's for a
	// file or object, the subtree's for any other kind, null without one.
	PathQuerySortSizeBytes PathQuerySortField = "size_bytes"
	// PathQuerySortAllocatedBytes orders by the observation's space on
	// disk, null for a Bucket's paths.
	PathQuerySortAllocatedBytes PathQuerySortField = "allocated_bytes"
	// PathQuerySortShownBytes orders by the figure a path is shown by:
	// space on disk on a Filesystem, length on a Bucket.
	PathQuerySortShownBytes PathQuerySortField = "shown_bytes"
	// PathQuerySortFileCount orders by 1 for a file or object and the
	// subtree's file count for any other kind, null without one.
	PathQuerySortFileCount PathQuerySortField = "file_count"
	// PathQuerySortAttribute orders by the value of the attribute
	// the query's sort key (storage.PathQuery.SortKey) names: numbers by value before strings by
	// bytes, a boolean as the string true or false, null without one.
	PathQuerySortAttribute PathQuerySortField = "attribute"
	// PathQuerySortTag orders by the effective value of the tag the sort key names,
	// as TagOrder.Compare does, null when no value of it applies.
	PathQuerySortTag PathQuerySortField = "tag"
)

// IsInstant reports whether field orders rows by a timestamp
// (registered_at, observed_at, or modified_at).
func (field PathQuerySortField) IsInstant() bool {
	switch field {
	case PathQuerySortRegisteredAt, PathQuerySortObservedAt, PathQuerySortModifiedAt:
		return true
	default:
		return false
	}
}

// IsNumber reports whether field orders rows by an integer figure.
func (field PathQuerySortField) IsNumber() bool {
	switch field {
	case PathQuerySortSize,
		PathQuerySortStatsCount,
		PathQuerySortSizeBytes,
		PathQuerySortAllocatedBytes,
		PathQuerySortShownBytes,
		PathQuerySortFileCount:
		return true
	default:
		return false
	}
}

// PathQuerySortKey is one row's primary ordering value for a value-sorted query.
// Time and Number hold measured values.
// A nil Time or Number for the corresponding sort means an unknown value.
// Value is an attribute sort's float64 or string value, or a tag sort's
// string value, nil for none.
type PathQuerySortKey struct {
	Time   *time.Time
	Number *int64
	Value  any
}

// SortKeyValue extracts the typed comparison value from key for field,
// returning (nil, false) when the key is absent:
//   - instant fields: time.Time
//   - number fields: int64
//   - PathQuerySortAttribute: float64, int64, or string
//   - PathQuerySortTag: TagOrder
func SortKeyValue(field PathQuerySortField, key PathQuerySortKey) (any, bool) {
	switch {
	case field == PathQuerySortAttribute:
		if key.Value == nil {
			return nil, false
		}
		return key.Value, true
	case field == PathQuerySortTag:
		text, ok := key.Value.(string)
		if !ok {
			return nil, false
		}
		return NewTagOrder(text), true
	case field.IsNumber():
		if key.Number == nil {
			return nil, false
		}
		return *key.Number, true
	case field.IsInstant():
		if key.Time == nil {
			return nil, false
		}
		return *key.Time, true
	default:
		return nil, false
	}
}

// SortKeyFromValue converts a decoded sort value for field into a
// PathQuerySortKey. A nil value produces the zero (null) key.
//
// Accepted non-nil types by field:
//   - PathQuerySortAttribute: float64, int64 (converted to float64), json.Number,
//     string, []byte, or a non-empty string set ([]string or []any of strings,
//     selecting its lexicographically smallest member for both ASC and DESC)
//   - PathQuerySortTag: TagOrder, string, or []byte
//   - number fields: int64
//   - instant fields: time.Time
func SortKeyFromValue(field PathQuerySortField, raw any) (PathQuerySortKey, error) {
	if raw == nil {
		return PathQuerySortKey{}, nil
	}
	switch {
	case field == PathQuerySortAttribute:
		switch value := raw.(type) {
		case int64:
			return PathQuerySortKey{Value: float64(value)}, nil
		case float64:
			return PathQuerySortKey{Value: value}, nil
		case json.Number:
			n, err := value.Float64()
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return PathQuerySortKey{}, fmt.Errorf("invalid numeric attribute sort value %q", value)
			}
			return PathQuerySortKey{Value: n}, nil
		case string:
			return PathQuerySortKey{Value: value}, nil
		case []byte:
			return PathQuerySortKey{Value: string(value)}, nil
		case []string:
			if len(value) == 0 {
				return PathQuerySortKey{}, fmt.Errorf("invalid empty string-set attribute sort value")
			}
			return PathQuerySortKey{Value: slices.Min(value)}, nil
		case []any:
			if len(value) == 0 {
				return PathQuerySortKey{}, fmt.Errorf("invalid empty string-set attribute sort value")
			}
			smallest, ok := value[0].(string)
			if !ok {
				return PathQuerySortKey{}, fmt.Errorf("invalid string-set attribute sort element %T", value[0])
			}
			for _, elem := range value[1:] {
				text, ok := elem.(string)
				if !ok {
					return PathQuerySortKey{}, fmt.Errorf("invalid string-set attribute sort element %T", elem)
				}
				if text < smallest {
					smallest = text
				}
			}
			return PathQuerySortKey{Value: smallest}, nil
		default:
			return PathQuerySortKey{}, fmt.Errorf("invalid attribute sort value %T", raw)
		}
	case field == PathQuerySortTag:
		switch value := raw.(type) {
		case TagOrder:
			return PathQuerySortKey{Value: value.Text}, nil
		case string:
			return PathQuerySortKey{Value: value}, nil
		case []byte:
			return PathQuerySortKey{Value: string(value)}, nil
		default:
			return PathQuerySortKey{}, fmt.Errorf("invalid tag sort value %T", raw)
		}
	case field.IsNumber():
		value, ok := raw.(int64)
		if !ok {
			return PathQuerySortKey{}, fmt.Errorf("invalid numeric sort value %T", raw)
		}
		return PathQuerySortKey{Number: &value}, nil
	case field.IsInstant():
		value, ok := raw.(time.Time)
		if !ok {
			return PathQuerySortKey{}, fmt.Errorf("invalid instant sort value %T", raw)
		}
		return PathQuerySortKey{Time: &value}, nil
	default:
		return PathQuerySortKey{}, fmt.Errorf("unsupported sort field %q", field)
	}
}

// CompareSortValues orders two sort values of the same query-field kind
// ascending (callers must not mix incompatible kinds such as time.Time with
// string, and float64 NaN is not supported since stored JSON attributes cannot
// represent NaN):
//   - TagOrder values by TagOrder.Compare
//   - time.Time values by time.Time.Compare
//   - numbers (int64 and float64, compared exactly without rounding int64)
//     before strings (compared by bytes)
//
// Nil orders after any non-nil value. For descending sorts where nulls must
// stay last, handle nil before negating or use CompareSortedRow.
func CompareSortValues(left, right any) int {
	switch {
	case left == nil && right == nil:
		return 0
	case left == nil:
		return 1
	case right == nil:
		return -1
	}
	if leftTag, ok := left.(TagOrder); ok {
		rightTag, _ := right.(TagOrder)
		return leftTag.Compare(rightTag)
	}
	if leftTime, ok := left.(time.Time); ok {
		rightTime, _ := right.(time.Time)
		return leftTime.Compare(rightTime)
	}

	leftText, leftIsText := left.(string)
	rightText, rightIsText := right.(string)
	switch {
	case leftIsText && rightIsText:
		return strings.Compare(leftText, rightText)
	case leftIsText:
		return 1
	case rightIsText:
		return -1
	}

	leftInteger, leftIsInteger := left.(int64)
	rightInteger, rightIsInteger := right.(int64)
	leftReal, _ := left.(float64)
	rightReal, _ := right.(float64)
	switch {
	case leftIsInteger && rightIsInteger:
		return cmp.Compare(leftInteger, rightInteger)
	case leftIsInteger:
		return -compareRealInteger(rightReal, leftInteger)
	case rightIsInteger:
		return compareRealInteger(leftReal, rightInteger)
	}
	return cmp.Compare(leftReal, rightReal)
}

// compareRealInteger compares a real and an integer exactly, where
// converting the integer to a real could round it.
func compareRealInteger(real float64, integer int64) int {
	switch {
	case real < math.MinInt64:
		return -1
	case real >= -math.MinInt64:
		return 1
	}
	if comparison := cmp.Compare(int64(real), integer); comparison != 0 {
		return comparison
	}

	return cmp.Compare(real, math.Trunc(real))
}

// CompareSortedRow orders two rows of a value or tag sort: by key
// (CompareSortValues) in the requested direction with nil keys last in
// either direction, then by storageOrder ascending, then by path in byte
// order.
func CompareSortedRow(leftKey, rightKey any, descending bool, storageOrder int, leftPath, rightPath string) int {
	switch {
	case leftKey == nil && rightKey != nil:
		return 1
	case leftKey != nil && rightKey == nil:
		return -1
	case leftKey != nil:
		if order := CompareSortValues(leftKey, rightKey); order != 0 {
			if descending {
				return -order
			}
			return order
		}
	}
	if storageOrder != 0 {
		return storageOrder
	}

	return strings.Compare(leftPath, rightPath)
}
