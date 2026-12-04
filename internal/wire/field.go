// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"
)

// Field is one member of a JSON Merge Patch (RFC 7396). Its zero value is
// an absent member; a member sent as null has Set and Null; otherwise Set
// is true and Value holds what was sent.
//
// A struct that contains a Field must tag it omitzero, so that an absent
// member is left out on encoding.
type Field[T any] struct {
	Set   bool
	Null  bool
	Value T
}

// Of returns a field set to value.
func Of[T any](value T) Field[T] {
	return Field[T]{Set: true, Value: value}
}

// Null returns a field set to null.
func Null[T any]() Field[T] {
	return Field[T]{Set: true, Null: true}
}

// IsZero reports an absent member, so an omitzero tag leaves it out.
func (field Field[T]) IsZero() bool {
	return !field.Set
}

// UnmarshalJSON records a present member, replacing whatever the field
// held before. encoding/json calls it for an explicit null too, and never
// for an absent member.
func (field *Field[T]) UnmarshalJSON(data []byte) error {
	*field = Field[T]{Set: true}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		field.Null = true
		return nil
	}

	return json.Unmarshal(data, &field.Value)
}

// UnmarshalJSONFrom records a present member and names that member if its
// value has the wrong type. The byte-slice decoder has no enclosing path.
func (field *Field[T]) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	data, err := decoder.ReadValue()
	if err != nil {
		return err
	}

	err = field.UnmarshalJSON(data)
	var typeError *json.UnmarshalTypeError
	if errors.As(err, &typeError) {
		typeError.Field = strings.Join(slices.Collect(decoder.StackPointer().Tokens()), ".")
	}
	return err
}

// MarshalJSON writes null or the value. It refuses an absent member, which
// only an omitzero tag on the containing struct can leave out; writing it
// as null would turn "leave unchanged" into "clear".
func (field Field[T]) MarshalJSON() ([]byte, error) {
	if !field.Set {
		return nil, errors.New("absent patch member encoded without an omitzero tag")
	}

	if field.Null {
		return []byte("null"), nil
	}

	return json.Marshal(field.Value)
}
