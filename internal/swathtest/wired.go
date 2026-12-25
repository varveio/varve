// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
)

// OpenBackend opens a composed record backend at home and returns it with its
// close function.
type OpenBackend func(ctx context.Context, home string) (server.Backend, func() error, error)

// APIHandler returns the local v1 API handler over backend, logging nothing.
func APIHandler(backend server.Backend) http.Handler {
	return server.NewLoggedHandler(backend, slog.New(slog.DiscardHandler))
}

// WiredServer serves handler with response contract checking and answers each
// request's status and decoded JSON object.
func WiredServer(t *testing.T, handler http.Handler) func(method, target, body string) (int, map[string]any) {
	checked := responsecheck.Handler(t, handler)
	return func(method, target, body string) (int, map[string]any) {
		t.Helper()
		request := httptest.NewRequest(method, target, http.NoBody)
		if body != "" {
			request = httptest.NewRequest(method, target, strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
		}
		if method == http.MethodPatch {
			request.Header.Set("Content-Type", "application/merge-patch+json")
		}
		response := httptest.NewRecorder()
		checked.ServeHTTP(response, request)

		var decoded map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s %s: %s: %v", method, target, response.Body, err)
		}
		return response.Code, decoded
	}
}

// OpenWired serves the backend open returns through APIHandler, closes it on
// cleanup, and returns a local v1 client over it.
func OpenWired(t *testing.T, open func() (server.Backend, func() error, error)) *apiv1.ClientWithResponses {
	t.Helper()
	backend, closeRecord, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	client, err := apiclient.Local(APIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// V1Client builds a local v1 client over backend with response contract
// checking enabled.
func V1Client(t *testing.T, backend server.Backend) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(responsecheck.Handler(t, APIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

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
	status, created := record.Call(t, http.MethodPost, "/api/v1/storage", `{"uri": "gs://`+name+`"}`)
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
