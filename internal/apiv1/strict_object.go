// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
)

// objectMember is one member a closed object declares. Members, when set,
// are those its own closed object declares.
type objectMember struct {
	name     string
	required bool
	nullable bool
	members  []objectMember
}

// readObject reads the members of the object at the member path at, ""
// for the body itself. It refuses a value that is not an object, null
// included; a member given more than once; a member whose name is not
// declared exactly; a null the member does not take; and an absent
// required member. Members are checked in the order sent, then the
// required ones in declared order, so the one named is the first at fault
// as sent. A member whose name is not declared is named as the first such
// in the order sent, looking into the objects of members that declare
// their own.
func readObject(data []byte, at string, declared []objectMember) (map[string]json.RawMessage, error) {
	members, names, err := readMembersInOrder(data, at)
	if err != nil {
		return nil, err
	}

	for _, name := range names {
		index := slices.IndexFunc(declared, func(member objectMember) bool { return member.name == name })
		if index < 0 {
			return nil, memberError(firstUnknown(data, at, declared), "is not a member")
		}
		if !declared[index].nullable && isJSONNull(members[name]) {
			return nil, memberError(memberPath(at, name), "cannot be null")
		}
	}
	for _, member := range declared {
		if _, present := members[member.name]; member.required && !present {
			return nil, memberError(memberPath(at, member.name), "is required")
		}
	}

	return members, nil
}

// firstUnknown is the path of the first member, in the order sent, whose
// name the object at the member path at does not declare, looking into the
// object of a member that declares its own members; "" when there is none.
func firstUnknown(data []byte, at string, declared []objectMember) string {
	members, names, err := readMembersInOrder(data, at)
	if err != nil {
		return ""
	}

	for _, name := range names {
		index := slices.IndexFunc(declared, func(member objectMember) bool { return member.name == name })
		if index < 0 {
			return memberPath(at, name)
		}
		if nested := declared[index].members; nested != nil && bytes.HasPrefix(members[name], []byte("{")) {
			if field := firstUnknown(members[name], memberPath(at, name), nested); field != "" {
				return field
			}
		}
	}

	return ""
}

// readMembers reads the members of the object at the member path at,
// refusing a value that is not an object and a member name given twice at
// any depth inside it.
func readMembers(data []byte, at string) (map[string]json.RawMessage, error) {
	members, _, err := readMembersInOrder(data, at)
	return members, err
}

// readMembersInOrder is readMembers that also returns the member names in
// the order sent.
func readMembersInOrder(data []byte, at string) (map[string]json.RawMessage, []string, error) {
	if err := RepeatedMember(data, at); err != nil {
		return nil, nil, err
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, nil, notAnObject(at)
	}

	members := map[string]json.RawMessage{}
	var names []string
	for decoder.More() {
		token, err := decoder.Token()
		name, isName := token.(string)
		if err != nil || !isName {
			return nil, nil, notAnObject(at)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, nil, notAnObject(at)
		}
		members[name] = value
		names = append(names, name)
	}

	return members, names, nil
}

// RepeatedMember refuses data, one JSON value at the member path at, ""
// for a body, when an object at any depth in it gives one member name
// twice, the names compared once their escapes are read. It names the
// member whose second occurrence comes first, with the members that hold
// it joined by "." and an array item as its index in brackets. A value
// that is not JSON is left to the check of its syntax.
func RepeatedMember(data []byte, at string) error {
	if !json.Valid(data) {
		return nil
	}

	return repeatedIn(json.NewDecoder(bytes.NewReader(data)), at, at == "")
}

// repeatedIn reads the next value of decoder, at the member path at;
// root says the value is the body itself, since a member whose name is
// empty has the path "" too.
func repeatedIn(decoder *json.Decoder, at string, root bool) error {
	token, err := decoder.Token()
	if err != nil {
		return nil
	}

	switch token {
	case json.Delim('{'):
		names := map[string]bool{}
		for decoder.More() {
			token, err := decoder.Token()
			name, isName := token.(string)
			if err != nil || !isName {
				return nil
			}
			field := name
			if !root {
				field = at + "." + name
			}
			if names[name] {
				return memberError(field, "is given more than once")
			}
			names[name] = true
			if err := repeatedIn(decoder, field, false); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for index := 0; decoder.More(); index++ {
			if err := repeatedIn(decoder, fmt.Sprintf("%s[%d]", at, index), false); err != nil {
				return err
			}
		}
	default:
		return nil
	}

	_, _ = decoder.Token()
	return nil
}

// decodeClosed validates data against declared at member path at and decodes
// it into target.
func decodeClosed(data []byte, target any, at string, declared []objectMember) error {
	if _, err := readObject(data, at, declared); err != nil {
		return err
	}
	return decodeObject(data, target, at)
}

// decodeObject decodes the object at the member path at into
// target, naming the member whose value has the wrong JSON type. A nested
// object's own refusal is returned as it is.
func decodeObject(data []byte, target any, at string) error {
	err := json.Unmarshal(data, target)
	var typeError *json.UnmarshalTypeError
	if errors.As(err, &typeError) && typeError.Field != "" {
		return memberError(memberPath(at, trimElementIndex(typeError.Field)), "has the wrong type")
	}

	return err
}

// trimElementIndex drops trailing numeric slice-index segments encoding/json
// appends (such as "include.0" -> "include"), while preserving nested member
// paths inside array elements (such as "items.0.path" or
// "filesystem.boot_volume_group.firmlinks.0.machine_path").
func trimElementIndex(field string) string {
	for {
		dot := strings.LastIndexByte(field, '.')
		if dot <= 0 || dot+1 >= len(field) || !isDigits(field[dot+1:]) {
			return field
		}
		field = field[:dot]
	}
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// notAnObject refuses the value at the member path at, which must
// be an object; the body itself names no member.
func notAnObject(at string) error {
	if at == "" {
		return apierr.New(apierr.CodeInvalidRequest, "the body is not an object", nil)
	}

	return memberError(at, "is not an object")
}

// memberError is INVALID_REQUEST for the one member at fault.
func memberError(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("%s %s", field, problem), map[string]any{"field": field})
}

func memberPath(at, name string) string {
	if at == "" {
		return name
	}

	return at + "." + name
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// checkStringListMap validates an optional object member whose values must
// each be a non-null JSON array of non-null strings (such as add_attributes
// and remove_attribute_values), naming the exact key at fault.
func checkStringListMap(members map[string]json.RawMessage, name string) error {
	raw, present := members[name]
	if !present || isJSONNull(raw) {
		return nil
	}
	entries, err := readMembers(raw, name)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		field := memberPath(name, key)
		if isJSONNull(entries[key]) {
			return memberError(field, "cannot be null")
		}
		var items []json.RawMessage
		if err := json.Unmarshal(entries[key], &items); err != nil {
			return memberError(field, "is not an array of strings")
		}
		for _, item := range items {
			if isJSONNull(item) {
				return memberError(field, "elements cannot be null")
			}
			var value string
			if err := json.Unmarshal(item, &value); err != nil {
				return memberError(field, "is not an array of strings")
			}
		}
	}
	return nil
}
