// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
)

// The four closed cloud account objects take a member only under the exact
// name the contract declares, where encoding/json alone would also take a
// case-folded spelling. A refusal that one member causes is INVALID_REQUEST
// naming it in details.field. Tag keys are left to tag validation.

// UnmarshalJSON requires a name and a provider, refuses null for every
// member, and refuses a member the contract does not declare.
func (request *CreateCloudAccountRequest) UnmarshalJSON(data []byte) error {
	declared := []string{"name", "slug", "provider", "provider_account_id", "description", "tags", "aws"}
	members, err := accountMembers(data, "", declared, false)
	if err != nil {
		return err
	}
	for _, name := range []string{"name", "provider"} {
		if _, present := members[name]; !present {
			return memberError(name, "is required")
		}
	}
	if err := accountTags(members["tags"], false); err != nil {
		return err
	}

	type closed CreateCloudAccountRequest
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON refuses a null profile and a member the contract does not
// declare.
func (settings *NewAWSAccount) UnmarshalJSON(data []byte) error {
	if _, err := accountMembers(data, "aws", []string{"profile"}, false); err != nil {
		return err
	}

	type closed NewAWSAccount
	return decodeObject(data, (*closed)(settings), "aws")
}

// UnmarshalJSON refuses a patch that is not an object and a member the
// contract does not declare. Null for a member is a removal, which the
// server refuses for the members that cannot be removed.
func (patch *CloudAccountPatch) UnmarshalJSON(data []byte) error {
	declared := []string{"slug", "name", "provider_account_id", "description", "tags", "aws"}
	members, err := accountMembers(data, "", declared, true)
	if err != nil {
		return err
	}
	if err := accountTags(members["tags"], true); err != nil {
		return err
	}

	type closed CloudAccountPatch
	return decodeObject(data, (*closed)(patch), "")
}

// UnmarshalJSON refuses a value that is not an object and a member the
// contract does not declare.
func (patch *AWSAccountPatch) UnmarshalJSON(data []byte) error {
	if _, err := accountMembers(data, "aws", []string{"profile"}, true); err != nil {
		return err
	}

	type closed AWSAccountPatch
	return decodeObject(data, (*closed)(patch), "aws")
}

// accountMembers reads the members of the object at the member path at,
// "" for the body itself. It refuses a value that is not an object, a
// member whose name is not one of declared exactly and, unless nullable, a
// member that is null. A member name given twice is refused first, then
// the members are checked in the order sent, an aws object's own members
// before the members after it, so the one named is the first at fault as
// sent.
func accountMembers(data []byte, at string, declared []string, nullable bool) (map[string]json.RawMessage, error) {
	members, names, err := readMembersInOrder(data, at)
	if err != nil {
		return nil, err
	}

	for _, name := range names {
		if !slices.Contains(declared, name) {
			return nil, memberError(memberPath(at, name), "is not a member")
		}
		if !nullable && bytes.Equal(bytes.TrimSpace(members[name]), []byte("null")) {
			return nil, memberError(memberPath(at, name), "cannot be null")
		}
		if name == "aws" && bytes.HasPrefix(members[name], []byte("{")) {
			if _, err := accountMembers(members[name], "aws", []string{"profile"}, nullable); err != nil {
				return nil, err
			}
		}
	}

	return members, nil
}

// accountTags refuses a tag value in the tags object data that is not a
// string and, unless nullable, one that is null, naming the tag. Tags
// absent, null or not an object are left to the typed decode. Tags are
// checked in ascending order of their keys.
func accountTags(data json.RawMessage, nullable bool) error {
	var tags map[string]json.RawMessage
	if json.Unmarshal(data, &tags) != nil {
		return nil
	}

	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value := bytes.TrimSpace(tags[key])
		switch {
		case bytes.Equal(value, []byte("null")):
			if !nullable {
				return memberError(memberPath("tags", key), "cannot be null")
			}
		case value[0] != '"':
			return memberError(memberPath("tags", key), "has the wrong type")
		}
	}

	return nil
}
