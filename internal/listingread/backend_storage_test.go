// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
)

// wiredServer serves backend through the handler the command line builds
// and answers each request's status and decoded body.
func wiredServer(t *testing.T, backend server.Backend) func(method, target, body string) (int, map[string]any) {
	handler := responsecheck.Handler(t, apiHandler(backend))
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
		handler.ServeHTTP(response, request)

		var decoded map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s %s: %s: %v", method, target, response.Body, err)
		}
		return response.Code, decoded
	}
}
