// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

// TestRequestBodyMemberRefusals checks the exact field named by each refusal.
// A null body has empty details, while an empty member name is itself a field.
func TestRequestBodyMemberRefusals(t *testing.T) {
	for _, tc := range []struct {
		target, body, field string
	}{
		{"/api/v1/storage", `{"zebra":1}`, "zebra"},
		{"/api/v1/storage", `{"zebra":1,"aardvark":2}`, "zebra"},
		{"/api/v1/storage", `{"zebra":1,"kind":"bucket","kind":"filesystem"}`, "kind"},
		{"/api/v1/storage/review/paths", `{"zebra":1,"aardvark":2}`, "zebra"},
		{"/api/v1/storage/review/paths/batch", `{"items":[{"path":"a","zebra":1}]}`, "items[0].zebra"},
		{"/api/v1/storage/review/paths/batch", `{"items":[{"path":"a","zebra":1}],"aardvark":2}`, "items[0].zebra"},
		{"/api/v1/paths/query", `{"zebra":1}`, "zebra"},
		{"/api/v1/paths/query", `{"filter":{"bogus":1}}`, "filter.bogus"},
		{"/api/v1/paths/query", `{"filter":{"size_bytes":{"gte":1}}}`, "filter.size_bytes"},
		{"/api/v1/paths/query", `{"filter":{"machine":{"id":"m","bogus":1}}}`, "filter.machine.bogus"},
		{"/api/v1/paths/query", `{"filter":{"zebra":1},"aardvark":2}`, "filter.zebra"},
		{"/api/v1/paths/query", `{"":1}`, ""},
		{"/api/v1/storage/review/path/refresh?path=a", `{"zebra":1}`, "zebra"},
		{"/api/v1/storage/review/path/refresh?path=a", `{"source":null}`, "source"},
		{"/api/v1/paths/query", `{"filter":{"machine":null}}`, "filter.machine"},
		{"/api/v1/cloud-accounts", `{"zebra":1,"aardvark":2}`, "zebra"},
		{"/api/v1/cloud-accounts", `{"aws":{"zebra":1},"aardvark":2}`, "aws.zebra"},
		{"/api/v1/cloud-accounts", `{"zebra":1,"name":"a","name":"b"}`, "name"},

		{"/api/v1/storage/bucket/paths", `{}`, "path"},
		{"/api/v1/storage/bucket/paths/batch", `{}`, "items"},
		{"/api/v1/storage/bucket/inventories/import", `{}`, "location"},
		{"/api/v1/paths/query", `{"filter":{"machine":{}}}`, "filter.machine.id"},
		{"/api/v1/storage/bucket/paths", `null`, ""},
		{"/api/v1/storage/bucket/inventories/import", `null`, ""},
	} {
		response, envelope := serveRequest(t, http.MethodPost, tc.target, tc.body)

		if response.Code != http.StatusBadRequest || envelope.Error.Code != "INVALID_REQUEST" {
			t.Errorf("POST %s %s: HTTP %d %s, want 400 INVALID_REQUEST", tc.target, tc.body, response.Code, envelope.Error.Code)
			continue
		}
		if tc.body == "null" {
			if envelope.Error.Details == nil || len(envelope.Error.Details) != 0 {
				t.Errorf("POST %s %s: details %#v, want {}", tc.target, tc.body, envelope.Error.Details)
			}
			continue
		}
		if got := envelope.Error.Details["field"]; got != tc.field || len(envelope.Error.Details) != 1 {
			t.Errorf("POST %s %s: details %v, want field %q", tc.target, tc.body, envelope.Error.Details, tc.field)
		}
	}
}

// TestContractNamesNoRemovedMember finds none of the removed filter and
// sort members of queryPaths in the contract's prose: what they meant
// is written as a query now.
func TestContractNamesNoRemovedMember(t *testing.T) {
	contract, err := os.ReadFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{"observation_status", "missing_tags", "sort_attribute"} {
		if strings.Contains(string(contract), member) {
			t.Errorf("api/v1/openapi.yaml names %s, which queryPaths no longer has", member)
		}
	}
}
