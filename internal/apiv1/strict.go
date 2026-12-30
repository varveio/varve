// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"maps"
	"slices"
)

var (
	machineScopeMembers = []objectMember{
		{name: "id", required: true},
		{name: "path"},
	}
	pathFilterMembers = []objectMember{
		{name: "storage_ids"},
		{name: "under_path"},
		{name: "strictly_under"},
		{name: "machine", members: machineScopeMembers},
		{name: "include_varve"},
		{name: "include_automatic"},
		{name: "query"},
	}
	pathQueryMembers = []objectMember{
		{name: "filter", members: pathFilterMembers},
		{name: "include"},
		{name: "sort"},
		{name: "direction"},
		{name: "limit"},
		{name: "cursor"},
		{name: "group_by"},
		{name: "group_sort"},
		{name: "group_limit"},
		{name: "group_unfiltered_keys"},
		{name: "item_attributes"},
		{name: "group_attributes"},
		{name: "group_figures"},
		{name: "group_columns"},
		{name: "facets"},
		{name: "facet_limit"},
	}
)

// UnmarshalJSON rejects unknown request members.
func (request *PathPatch) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "attributes", nullable: true},
		{name: "add_attributes"},
		{name: "remove_attribute_values"},
	})
	if err != nil {
		return err
	}
	if err := checkTags(members, "", tagsMember{nullValues: true}); err != nil {
		return err
	}
	if err := checkStringListMap(members, "add_attributes"); err != nil {
		return err
	}
	if err := checkStringListMap(members, "remove_attribute_values"); err != nil {
		return err
	}

	type closed PathPatch
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON requires a non-null path and rejects unknown request members.
func (request *CreatePathRequest) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "path", required: true},
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "attributes", nullable: true},
		{name: "anonymous"},
		{name: "refresh"},
	})
	if err != nil {
		return err
	}
	if err := checkTags(members, "", tagsMember{nullValues: true}); err != nil {
		return err
	}

	type closed CreatePathRequest
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON rejects unknown and null request members.
func (request *PathQuery) UnmarshalJSON(data []byte) error {
	type closed PathQuery
	return decodeClosed(data, (*closed)(request), "", pathQueryMembers)
}

// UnmarshalJSON rejects unknown and null members.
func (request *PathFilter) UnmarshalJSON(data []byte) error {
	type closed PathFilter
	return decodeClosed(data, (*closed)(request), "filter", pathFilterMembers)
}

// UnmarshalJSON accepts tag keys with non-null arrays of values.
func (request *TagFilter) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		*request = nil
		return nil
	}
	members, err := readMembers(data, "")
	if err != nil {
		return err
	}
	if *request == nil {
		*request = make(TagFilter, len(members))
	}
	for _, key := range slices.Sorted(maps.Keys(members)) {
		raw := members[key]
		if isJSONNull(raw) {
			return memberError(key, "cannot be null")
		}
		var values []TagValue
		if err := json.Unmarshal(raw, &values); err != nil {
			return memberError(key, "has the wrong type")
		}
		(*request)[key] = values
	}
	return nil
}

// UnmarshalJSON requires a non-null id and rejects unknown request members.
func (request *MachineScope) UnmarshalJSON(data []byte) error {
	type closed MachineScope
	return decodeClosed(data, (*closed)(request), "filter.machine", machineScopeMembers)
}
