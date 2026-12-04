// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestUnregisterRefusesABody sends unregisterPath, which takes no body, a
// body asking for a dry run: it is refused for that member and the path
// stays registered.
func TestUnregisterRefusesABody(t *testing.T) {
	record := newTestRecord(t)
	handler := NewHandler(record.backend)
	client := localClient(t, record.backend)
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas", Refresh: &off}); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/storage/work/path?path=atlas", strings.NewReader(`{"dry_run":true}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d %s, want 400", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), `"code":"INVALID_REQUEST"`) || !strings.Contains(response.Body.String(), `"field":"dry_run"`) {
		t.Fatalf("answer %s, want INVALID_REQUEST naming dry_run", response.Body)
	}
	if shown := getPath(t, client, "atlas"); shown.Path != "atlas" {
		t.Fatalf("after the refusal the path reads %+v", shown)
	}
}

// TestRefreshBodyBeforeQuery sends refreshPath a body its schema refuses
// and no path in the query: the body's fault, naming source, is the one
// reported, and not the missing path.
func TestRefreshBodyBeforeQuery(t *testing.T) {
	response, envelope := serveRequest(t, http.MethodPost, "/api/v1/storage/work/path/refresh", `{"source":null}`)
	if response.Code != http.StatusBadRequest || envelope.Error.Code != apiv1.ErrorCodeINVALIDREQUEST {
		t.Fatalf("HTTP %d %+v, want 400 INVALID_REQUEST", response.Code, envelope.Error)
	}
	if want := `can't decode JSON body: member "source" is null`; envelope.Error.Message != want {
		t.Fatalf("message %q, want %q", envelope.Error.Message, want)
	}
	if field, _ := envelope.Error.Details["field"].(string); field == "path" {
		t.Fatalf("details %v name the query's path", envelope.Error.Details)
	}
}

// emptyBodyRequest is a request with a JSON Content-Type and zero body
// bytes, framed as Content-Length: 0 or, when chunked, as an empty chunked
// stream, each as the server receives it.
func emptyBodyRequest(method, target string, chunked bool) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(""))
	request.Header.Set("Content-Type", "application/json")
	if chunked {
		request.ContentLength = -1
		request.TransferEncoding = []string{"chunked"}
	} else {
		request.Body = http.NoBody
	}
	return request
}

// TestRefreshTakesAnEmptyChunkedBody sends refreshPath, whose body is
// optional, no body framed both ways: the empty chunked body is answered as
// Content-Length: 0 is, past the body checks to the operation.
func TestRefreshTakesAnEmptyChunkedBody(t *testing.T) {
	handler := NewHandler(Backend{})
	answers := map[bool]*httptest.ResponseRecorder{}
	for _, chunked := range []bool{false, true} {
		answers[chunked] = httptest.NewRecorder()
		handler.ServeHTTP(answers[chunked], emptyBodyRequest(http.MethodPost, "/api/v1/storage/work/path/refresh?path=atlas", chunked))
	}

	unframed, chunked := answers[false], answers[true]
	if unframed.Code == http.StatusBadRequest {
		t.Fatalf("Content-Length: 0 answered HTTP %d %s", unframed.Code, unframed.Body)
	}
	if chunked.Code != unframed.Code || chunked.Body.String() != unframed.Body.String() {
		t.Fatalf("chunked: HTTP %d %s, want HTTP %d %s as with Content-Length: 0", chunked.Code, chunked.Body, unframed.Code, unframed.Body)
	}
}

// TestRegisterRefusesAnEmptyChunkedBody sends registerPath, whose body is
// required, an empty chunked body: it is refused as not JSON.
func TestRegisterRefusesAnEmptyChunkedBody(t *testing.T) {
	request := emptyBodyRequest(http.MethodPost, "/api/v1/storage/work/paths", true)
	response := httptest.NewRecorder()
	NewHandler(Backend{}).ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d %s, want 400", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), `"code":"INVALID_REQUEST"`) || !strings.Contains(response.Body.String(), `"message":"invalid JSON body"`) {
		t.Fatalf("answer %s, want INVALID_REQUEST invalid JSON body", response.Body)
	}
}
