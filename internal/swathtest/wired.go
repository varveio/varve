// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Wired is a record served by a v1 handler in this process, asked with
// requests of the wire's JSON as a client sends them.
type Wired struct {
	Handler http.Handler
}

// Call sends one request and decodes the answer's JSON object.
func (record Wired) Call(t *testing.T, method, target, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(method, target, nil)
	if body != "" {
		request = httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	record.Handler.ServeHTTP(response, request)

	var answer map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s: %d %q: %v", method, target, response.Code, response.Body, err)
	}
	return response.Code, answer
}

// Importing posts an import of location into storage.
func (record Wired) Importing(t *testing.T, storage string, members map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return record.Call(t, http.MethodPost, "/api/v1/storage/"+storage+"/inventories/import", string(body))
}

// Inventories lists the inventories query selects.
func (record Wired) Inventories(t *testing.T, query string) map[string]any {
	t.Helper()
	status, page := record.Call(t, http.MethodGet, "/api/v1/inventories?"+query, "")
	if status != http.StatusOK {
		t.Fatalf("listInventories %s = %d %v", query, status, page)
	}
	return page
}

// AddGCSBucket records the Cloud Storage bucket name, whose slug is its
// name. Nothing is asked of Google.
func (record Wired) AddGCSBucket(t *testing.T, name string) string {
	t.Helper()
	status, created := record.Call(t, http.MethodPost, "/api/v1/storage", `{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "`+name+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("createStorage = %d %v", status, created)
	}
	return created["storage"].(map[string]any)["id"].(string)
}

// PatchStorage sends a merge patch of the storage and decodes the answer.
func (record Wired) PatchStorage(t *testing.T, storage, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/storage/"+storage, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/merge-patch+json")
	response := httptest.NewRecorder()
	record.Handler.ServeHTTP(response, request)
	return response.Code, Decoded(t, response.Body.Bytes())
}

// Register registers path of work without a first read.
func (record Wired) Register(t *testing.T, path string) {
	t.Helper()
	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/work/paths", `{"path": "`+path+`", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("createPath %q = %d %v", path, status, answer)
	}
}
