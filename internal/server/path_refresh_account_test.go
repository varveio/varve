// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// members is value as JSON members.
func members(t *testing.T, value any) map[string]any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// TestCompletionAccount runs one completion of a read of the registered folder
// a for each row of what a client can send and what the record can become
// between the plan and the completion. A refused completion leaves its plan
// reusable when the record did not change; a valid completion publishes.
func TestCompletionAccount(t *testing.T) {
	completePath := func(path string) string {
		return "/storage/scratch/path/refresh/complete?path=" + url.QueryEscape(path)
	}
	postJSON := func(t *testing.T, url, body string) (int, map[string]any) {
		t.Helper()
		response, err := http.Post(url, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		var decoded map[string]any
		if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, decoded
	}
	for _, test := range []struct {
		name      string
		state     func(t *testing.T, record pushRecord)
		edit      func(t *testing.T, body map[string]any)
		status    int
		code      string
		key       string
		value     any
		reusable  bool
		published bool
	}{
		{name: "a completion as sent", status: http.StatusOK, published: true},
		{name: "plan_token missing", edit: func(_ *testing.T, body map[string]any) { delete(body, "plan_token") }, status: 400, code: "INVALID_REQUEST", key: "field", value: "plan_token", reusable: true},
		{name: "plan_token of no plan", edit: func(_ *testing.T, body map[string]any) { body["plan_token"] = "x.y" }, status: 400, code: "INVALID_REQUEST", key: "field", value: "plan_token", reusable: true},
		{name: "paths changed", edit: func(_ *testing.T, body map[string]any) { body["paths"] = []any{"a", "a/b"} }, status: 400, code: "INVALID_REQUEST", key: "field", value: "paths", reusable: true},
		{name: "paths missing", edit: func(_ *testing.T, body map[string]any) { delete(body, "paths") }, status: 400, code: "INVALID_REQUEST", key: "field", value: "paths", reusable: true},
		{name: "unread_path alone", edit: func(_ *testing.T, body map[string]any) { body["unread_path"] = "b" }, status: 400, code: "INVALID_REQUEST", key: "field", value: "unread_path", reusable: true},
		{name: "unread_path no path", edit: func(_ *testing.T, body map[string]any) { body["storage_empty"], body["unread_path"] = true, "/b" }, status: 400, code: "INVALID_REQUEST", key: "field", value: "unread_path", reusable: true},
		{name: "results missing", edit: func(_ *testing.T, body map[string]any) { delete(body, "results") }, status: 400, code: "INVALID_REQUEST", key: "field", value: "results", reusable: true},
		{name: "results of another path", edit: func(_ *testing.T, body map[string]any) {
			body["results"].([]any)[0].(map[string]any)["path"] = "b"
		}, status: 400, code: "INVALID_REQUEST", key: "field", value: "results[0].path", reusable: true},
		{name: "reached without an observation", edit: func(_ *testing.T, body map[string]any) {
			body["results"].([]any)[0].(map[string]any)["observation"] = nil
		}, status: 400, code: "INVALID_REQUEST", key: "field", value: "results[0].observation", reusable: true},
		{name: "a kind of a Bucket", edit: func(_ *testing.T, body map[string]any) {
			observation := body["results"].([]any)[0].(map[string]any)["observation"].(map[string]any)
			observation["kind"], observation["subtree"], observation["exclusions"] = "object", nil, nil
			observation["entry"] = map[string]any{"size_bytes": 3}
		}, status: 400, code: "INVALID_REQUEST", key: "field", value: "results[0].observation.kind", reusable: true},
		{name: "a size below 0", edit: func(_ *testing.T, body map[string]any) {
			body["results"].([]any)[0].(map[string]any)["observation"].(map[string]any)["subtree"].(map[string]any)["size_bytes"] = -1
		}, status: 400, code: "INVALID_REQUEST", key: "field", value: "results[0].observation.subtree.size_bytes", reusable: true},
		{name: "a year past 9999", edit: func(_ *testing.T, body map[string]any) {
			body["results"].([]any)[0].(map[string]any)["observation"].(map[string]any)["subtree"].(map[string]any)["last_modified_at"] = "10000-01-01T00:00:00Z"
		}, status: 400, code: "INVALID_REQUEST", reusable: true},
		{name: "an unknown member", edit: func(_ *testing.T, body map[string]any) { body["capture"] = "x" }, status: 400, code: "INVALID_REQUEST", reusable: true},
		{name: "allow_new_registrations not a boolean", edit: func(_ *testing.T, body map[string]any) { body["allow_new_registrations"] = "yes" }, status: 400, code: "INVALID_REQUEST", reusable: true},

		// The record between the plan and the completion.
		{name: "the path unregistered", state: func(t *testing.T, record pushRecord) {
			res, err := record.client.UnregisterPathWithResponse(t.Context(), "scratch", &apiv1.UnregisterPathParams{Path: "a"})
			if err != nil || res.StatusCode() != http.StatusOK {
				t.Fatalf("unregisterPath a = %v %v", err, res)
			}
		}, status: 404, code: "PATH_NOT_REGISTERED"},
		{name: "a path registered under it", state: func(t *testing.T, record pushRecord) { record.register(t, "scratch", "a/b") }, status: 409, code: "PATH_REFRESH_CONFLICT", key: "reason", value: "path_registered"},
		{name: "a path registered under it, allowed", state: func(t *testing.T, record pushRecord) { record.register(t, "scratch", "a/b") },
			edit: func(_ *testing.T, body map[string]any) { body["allow_new_registrations"] = true }, status: 200, published: true},
		{name: "live listing off", state: func(t *testing.T, record pushRecord) {
			request, err := http.NewRequest(http.MethodPatch, record.url+"/storage/scratch", strings.NewReader(`{"live_listing": false}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/merge-patch+json")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("updateStorage live_listing false = %d", response.StatusCode)
			}
		}, status: 409, code: "INVENTORY_REQUIRED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newPushRecord(t)
			record.register(t, "scratch", "a")
			plan := record.begin(t, "scratch", "a")
			valid := members(t, apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{folderFound("a", 2, 16)}})
			body := members(t, valid)
			if test.state != nil {
				test.state(t, record)
			}
			if test.edit != nil {
				test.edit(t, body)
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}

			status, answer := postJSON(t, record.url+completePath("a"), string(encoded))
			code, details := refused(answer)
			if status != test.status || test.code != "" && code != test.code || test.key != "" && details[test.key] != test.value {
				t.Fatalf("completePathRefresh = %d %v, want %d %s with %s %v", status, answer, test.status, test.code, test.key, test.value)
			}
			if !test.published {
				if _, path := httpGet(t, record.url+"/storage/scratch/path?path=a"); path["observation"] != nil && test.state == nil {
					t.Errorf("a = %v after a refused completion, want no observation", path["observation"])
				}
			}
			if test.reusable {
				validJSON, err := json.Marshal(valid)
				if err != nil {
					t.Fatal(err)
				}
				if status, answer := postJSON(t, record.url+completePath("a"), string(validJSON)); status != http.StatusOK {
					t.Errorf("the completion sent as it should be after the refusal = %d %v, want 200: the plan is left as it was", status, answer)
				}
			}
		})
	}
}
