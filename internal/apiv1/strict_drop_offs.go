// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// UnmarshalJSON refuses a null member and unknown request members. Which
// members go together, and their values, are the operation's to check.
func (request *CommitInventoryRequest) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "", []objectMember{{name: "handle"}, {name: "location"}, {name: "manifest_digest"}, {name: "imported_from"}, {name: "use"}}); err != nil {
		return err
	}
	type plain CommitInventoryRequest
	return decodeObject(data, (*plain)(request), "")
}

// UnmarshalJSON requires a non-null kind, refuses null origin or plan_token,
// and rejects unknown request members. Which of origin and plan_token are
// required, and their values, are the operation's to check.
func (request *ReserveDropOffRequest) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "", []objectMember{{name: "kind", required: true}, {name: "origin"}, {name: "plan_token"}}); err != nil {
		return err
	}
	type plain ReserveDropOffRequest
	return decodeObject(data, (*plain)(request), "")
}
