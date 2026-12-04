// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
)

func TestHeadRefusedBeforeGet(t *testing.T) {
	record := newTestRecord(t)
	called := false
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		called = true
		return nil, nil
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodHead, "/api/v1/machines/-/mounts", nil)
	NewHandler(record.backend).ServeHTTP(response, request)

	if called {
		t.Error("HEAD invoked the GET operation")
	}
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD returned HTTP %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
	if allow := response.Header().Get("Allow"); allow != "GET" {
		t.Fatalf("HEAD returned Allow %q, want GET", allow)
	}

	var body apiv1.Error
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != apiv1.ErrorCode(apierr.CodeInvalidRequest) || body.Error.Message != "method not allowed" {
		t.Fatalf("unexpected HEAD response: %s", response.Body)
	}
}
