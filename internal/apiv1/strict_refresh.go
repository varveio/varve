// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// UnmarshalJSON refuses a null body or member and rejects unknown request
// members. Every member is optional: an absent one was not given. An
// omitted body never reaches it.
func (request *RefreshRequest) UnmarshalJSON(data []byte) error {
	type closed RefreshRequest
	return decodeClosed(data, (*closed)(request), "", []objectMember{
		{name: "source"},
		{name: "inventory_id"},
		{name: "expected_inventory_id"},
		{name: "require_full"},
		{name: "max_duration_seconds"},
		{name: "max_entry_count"},
		{name: "anonymous"},
	})
}
