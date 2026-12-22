// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestUnknownQueryParameter(t *testing.T) {
	handler := NewHandler(newTestRecord(t).backend)
	for _, route := range []string{"/storage?limit=1&Extra=1", "/storage/work/path?path=atlas&Extra=1"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1"+route, nil))
		var body apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if response.Code != 400 || body.Error.Code != "INVALID_REQUEST" || body.Error.Details["field"] != "Extra" {
			t.Errorf("%s returned %d %s", route, response.Code, response.Body)
		}
	}
}

func TestSchemeSlugWrites(t *testing.T) {
	for _, tc := range []struct {
		method, route, media, body string
		status                     int
	}{
		{"POST", "/storage", "application/json", `{"slug":"ssh","kind": "bucket", "protocol": "s3", "settings":{"bucket":"example-archive","region":"eu-west-1"}}`, 400},
		{"PATCH", "/record/machine", "application/merge-patch+json", `{"slug":"https"}`, 400},
		{"PATCH", "/record/machine", "application/merge-patch+json", `{"slug":"data"}`, 200},
	} {
		handler := NewHandler(newTestRecord(t).backend)
		req := httptest.NewRequest(tc.method, "/api/v1"+tc.route, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.media)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Errorf("%s %s: got %d %s", tc.route, tc.body, response.Code, response.Body)
		}
		if tc.status == 200 {
			var machine apiv1.Machine
			if err := json.Unmarshal(response.Body.Bytes(), &machine); err != nil || machine.Slug != "data" {
				t.Errorf("%s %s: answered %s, want the machine with slug data", tc.route, tc.body, response.Body)
			}
		}
		if tc.status == 400 {
			var body apiv1.Error
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Error.Code != "INVALID_REQUEST" || body.Error.Details["field"] != "slug" {
				t.Errorf("unexpected error %s", response.Body)
			}
		}
	}
}

func TestFilesystemAddReservedHostname(t *testing.T) {
	record := newMachineRecordOn(t, "Https")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(fmt.Sprintf(`{"slug":"work","kind": "filesystem", "settings":{"path":%q}}`, t.TempDir())))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	NewHandler(record.backend).ServeHTTP(response, req)

	var body apiv1.Error
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if response.Code != 400 || body.Error.Code != "SLUG_REQUIRED" || body.Error.Details["reason"] != "reserved" || body.Error.Details["candidate"] != "https" {
		t.Fatalf("got %d %s", response.Code, response.Body)
	}
}
