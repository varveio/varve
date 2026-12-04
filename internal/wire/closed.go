// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// UnknownMemberError refuses an object member that the target does not
// declare under exactly its name.
type UnknownMemberError struct {
	// Name is the member's name as it was sent.
	Name string

	// Field is the member's path: Name, prefixed by the members that hold
	// its object, joined by ".", when a decoder above adds them.
	Field string
}

func (err *UnknownMemberError) Error() string {
	return fmt.Sprintf("json: unknown field %q", err.Name)
}

// UnmarshalClosed decodes one JSON value into target as json.Unmarshal
// does, and refuses an object member that target does not declare. The
// refusal reaches nested objects too, except a nested type with its own
// UnmarshalJSON, which applies its own rule. Data after the value is
// refused, as json.Unmarshal refuses it. A member of the object whose
// name target declares only in another letter case is refused too, where
// encoding/json alone would match it. When target is a struct, its
// members are decoded one at a time in the order sent, so the refusal is
// that of the first member at fault, a member nested in it included; an
// undeclared member is refused with an *UnknownMemberError. The Field of
// a *json.UnmarshalTypeError starts at that member, without the Go names
// of the structs target embeds.
//
// A closed request type calls it from its UnmarshalJSON through a local
// type with no methods, so that the call does not recurse:
//
//	func (request *CreatePathRequest) UnmarshalJSON(data []byte) error {
//		type closed CreatePathRequest
//		return wire.UnmarshalClosed(data, (*closed)(request))
//	}
func UnmarshalClosed(data []byte, target any) error {
	names := map[string]bool{}
	if !isObject(data) || !declaredNames(reflect.TypeOf(target), names) {
		return decodeStrict(data, target)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		return err
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		name, _ := token.(string)
		if !names[name] {
			return &UnknownMemberError{Name: name, Field: name}
		}

		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		member, err := json.Marshal(map[string]json.RawMessage{name: value})
		if err != nil {
			return err
		}
		if err := decodeStrict(member, target); err != nil {
			return fromMember(name, err)
		}
	}

	return nil
}

// fromMember starts the Field of a *json.UnmarshalTypeError in err at the
// member name, dropping the embedded struct names that encoding/json puts
// before it.
func fromMember(name string, err error) error {
	var wrongType *json.UnmarshalTypeError
	if !errors.As(err, &wrongType) {
		return err
	}

	field := wrongType.Field
	for field != name && !strings.HasPrefix(field, name+".") {
		var found bool
		if _, field, found = strings.Cut(field, "."); !found {
			return err
		}
	}

	wrongType.Field = field
	return err
}

// decodeStrict decodes the one JSON value data into target, refusing a
// member target does not declare in any letter case and data after the
// value.
func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the JSON value")
	}

	return nil
}

// isObject says data is one valid JSON object and nothing after it.
func isObject(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	return json.Valid(trimmed) && trimmed[0] == '{'
}

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// declaredNames adds to names the member names of the struct t, or of the
// struct it points to, with those of the structs it embeds untagged, as
// encoding/json reads them; false when t is not such a struct or decodes
// itself.
func declaredNames(t reflect.Type, names map[string]bool) bool {
	for t != nil && t.Kind() == reflect.Pointer {
		if t.Implements(unmarshaler) {
			return false
		}
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || reflect.PointerTo(t).Implements(unmarshaler) {
		return false
	}

	for field := range t.Fields() {
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		switch {
		case tag == "-":
			continue
		case field.Anonymous && name == "" && declaredNames(field.Type, names):
			continue
		case !field.IsExported():
			continue
		case name == "":
			name = field.Name
		}
		names[name] = true
	}
	return true
}
