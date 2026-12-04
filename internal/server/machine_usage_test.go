// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMachineUsageRouteDecodesPathOnce(t *testing.T) {
	serve := openRefreshHandler(t)
	filesystem := addRefreshFilesystem(t, serve, "work", t.TempDir(), false)

	for _, path := range []string{"%2Fworkspaces%2Fa%20%2520b", "workspaces", "%2Fa%2F%2Fb", "%2Fa%2F.%2Fb", "%2Fa%2F"} {
		t.Run(path, func(t *testing.T) {
			target := "/api/v1/machines/" + filesystemSettings(t, filesystem).MachineID + "/usage?sort=file_count&path=" + path
			want := http.StatusBadRequest
			if path == "%2Fworkspaces%2Fa%20%2520b" {
				want = http.StatusConflict
			}
			response := httptest.NewRecorder()
			serve.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
			if response.Code != want {
				t.Fatalf("status = %d, want %d: %s", response.Code, want, response.Body)
			}
		})
	}
}
