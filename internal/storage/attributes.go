// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
)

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
