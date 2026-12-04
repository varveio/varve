// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
)

func TestBodilessRequestsReachV1API(t *testing.T) {
	backend, closeBackend, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeBackend(); err != nil {
			t.Error(err)
		}
	})

	handler := newTestHandler(fstest.MapFS{}, service.NewAPIHandler(backend), time.Now())
	const inventoryID = "inv_d6jd41gfctc5g3p2m7j0"
	const inventory = "/api/v1/inventories/" + inventoryID

	for _, test := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/v1/inventories", http.StatusOK},
		{http.MethodGet, inventory, http.StatusNotFound},
		{http.MethodPost, inventory + "/cancel", http.StatusNotFound},
		{http.MethodPost, inventory + "/resume", http.StatusNotFound},
		{http.MethodGet, "/api/v1/machines/-/mounts", http.StatusOK},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := newOriginRequest(test.method, testHost, test.path, nil)
			request.Header.Set(SessionHeader, "session")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, test.want, response.Body)
			}
			if test.want == http.StatusNotFound {
				var body apiv1.Error
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				const wantMessage = `no inventory is called "` + inventoryID + `"`
				if body.Error.Code != apiv1.ErrorCodeINVENTORYNOTFOUND || body.Error.Message != wantMessage {
					t.Errorf("error = (%q, %q), want (%q, %q)", body.Error.Code, body.Error.Message, apiv1.ErrorCodeINVENTORYNOTFOUND, wantMessage)
				}
			}
		})
	}

	t.Run("refuse a body on cancel", func(t *testing.T) {
		request := newOriginRequest(http.MethodPost, testHost, inventory+"/cancel", strings.NewReader("{}"))
		request.Header.Set(SessionHeader, "session")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		if response.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405; body = %s", response.Code, response.Body)
		}
	})
}
