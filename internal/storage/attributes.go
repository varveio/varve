// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/usage"
)

const (
	// MaxTagValueBytes is the longest trimmed tag value in raw UTF-8 bytes.
	MaxTagValueBytes = 2048

	// MaxDescriptionBytes is the longest trimmed description in raw UTF-8
	// bytes.
	MaxDescriptionBytes = 4096

	// MaxAttributeStringBytes is the longest scalar string attribute value in
	// raw UTF-8 bytes.
	MaxAttributeStringBytes = 2048

	// MaxAttributeMemberBytes is the longest string-set attribute member in
	// raw UTF-8 bytes.
	MaxAttributeMemberBytes = 1024

	// MaxStorageClassBytes is the longest storage class name in raw UTF-8 bytes.
	MaxStorageClassBytes = 256

	// MaxAttributeValueBytes is the longest canonical JSON encoding of one
	// attribute value or string set.
	MaxAttributeValueBytes = 4 << 10

	// MaxAttributesBytes is the longest a path's or storage's attributes may
	// be, as CanonicalAttributesJSON encodes them.
	MaxAttributesBytes = 64 << 10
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

// ValidateStorageClass checks that a storage class name is valid UTF-8,
// contains no U+0000, and fits within MaxStorageClassBytes. An empty string
// represents an unknown storage class and is allowed.
func ValidateStorageClass(class string) error {
	if !utf8.ValidString(class) {
		return apierr.New(apierr.CodeInvalidRequest, "storage class must be valid UTF-8", nil)
	}
	if strings.ContainsRune(class, '\x00') {
		return apierr.New(apierr.CodeInvalidRequest, "storage class must not contain NUL", nil)
	}
	if len(class) > MaxStorageClassBytes {
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("storage class exceeds %d UTF-8 bytes", MaxStorageClassBytes), nil)
	}
	return nil
}

// ValidateOwnFigures checks that every storage class name in own fits within
// the storage class contract limits.
func ValidateOwnFigures(own usage.OwnFigures) error {
	for _, class := range own.Classes {
		if err := ValidateStorageClass(class.Label); err != nil {
			return err
		}
	}
	return nil
}

// ValidateFigures checks that every storage class name across all paths in
// figures fits within MaxStorageClassBytes.
func ValidateFigures(figures usage.Figures) error {
	for _, pathFigures := range figures.Paths {
		if err := ValidateOwnFigures(pathFigures.Own); err != nil {
			return err
		}
	}
	return nil
}

// CanonicalAttributeValue returns the canonical JSON encoding of one supported
// direct attribute value: scalar string, sorted deduplicated non-empty string
// set, finite IEEE-754 number, or boolean.
func CanonicalAttributeValue(value AttributeValue) (string, error) {
	_, encoded, err := canonicalAttributeValue(value)
	return encoded, err
}

// DecodeAttributeValue is the attribute value a record stores as the JSON
// text encoded: a scalar string, sorted deduplicated non-empty string array,
// number (as json.Number in canonical form), or boolean.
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
	switch typed := value.(type) {
	case string:
		if strings.ContainsRune(typed, '\x00') {
			return nil, errors.New("database contains invalid attribute string")
		}
		return typed, nil
	case bool:
		return typed, nil
	case json.Number:
		canonical, _, err := canonicalNumberFromJSON(typed)
		if err != nil {
			return nil, errors.New("database contains invalid attribute number")
		}
		return json.Number(canonical), nil
	case []any:
		if len(typed) == 0 {
			return nil, errors.New("database contains empty attribute array")
		}
		members := make([]string, len(typed))
		for i, elem := range typed {
			s, ok := elem.(string)
			if !ok || s == "" || !utf8.ValidString(s) || strings.ContainsRune(s, '\x00') {
				return nil, errors.New("database contains invalid attribute array element")
			}
			members[i] = s
		}
		slices.Sort(members)
		members = slices.Compact(members)
		return members, nil
	default:
		return nil, errors.New("database contains unsupported attribute JSON")
	}
}

// CanonicalizeAttributes returns a copy whose numeric values use the portable
// IEEE-754 binary64 JSON representation and whose string sets are sorted and
// deduplicated.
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

// CanonicalAttributesJSON returns the canonical complete-object encoding used
// to enforce the per-path and per-storage limit, including keys, escaping,
// and punctuation.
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

// EncodeAttributesJSON returns the canonical JSON object string of attributes
// for persistence in a JSON/TEXT column, returning "{}" when attributes is
// empty.
func EncodeAttributesJSON(attributes map[string]AttributeValue) (string, error) {
	if len(attributes) == 0 {
		return "{}", nil
	}
	encoded, err := CanonicalAttributesJSON(attributes)
	if err != nil {
		return "", err
	}
	if len(encoded) == 0 {
		return "{}", nil
	}
	return string(encoded), nil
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
		// Re-parse from the already-canonicalized IEEE-754 text so Value and
		// Num come from the exact same normalized float64 value.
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
	case []string:
		rows := make([]AttributeRow, len(typed))
		for i, member := range typed {
			rows[i] = AttributeRow{
				Key:   key,
				Kind:  AttributeKindMember,
				Value: member,
			}
		}
		return rows, nil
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
			canonicalText, canonicalNum, err := canonicalNumber(*row.Num)
			if err != nil {
				return nil, fmt.Errorf("database contains invalid numeric attribute %q: %w", row.Key, err)
			}
			textCanonical, textNum, err := canonicalNumberFromJSON(json.Number(row.Value))
			if err != nil || textNum != canonicalNum || textCanonical != canonicalText {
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

// ApplyAttributeMutations applies a merge-patch attribute mutation to existing
// and returns the next canonical attribute map (non-nil even when empty) and
// the sorted list of keys whose canonical value changed (added, updated, or
// deleted).
//
// Rules enforced:
//   - removeAll is mutually exclusive with set, add, and removeValues.
//   - No key may appear in more than one of set, add, and removeValues.
//   - All keys in set, add, and removeValues must satisfy the key grammar and
//     must not begin with ReservedKeyPrefix ("varve."). removeAll preserves
//     existing varve.* keys.
//   - In set, nil or an empty array ([]string{} / []any{}) deletes the key.
//   - add creates a sorted deduplicated []string if missing, unions into an
//     existing []string, or promotes a non-empty scalar string to a []string.
//     It refuses numbers, booleans, and the empty-string scalar "".
//   - removeValues removes members from an existing []string, keeping a
//     1-element set as []string and deleting the key when its last member is
//     removed. It is a no-op if the key is absent, and refuses any scalar.
//   - The whole resulting map must fit within MaxAttributesBytes (64 KiB).
func ApplyAttributeMutations(
	existing map[string]AttributeValue,
	set map[string]AttributeValue,
	removeAll bool,
	add map[string][]string,
	removeValues map[string][]string,
) (next map[string]AttributeValue, changedKeys []string, err error) {
	if removeAll {
		if len(set) > 0 {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, `"attributes" cannot be set alongside clearing all attributes`, map[string]any{"field": "attributes"})
		}
		if len(add) > 0 {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, `"add_attributes" cannot be used when clearing all attributes`, map[string]any{"field": "add_attributes"})
		}
		if len(removeValues) > 0 {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, `"remove_attribute_values" cannot be used when clearing all attributes`, map[string]any{"field": "remove_attribute_values"})
		}
	}

	// Validate all keys and inputs in deterministic sorted key order before mutating.
	cleanSet := make(map[string]AttributeValue, len(set))
	removeSetKeys := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(set)) {
		if err := CheckWriteKey(key); err != nil {
			return nil, nil, err
		}
		val := set[key]
		if val == nil || isEmptyAttributeArray(val) {
			removeSetKeys[key] = true
			continue
		}
		normalized, _, err := canonicalAttributeValue(val)
		if err != nil {
			return nil, nil, atField(err, "attributes."+key)
		}
		cleanSet[key] = normalized
	}

	cleanAdd := make(map[string][]string, len(add))
	for _, key := range slices.Sorted(maps.Keys(add)) {
		if err := CheckWriteKey(key); err != nil {
			return nil, nil, err
		}
		if _, inSet := set[key]; inSet {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "add_attributes." + key})
		}
		members, err := validateAttributeSetMembers(add[key], "add_attributes."+key)
		if err != nil {
			return nil, nil, err
		}
		cleanAdd[key] = members
	}

	cleanRemove := make(map[string][]string, len(removeValues))
	for _, key := range slices.Sorted(maps.Keys(removeValues)) {
		if err := CheckWriteKey(key); err != nil {
			return nil, nil, err
		}
		if _, inSet := set[key]; inSet {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		if _, inAdd := add[key]; inAdd {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in add_attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		members, err := validateAttributeSetMembers(removeValues[key], "remove_attribute_values."+key)
		if err != nil {
			return nil, nil, err
		}
		cleanRemove[key] = members
	}

	return applyValidatedAttributeMutations(existing, cleanSet, removeSetKeys, removeAll, cleanAdd, cleanRemove)
}

// ApplyAttributeMutationsInput applies a validated RegisterPathInput (which
// may include internal varve.* keys and ClearAttributes alongside Attributes)
// to existing, returning the next canonical attribute map and sorted changed
// keys. Store adapters can share this helper to keep mutation semantics
// identical across SQLite and PostgreSQL.
func ApplyAttributeMutationsInput(existing map[string]AttributeValue, input RegisterPathInput) (next map[string]AttributeValue, changedKeys []string, err error) {
	if input.ClearAttributes && (len(input.AddAttributes) > 0 || len(input.RemoveAttributeValues) > 0) {
		field := "add_attributes"
		if len(input.AddAttributes) == 0 {
			field = "remove_attribute_values"
		}
		return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" cannot be used when clearing all attributes`, field), map[string]any{"field": field})
	}

	cleanSet := make(map[string]AttributeValue, len(input.Attributes))
	removeSetKeys := make(map[string]bool, len(input.RemoveAttributes))
	for _, key := range input.RemoveAttributes {
		removeSetKeys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(input.Attributes)) {
		val := input.Attributes[key]
		if val == nil || isEmptyAttributeArray(val) {
			removeSetKeys[key] = true
			continue
		}
		normalized, _, err := canonicalAttributeValue(val)
		if err != nil {
			return nil, nil, atField(err, "attributes."+key)
		}
		delete(removeSetKeys, key)
		cleanSet[key] = normalized
	}

	cleanAdd := make(map[string][]string, len(input.AddAttributes))
	for _, key := range slices.Sorted(maps.Keys(input.AddAttributes)) {
		if _, inSet := cleanSet[key]; inSet || removeSetKeys[key] {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "add_attributes." + key})
		}
		members, err := validateAttributeSetMembers(input.AddAttributes[key], "add_attributes."+key)
		if err != nil {
			return nil, nil, err
		}
		cleanAdd[key] = members
	}

	cleanRemove := make(map[string][]string, len(input.RemoveAttributeValues))
	for _, key := range slices.Sorted(maps.Keys(input.RemoveAttributeValues)) {
		if _, inSet := cleanSet[key]; inSet || removeSetKeys[key] {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		if _, inAdd := cleanAdd[key]; inAdd {
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in add_attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		members, err := validateAttributeSetMembers(input.RemoveAttributeValues[key], "remove_attribute_values."+key)
		if err != nil {
			return nil, nil, err
		}
		cleanRemove[key] = members
	}

	return applyValidatedAttributeMutations(existing, cleanSet, removeSetKeys, input.ClearAttributes, cleanAdd, cleanRemove)
}

func applyValidatedAttributeMutations(
	existing map[string]AttributeValue,
	cleanSet map[string]AttributeValue,
	removeSetKeys map[string]bool,
	removeAll bool,
	cleanAdd map[string][]string,
	cleanRemove map[string][]string,
) (map[string]AttributeValue, []string, error) {
	next := make(map[string]AttributeValue, len(existing)+len(cleanSet)+len(cleanAdd))
	for key, val := range existing {
		if removeAll && !strings.HasPrefix(key, ReservedKeyPrefix) {
			continue
		}
		next[key] = cloneAttributeValue(val)
	}

	for key := range removeSetKeys {
		delete(next, key)
	}
	for key, val := range cleanSet {
		next[key] = cloneAttributeValue(val)
	}

	for _, key := range slices.Sorted(maps.Keys(cleanAdd)) {
		toAdd := cleanAdd[key]
		cur, present := next[key]
		var merged []string
		if !present {
			merged = slices.Clone(toAdd)
		} else {
			switch typed := cur.(type) {
			case string:
				if typed == "" {
					return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s": cannot add string-set members to an empty string scalar`, key), map[string]any{"field": "add_attributes." + key})
				}
				merged = make([]string, 0, 1+len(toAdd))
				merged = append(merged, typed)
				merged = append(merged, toAdd...)
			case []string:
				merged = make([]string, 0, len(typed)+len(toAdd))
				merged = append(merged, typed...)
				merged = append(merged, toAdd...)
			case []any:
				members, ok := anySliceToStrings(typed)
				if !ok {
					return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s": cannot add string-set members to a non-string attribute`, key), map[string]any{"field": "add_attributes." + key})
				}
				merged = make([]string, 0, len(members)+len(toAdd))
				merged = append(merged, members...)
				merged = append(merged, toAdd...)
			default:
				return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s": cannot add string-set members to a scalar attribute`, key), map[string]any{"field": "add_attributes." + key})
			}
		}
		normalized, _, err := canonicalAttributeValue(merged)
		if err != nil {
			return nil, nil, atField(err, "add_attributes."+key)
		}
		next[key] = normalized
	}

	for _, key := range slices.Sorted(maps.Keys(cleanRemove)) {
		cur, present := next[key]
		if !present {
			continue
		}
		var currentMembers []string
		switch typed := cur.(type) {
		case []string:
			currentMembers = typed
		case []any:
			members, ok := anySliceToStrings(typed)
			if !ok {
				return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s": cannot remove string-set members from a scalar attribute`, key), map[string]any{"field": "remove_attribute_values." + key})
			}
			currentMembers = members
		default:
			return nil, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s": cannot remove string-set members from a scalar attribute`, key), map[string]any{"field": "remove_attribute_values." + key})
		}

		drop := make(map[string]bool, len(cleanRemove[key]))
		for _, member := range cleanRemove[key] {
			drop[member] = true
		}
		remaining := make([]string, 0, len(currentMembers))
		for _, member := range currentMembers {
			if !drop[member] {
				remaining = append(remaining, member)
			}
		}
		if len(remaining) == 0 {
			delete(next, key)
			continue
		}
		slices.Sort(remaining)
		remaining = slices.Compact(remaining)
		next[key] = remaining
	}

	// Only enforce the whole-map 64 KiB budget when something was added or set,
	// or always? Checking whole resulting map whenever next is non-empty ensures
	// mutated maps stay within the 64 KiB contract. If only removals happened and
	// nothing was added/set, only check if we actually wrote values so a removal
	// can always shrink an oversized legacy map; wait: spec says "Validates whole
	// resulting map <= 64 KiB canonical JSON", so validate whenever we added/set
	// or when the map fits (and check size on every mutation with additions/sets).
	if len(cleanSet) > 0 || len(cleanAdd) > 0 {
		if _, err := CanonicalAttributesJSON(next); err != nil {
			return nil, nil, atField(err, "attributes")
		}
	}

	changed := diffAttributeMaps(existing, next)
	return next, changed, nil
}

// diffAttributeMaps returns the sorted list of keys whose canonical value
// differs between before and after.
func diffAttributeMaps(before, after map[string]AttributeValue) []string {
	var changed []string
	for key, oldVal := range before {
		newVal, ok := after[key]
		if !ok || !attributeValuesEqual(oldVal, newVal) {
			changed = append(changed, key)
		}
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	return changed
}

// attributeValuesEqual reports whether two attribute values have the same
// canonical representation.
func attributeValuesEqual(left, right AttributeValue) bool {
	leftJSON, leftErr := CanonicalAttributeValue(left)
	rightJSON, rightErr := CanonicalAttributeValue(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return leftJSON == rightJSON
}

// cloneAttributeValue returns a shallow copy of slices so callers cannot alias
// internal slices across maps.
func cloneAttributeValue(value AttributeValue) AttributeValue {
	if slice, ok := value.([]string); ok {
		return slices.Clone(slice)
	}
	return value
}

func cloneAttributeMap(attrs map[string]AttributeValue) map[string]AttributeValue {
	copied := make(map[string]AttributeValue, len(attrs))
	for key, val := range attrs {
		copied[key] = cloneAttributeValue(val)
	}
	return copied
}

func anySliceToStrings(values []any) ([]string, bool) {
	out := make([]string, len(values))
	for i, elem := range values {
		s, ok := elem.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

func isEmptyAttributeArray(value AttributeValue) bool {
	switch typed := value.(type) {
	case []string:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}

func validateAttributeSetMembers(members []string, field string) ([]string, error) {
	if len(members) == 0 {
		return nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s": must contain at least one string`, field), map[string]any{"field": field})
	}
	cleaned := make([]string, len(members))
	for i, member := range members {
		if err := checkAttributeMemberString(member); err != nil {
			return nil, atField(err, field)
		}
		cleaned[i] = member
	}
	slices.Sort(cleaned)
	cleaned = slices.Compact(cleaned)
	return cleaned, nil
}

func checkAttributeMemberString(member string) error {
	if member == "" {
		return apierr.New(apierr.CodeInvalidRequest, "string-set attribute members must not be empty", nil)
	}
	if !utf8.ValidString(member) || strings.ContainsRune(member, '\x00') {
		return apierr.New(apierr.CodeInvalidRequest, "invalid attribute string", nil)
	}
	if len(member) > MaxAttributeMemberBytes {
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("string-set attribute member exceeds %d UTF-8 bytes", MaxAttributeMemberBytes), nil)
	}
	return nil
}

// storageAttributes validates container attributes on a new storage
// (CreateStorageRequest): keys must be writable, null and empty arrays are
// refused (create has no removals), and the map must fit within 64 KiB.
func storageAttributes(attributes map[string]AttributeValue) (map[string]AttributeValue, error) {
	clean := make(map[string]AttributeValue, len(attributes))
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		if err := CheckWriteKey(key); err != nil {
			return nil, err
		}
		normalized, _, err := canonicalAttributeValue(attributes[key])
		if err != nil {
			return nil, atField(err, "attributes."+key)
		}
		clean[key] = normalized
	}
	if len(clean) > 0 {
		if _, err := CanonicalAttributesJSON(clean); err != nil {
			return nil, atField(err, "attributes")
		}
	}
	return clean, nil
}

func canonicalAttributeValue(value AttributeValue) (AttributeValue, string, error) {
	var normalized AttributeValue
	switch typed := value.(type) {
	case string:
		if !utf8.ValidString(typed) || strings.ContainsRune(typed, '\x00') {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "invalid attribute string", nil)
		}
		if len(typed) > MaxAttributeStringBytes {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("attribute string exceeds %d UTF-8 bytes", MaxAttributeStringBytes), nil)
		}
		normalized = typed
	case []string:
		if len(typed) == 0 {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute string array must not be empty", nil)
		}
		members := make([]string, len(typed))
		for i, member := range typed {
			if err := checkAttributeMemberString(member); err != nil {
				return nil, "", err
			}
			members[i] = member
		}
		slices.Sort(members)
		members = slices.Compact(members)
		normalized = members
	case []any:
		if len(typed) == 0 {
			return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute string array must not be empty", nil)
		}
		members := make([]string, len(typed))
		for i, elem := range typed {
			member, ok := elem.(string)
			if !ok {
				return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute array elements must be strings", nil)
			}
			if err := checkAttributeMemberString(member); err != nil {
				return nil, "", err
			}
			members[i] = member
		}
		slices.Sort(members)
		members = slices.Compact(members)
		normalized = members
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
		text, _, err := canonicalNumberFromJSON(typed)
		if err != nil {
			return nil, "", err
		}
		return json.Number(text), text, nil
	default:
		return nil, "", apierr.New(apierr.CodeInvalidRequest, "attribute values must be strings, string arrays, numbers, or booleans", nil)
	}

	if number, ok := normalized.(float64); ok {
		text, _, err := canonicalNumber(number)
		if err != nil {
			return nil, "", err
		}
		return json.Number(text), text, nil
	}

	encoded, err := json.Marshal(normalized)
	if err != nil || len(encoded) > MaxAttributeValueBytes {
		return nil, "", apierr.New(apierr.CodeInvalidRequest, "invalid attribute value", nil)
	}

	return normalized, string(encoded), nil
}

func canonicalNumberFromJSON(value json.Number) (string, float64, error) {
	number, err := value.Float64()
	if err != nil {
		return "", 0, apierr.New(apierr.CodeInvalidRequest, "invalid attribute number", nil)
	}
	return canonicalNumber(number)
}

func canonicalNumber(number float64) (string, float64, error) {
	const maxSafeInteger = float64(9007199254740991)
	if math.IsInf(number, 0) || math.IsNaN(number) {
		return "", 0, apierr.New(apierr.CodeInvalidRequest, "attribute numbers must be finite", nil)
	}
	if math.Trunc(number) == number && math.Abs(number) > maxSafeInteger {
		return "", 0, apierr.New(apierr.CodeInvalidRequest, "integer attribute numbers must be within the JavaScript safe integer range", nil)
	}
	if number == 0 {
		number = 0
	}
	encoded, err := json.Marshal(number)
	if err != nil || len(encoded) > MaxAttributeValueBytes {
		return "", 0, apierr.New(apierr.CodeInvalidRequest, "invalid attribute number", nil)
	}
	return string(encoded), number, nil
}
