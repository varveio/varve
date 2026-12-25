// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package responsecheck

import (
	"net/http/httptest"
	"testing"
)

// TestCheckRefusesWhatTheContractDoesNotDescribe holds made-up answers to
// the contract: each fault is found, and nothing is found in a sound one.
func TestCheckRefusesWhatTheContractDoesNotDescribe(t *testing.T) {
	doc, err := load()
	if err != nil {
		t.Fatal(err)
	}
	const failure = `{"error": {"code": "STORAGE_NOT_FOUND", "message": "m", "details": {"storage": "x"}, "request_id": null}}`
	const page = `{"items": [{"key": "project", "path_count": 2, "value_count": 1}], "total": 1, "next_cursor": null}`

	for _, c := range []struct {
		name, method, target, contentType, body string
		status                                  int
		fault                                   bool
	}{
		{"a sound page", "GET", "/api/v1/tag-keys", "application/json", page, 200, false},
		{"a sound failure", "GET", "/api/v1/storage/x", "application/json; charset=utf-8", failure, 404, false},
		{"a failure of no operation", "GET", "/api/v1/nowhere", "application/json", failure, 404, false},
		{"a failure outside the base path", "POST", "/storage/x/inventories/commit", "application/json", failure, 200, false},
		{"HEAD with no body", "HEAD", "/api/v1/record", "application/json", "", 405, false},
		{"an undeclared member", "GET", "/api/v1/tag-keys", "application/json", page[:len(page)-1] + `, "extra": 1}`, 200, true},
		{"an undeclared member in an array", "GET", "/api/v1/tag-keys", "application/json", `{"items": [{"key": "k", "path_count": 1, "value_count": 1, "extra": 1}], "total": 1, "next_cursor": null}`, 200, true},
		{"a required member missing", "GET", "/api/v1/tag-keys", "application/json", `{"items": [], "next_cursor": null}`, 200, true},
		{"a value outside the enum", "GET", "/api/v1/storage/x", "application/json", `{"error": {"code": "NO_SUCH_CODE", "message": "m", "details": {}, "request_id": null}}`, 404, true},
		{"another media type", "GET", "/api/v1/tag-keys", "text/plain", page, 200, true},
		{"not JSON", "GET", "/api/v1/tag-keys", "application/json", "{", 200, true},
		{"no operation, no Error", "GET", "/api/v1/nowhere", "application/json", page, 404, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			problems := check(doc, httptest.NewRequest(c.method, c.target, nil), c.status, c.contentType, []byte(c.body))
			if (len(problems) > 0) != c.fault {
				t.Errorf("problems = %q", problems)
			}
		})
	}
}
