// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/pathcond"
)

// AttributeKind is the stored kind of one row in the unified zero-JSON
// path_attributes table (Option C).
type AttributeKind string

const (
	// AttributeKindString is a scalar string attribute ('s').
	AttributeKindString AttributeKind = "s"
	// AttributeKindNumber is a canonical IEEE-754 numeric attribute ('n').
	AttributeKindNumber AttributeKind = "n"
	// AttributeKindBool is a boolean attribute ('b').
	AttributeKindBool AttributeKind = "b"
	// AttributeKindMember is one member of a string-set attribute ('m').
	AttributeKindMember AttributeKind = "m"
)

// AttributeRow is one zero-JSON row of path_attributes (Option C), shared by
// SQLite and PostgreSQL store adapters.
type AttributeRow struct {
	Key   string
	Kind  AttributeKind
	Value string
	Num   *float64
}

// EncodeAttributeRows encodes one validated key/value pair into Option C
// zero-JSON rows. For numeric attributes, both Value (canonical text) and Num
// (float64) are derived from the same normalized IEEE-754 binary64 value.
func EncodeAttributeRows(key string, val AttributeValue) ([]AttributeRow, error) {
	if err := pathcond.CheckReadKey(key); err != nil {
		return nil, err
	}
	normalized, encoded, err := canonicalAttributeValue(val)
	if err != nil {
		return nil, err
	}

	switch typed := normalized.(type) {
	case string:
		return []AttributeRow{{
			Key:   key,
			Kind:  AttributeKindString,
			Value: typed,
		}}, nil
	case bool:
		text := "false"
		if typed {
			text = "true"
		}
		return []AttributeRow{{
			Key:   key,
			Kind:  AttributeKindBool,
			Value: text,
		}}, nil
	case json.Number:
		num, err := typed.Float64()
		if err != nil {
			return nil, apierr.New(apierr.CodeInvalidRequest, "invalid attribute number", nil)
		}
		if num == 0 {
			num = 0
		}
		return []AttributeRow{{
			Key:   key,
			Kind:  AttributeKindNumber,
			Value: encoded,
			Num:   &num,
		}}, nil
	default:
		return nil, apierr.New(apierr.CodeInvalidRequest, "unsupported attribute value", nil)
	}
}

// DecodeAttributeRows reconstructs an attribute map from Option C rows.
// Singleton string-set rows (kind='m') are preserved as 1-element []string.
// Corrupted rows—such as mixed scalar and set rows for the same key, duplicate
// scalar rows, duplicate members, invalid bool/number/UTF-8 encodings, or
// mismatched kind and num—return an error.
func DecodeAttributeRows(rows []AttributeRow) (map[string]AttributeValue, error) {
	result := make(map[string]AttributeValue)
	if len(rows) == 0 {
		return result, nil
	}

	type keyState struct {
		isSet   bool
		members []string
	}
	states := make(map[string]*keyState)

	for _, row := range rows {
		if row.Key == "" {
			return nil, errors.New("database contains attribute row with empty key")
		}
		if !utf8.ValidString(row.Value) || strings.ContainsRune(row.Value, '\x00') {
			return nil, fmt.Errorf("database contains invalid attribute value for key %q", row.Key)
		}

		state, exists := states[row.Key]
		switch row.Kind {
		case AttributeKindString:
			if row.Num != nil {
				return nil, fmt.Errorf("database contains string attribute %q with non-null num", row.Key)
			}
			if exists {
				return nil, fmt.Errorf("database contains conflicting rows for attribute %q", row.Key)
			}
			states[row.Key] = &keyState{isSet: false}
			result[row.Key] = row.Value

		case AttributeKindBool:
			if row.Num != nil {
				return nil, fmt.Errorf("database contains boolean attribute %q with non-null num", row.Key)
			}
			if exists {
				return nil, fmt.Errorf("database contains conflicting rows for attribute %q", row.Key)
			}
			var b bool
			switch row.Value {
			case "true":
				b = true
			case "false":
				b = false
			default:
				return nil, fmt.Errorf("database contains invalid boolean attribute %q: %q", row.Key, row.Value)
			}
			states[row.Key] = &keyState{isSet: false}
			result[row.Key] = b

		case AttributeKindNumber:
			if row.Num == nil {
				return nil, fmt.Errorf("database contains numeric attribute %q with null num", row.Key)
			}
			if exists {
				return nil, fmt.Errorf("database contains conflicting rows for attribute %q", row.Key)
			}
			canonicalText, err := CanonicalAttributeValue(*row.Num)
			if err != nil {
				return nil, fmt.Errorf("database contains invalid numeric attribute %q: %w", row.Key, err)
			}
			textCanonical, err := CanonicalAttributeValue(json.Number(row.Value))
			if err != nil || textCanonical != canonicalText {
				return nil, fmt.Errorf("database contains mismatched numeric attribute %q (%q vs %v)", row.Key, row.Value, *row.Num)
			}
			states[row.Key] = &keyState{isSet: false}
			result[row.Key] = json.Number(canonicalText)

		case AttributeKindMember:
			if row.Num != nil {
				return nil, fmt.Errorf("database contains set-member attribute %q with non-null num", row.Key)
			}
			if row.Value == "" {
				return nil, fmt.Errorf("database contains empty set-member attribute %q", row.Key)
			}
			if exists {
				if !state.isSet {
					return nil, fmt.Errorf("database contains mixed scalar and set rows for attribute %q", row.Key)
				}
				state.members = append(state.members, row.Value)
			} else {
				states[row.Key] = &keyState{isSet: true, members: []string{row.Value}}
			}

		default:
			return nil, fmt.Errorf("database contains unknown attribute kind %q for key %q", row.Kind, row.Key)
		}
	}

	for key, state := range states {
		if !state.isSet {
			continue
		}
		slices.Sort(state.members)
		for i := 1; i < len(state.members); i++ {
			if state.members[i] == state.members[i-1] {
				return nil, fmt.Errorf("database contains duplicate set member %q for attribute %q", state.members[i], key)
			}
		}
		result[key] = state.members
	}

	return result, nil
}

// CanonicalAttributeValue returns the canonical JSON encoding of one supported
// direct scalar.
func CanonicalAttributeValue(value AttributeValue) (string, error) {
	_, encoded, err := canonicalAttributeValue(value)
	return encoded, err
}

// DecodeAttributeValue is the attribute value a record stores as the JSON
// text encoded: one scalar, a number as json.Number in its canonical form
// however the store writes it.
func DecodeAttributeValue(encoded string) (AttributeValue, error) {
	if !utf8.ValidString(encoded) {
		return nil, errors.New("database contains invalid attribute string")
	}

	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("database contains invalid attribute JSON")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("database contains invalid attribute JSON")
	}
	switch value := value.(type) {
	case string:
		if strings.ContainsRune(value, '\x00') {
			return nil, errors.New("database contains invalid attribute string")
		}
	case bool:
		return value, nil
	case json.Number:
		canonical, err := CanonicalAttributeValue(value)
		if err != nil {
			return nil, errors.New("database contains invalid attribute number")
		}

		return json.Number(canonical), nil
	default:
		return nil, errors.New("database contains non-scalar attribute JSON")
	}
	return value, nil
}

// CanonicalizeAttributes returns a copy whose numeric values use the portable
// IEEE-754 binary64 JSON representation.
func CanonicalizeAttributes(attributes map[string]AttributeValue) (map[string]AttributeValue, error) {
	canonical := make(map[string]AttributeValue, len(attributes))
	for key, value := range attributes {
		normalized, _, err := canonicalAttributeValue(value)
		if err != nil {
			return nil, err
		}
		canonical[key] = normalized
	}

	return canonical, nil
}

func canonicalAttributeValue(value AttributeValue) (AttributeValue, string, error) {
	var normalized AttributeValue
	switch typed := value.(type) {
	case string:
		if !utf8.ValidString(typed) || strings.ContainsRune(typed, '\x00') {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "invalid attribute string", nil)
		}
		normalized = typed
	case bool:
		normalized = typed
	case float32:
		normalized = float64(typed)
	case float64:
		normalized = typed
	case int:
		normalized = float64(typed)
	case int8:
		normalized = float64(typed)
	case int16:
		normalized = float64(typed)
	case int32:
		normalized = float64(typed)
	case int64:
		normalized = float64(typed)
	case uint:
		normalized = float64(typed)
	case uint8:
		normalized = float64(typed)
	case uint16:
		normalized = float64(typed)
	case uint32:
		normalized = float64(typed)
	case uint64:
		normalized = float64(typed)
	case json.Number:
		number, err := typed.Float64()
		if err != nil {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "invalid attribute number", nil)
		}
		normalized = number
	default:
		return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute values must be JSON scalars", nil)
	}

	if number, ok := normalized.(float64); ok {
		const maxSafeInteger = float64(9007199254740991)
		if math.IsInf(number, 0) || math.IsNaN(number) {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute numbers must be finite", nil)
		}
		if math.Trunc(number) == number && math.Abs(number) > maxSafeInteger {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "integer attribute numbers must be within the JavaScript safe integer range", nil)
		}
		if number == 0 {
			normalized = float64(0)
		}
	}

	encoded, err := json.Marshal(normalized)
	if err != nil || len(encoded) > 4<<10 {
		return nil, "", apierr.New(apierr.CodeInvalidRequest, "invalid attribute value", nil)
	}

	if _, ok := normalized.(float64); ok {
		normalized = json.Number(encoded)
	}

	return normalized, string(encoded), nil
}

// MaxAttributesBytes is the longest a path's attributes may be, as
// CanonicalAttributesJSON encodes them.
const MaxAttributesBytes = 64 << 10

// CanonicalAttributesJSON returns the canonical complete-object encoding used
// to enforce the per-path limit, including keys, escaping, and punctuation.
func CanonicalAttributesJSON(attributes map[string]AttributeValue) ([]byte, error) {
	canonical, err := CanonicalizeAttributes(attributes)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(canonical)
	if err != nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "invalid attributes", nil)
	}
	if len(encoded) > MaxAttributesBytes {
		return nil, apierr.New(apierr.CodeInvalidRequest, "attributes exceed 64 KiB", nil)
	}

	return encoded, nil
}
