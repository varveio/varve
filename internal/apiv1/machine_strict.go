// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// UnmarshalJSON rejects unknown request members.
func (request *MachinePatch) UnmarshalJSON(data []byte) error {
	type closed MachinePatch
	return decodeObjectRoot(data, (*closed)(request))
}

// UnmarshalJSON decodes an addMachine body. It requires a slug and refuses
// null for every member, an undeclared member, and a member or tag given
// twice. It names the tag whose value is not a string. Tag keys are left to
// tag validation.
func (request *CreateMachineRequest) UnmarshalJSON(data []byte) error {
	declared := []objectMember{
		{name: "slug", required: true},
		{name: "description"},
		{name: "tags"},
	}
	members, err := readObject(data, "", declared)
	if err != nil {
		return err
	}
	if err := checkStorageTags(members, tagsMember{}); err != nil {
		return err
	}

	type closed CreateMachineRequest
	return decodeObject(data, (*closed)(request), "")
}
