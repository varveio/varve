// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// The four closed cloud account objects take a member only under the exact
// name the contract declares, where encoding/json alone would also take a
// case-folded spelling. A refusal that one member causes is INVALID_REQUEST
// naming it in details.field. Tag keys are left to tag validation.

func awsAccountMembers(nullable bool) []objectMember {
	return []objectMember{{name: "profile", nullable: nullable}}
}

// UnmarshalJSON requires a name and a provider, refuses null for every
// member, and refuses a member the contract does not declare.
func (request *CreateCloudAccountRequest) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "name", required: true},
		{name: "slug"},
		{name: "provider", required: true},
		{name: "provider_account_id"},
		{name: "description"},
		{name: "tags"},
		{name: "aws", members: awsAccountMembers(false)},
	})
	if err != nil {
		return err
	}
	if err := checkStorageTags(members, tagsMember{}); err != nil {
		return err
	}

	type closed CreateCloudAccountRequest
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON refuses a null profile and a member the contract does not
// declare.
func (settings *NewAWSAccount) UnmarshalJSON(data []byte) error {
	type closed NewAWSAccount
	return decodeClosed(data, (*closed)(settings), "aws", awsAccountMembers(false))
}

// UnmarshalJSON refuses a patch that is not an object and a member the
// contract does not declare. Null for a member is a removal, which the
// server refuses for the members that cannot be removed.
func (patch *CloudAccountPatch) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "slug", nullable: true},
		{name: "name", nullable: true},
		{name: "provider_account_id", nullable: true},
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "aws", nullable: true, members: awsAccountMembers(true)},
	})
	if err != nil {
		return err
	}
	if err := checkStorageTags(members, tagsMember{nullValues: true}); err != nil {
		return err
	}

	type closed CloudAccountPatch
	return decodeObject(data, (*closed)(patch), "")
}

// UnmarshalJSON refuses a value that is not an object and a member the
// contract does not declare.
func (patch *AWSAccountPatch) UnmarshalJSON(data []byte) error {
	type closed AWSAccountPatch
	return decodeClosed(data, (*closed)(patch), "aws", awsAccountMembers(true))
}
