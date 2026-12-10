// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestARefusedRequestNamesNoInternals sends malformed integers, booleans,
// enum values, repeats and bodies to several operations: each is
// INVALID_REQUEST naming the parameter or member at fault, in words that
// name no Go package, function or type of the server.
func TestARefusedRequestNamesNoInternals(t *testing.T) {
	record := newQueryRecord(t)
	for _, test := range []struct {
		method, target, body, field string
	}{
		{http.MethodGet, "/api/v1/storage?limit=abc", "", "limit"},
		{http.MethodGet, "/api/v1/paths?limit=abc", "", "limit"},
		{http.MethodGet, "/api/v1/paths?limit=1&limit=2", "", "limit"},
		{http.MethodGet, "/api/v1/paths?strictly_under=maybe", "", "strictly_under"},
		{http.MethodGet, "/api/v1/paths?direction=sideways", "", "direction"},
		{http.MethodGet, "/api/v1/tag-keys?include_varve=maybe", "", "include_varve"},
		{http.MethodGet, "/api/v1/storage/work/entries?limit=x", "", "limit"},
		{http.MethodGet, "/api/v1/storage/work/usage?depth=x", "", "depth"},
		{http.MethodGet, "/api/v1/storage/work/usage?sort=bogus", "", "sort"},
		{http.MethodGet, "/api/v1/inventories?status=bogus", "", "status"},
		{http.MethodPost, "/api/v1/paths/query", `{"limit":"x"}`, "limit"},
		{http.MethodPost, "/api/v1/paths/query", `{"filter":{"strictly_under":"yes"}}`, "filter.strictly_under"},
		{http.MethodPost, "/api/v1/paths/query", `{"bogus":1}`, "bogus"},
		{http.MethodPost, "/api/v1/paths/query", `{"limit":`, ""},
	} {
		status, answer := record.call(t, test.method, test.target, test.body)
		var envelope struct {
			Error struct {
				Code    string
				Message string
				Details map[string]any
			}
		}
		if err := json.Unmarshal(answer, &envelope); err != nil {
			t.Fatalf("%s %s: %s", test.method, test.target, answer)
		}
		if status != http.StatusBadRequest || envelope.Error.Code != "INVALID_REQUEST" || (test.field != "" && envelope.Error.Details["field"] != test.field) {
			t.Errorf("%s %s %s = %d %s, want INVALID_REQUEST naming %q", test.method, test.target, test.body, status, answer, test.field)
		}
		message := strings.ToLower(envelope.Error.Message)
		for _, internal := range []string{"strconv", "parsing", "error binding", "unmarshal", "json:", "sql:", "go struct", "go value", "apiv1", "pathquery", "int64", "*bool"} {
			if strings.Contains(message, internal) {
				t.Errorf("%s %s %s: message %q names %q", test.method, test.target, test.body, envelope.Error.Message, internal)
			}
		}
	}
}
