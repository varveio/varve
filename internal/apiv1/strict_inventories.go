// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// UnmarshalJSON refuses a body of null, a null member, and unknown request
// members. An omitted body never reaches it.
func (request *CreateInventoryRequest) UnmarshalJSON(data []byte) error {
	type closed CreateInventoryRequest
	return decodeClosed(data, (*closed)(request), "", []objectMember{
		{name: "anonymous"},
	})
}

// UnmarshalJSON refuses a body of null, a null member but
// register_min_objects, which null turns off, and unknown request members.
// An omitted body never reaches it.
func (request *AnalyzeInventoryRequest) UnmarshalJSON(data []byte) error {
	type closed AnalyzeInventoryRequest
	return decodeClosed(data, (*closed)(request), "", []objectMember{
		{name: "register_min_objects", nullable: true},
		{name: "register_parents"},
		{name: "register_limit"},
		{name: "pattern_counts"},
	})
}
