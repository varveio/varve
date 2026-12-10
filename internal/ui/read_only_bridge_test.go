// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/varve/internal/server"
)

// TestReadOnlyBridgeAnswersAsItsAPI walks every operation of the contract
// through the bridge of a read-only server and straight to its API
// handler: the bridge answers each as the API does, so the operations a
// read-only server answers and refuses are its API's alone and cannot
// drift. A server that writes keeps the bridge's own list, which refuses
// some of them.
func TestReadOnlyBridgeAnswersAsItsAPI(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	api := server.NewHandler(server.Backend{ReadOnly: true})
	bridge := newHandler(nil, api, testHosts(), "", "", "", time.Now(), time.Now, false)
	bridge.readOnly = readOnlyAPI(api)
	writable := newHandler(nil, api, testHosts(), "", "", "", time.Now(), time.Now, false)
	parameter := regexp.MustCompile(`\{[a-z_]+\}`)

	ask := func(handler http.Handler, method, target string) (int, string) {
		var request *http.Request
		if method == http.MethodGet || method == http.MethodDelete {
			request = newOriginRequest(method, testHost, target, nil)
		} else {
			request = newOriginRequest(method, testHost, target, strings.NewReader(`{}`))
			request.Header.Set("Content-Type", "application/json")
			if method == http.MethodPatch {
				request.Header.Set("Content-Type", "application/merge-patch+json")
			}
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var envelope struct{ Error struct{ Code string } }
		_ = json.Unmarshal(response.Body.Bytes(), &envelope)
		return response.Code, envelope.Error.Code
	}

	refusedByTheList, readOnlyRefusals, passed := 0, 0, 0
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			target := "/api/v1" + parameter.ReplaceAllString(path, "archive")
			status, code := ask(bridge, method, target)
			apiStatus, apiCode := ask(api, method, target)
			if status != apiStatus || code != apiCode {
				t.Errorf("%s %s (%s): bridge %d %s, API %d %s", method, target, op.OperationID, status, code, apiStatus, apiCode)
			}
			if code == "READ_ONLY" {
				readOnlyRefusals++
			} else {
				passed++
			}
			if status, _ := ask(writable, method, target); status == http.StatusMethodNotAllowed {
				refusedByTheList++
			}
		}
	}
	if readOnlyRefusals == 0 || passed == 0 {
		t.Errorf("%d operations refused READ_ONLY and %d passed to their handler, want some of each", readOnlyRefusals, passed)
	}
	if refusedByTheList == 0 {
		t.Error("the bridge of a server that writes refused no operation: it no longer keeps its own list")
	}

	for _, target := range []string{"/api/v1/storage/a%2Fb/usage", "/api/v1/storage/%61rchive"} {
		if status, _ := ask(bridge, http.MethodGet, target); status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want the bridge's refusal of an escaped path", target, status)
		}
	}
}
