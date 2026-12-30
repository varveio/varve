// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

var createInventoryReportMembers = []objectMember{
	{name: "format", required: true},
	{name: "location", required: true},
	{name: "options"},
}

// UnmarshalJSON refuses a body of null, a null member, unknown request
// members, and anonymous combined with report. An omitted body never reaches it.
func (request *CreateInventoryRequest) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "anonymous"},
		{name: "report", members: createInventoryReportMembers},
	})
	if err != nil {
		return err
	}
	_, hasAnonymous := members["anonymous"]
	rawReport, hasReport := members["report"]
	if hasAnonymous && hasReport {
		return memberError("report", `is not taken beside "anonymous"`)
	}
	if hasReport {
		reportMembers, err := readObject(rawReport, "report", createInventoryReportMembers)
		if err != nil {
			return err
		}
		if err := checkOptionValuesAt(reportMembers, "report.options", false); err != nil {
			return err
		}
	}
	type closed CreateInventoryRequest
	return decodeObject(data, (*closed)(request), "")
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
