// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestMachineUsageRouteDecodesPathOnce(t *testing.T) {
	serve := openRefreshHandler(t)
	filesystem := addRefreshFilesystem(t, serve, "work", t.TempDir(), false)

	// A path the route decodes once is a valid absolute path, which the
	// machine, with no inventory attached, cannot answer; one it refuses
	// names the path as decoded once.
	for _, test := range []struct {
		path, code, decoded string
		status              int
	}{
		{"%2Fworkspaces%2Fa%20%2520b", "INVENTORY_REQUIRED", "", http.StatusConflict},
		{"workspaces", "INVALID_PATH", "workspaces", http.StatusBadRequest},
		{"%2Fa%2F%2Fb", "INVALID_PATH", "/a//b", http.StatusBadRequest},
		{"%2Fa%2F.%2Fb", "INVALID_PATH", "/a/./b", http.StatusBadRequest},
		{"%2Fa%2F", "INVALID_PATH", "/a/", http.StatusBadRequest},
	} {
		t.Run(test.path, func(t *testing.T) {
			target := "/api/v1/machines/" + filesystemSettings(t, filesystem).MachineID + "/usage?sort=files&path=" + test.path
			response := httptest.NewRecorder()
			serve.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
			var failure apiv1.Error
			if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || response.Code != test.status || string(failure.Error.Code) != test.code {
				t.Fatalf("answer = %d %s, want %d %s", response.Code, response.Body, test.status, test.code)
			}
			if path, _ := failure.Error.Details["path"].(string); test.decoded != "" && path != test.decoded {
				t.Fatalf("details = %v, want path %q", failure.Error.Details, test.decoded)
			}
		})
	}
}
