// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func serveRequest(t *testing.T, method, target, body string) (*httptest.ResponseRecorder, apiv1.Error) {
	t.Helper()

	contentType := ""
	if body != "" {
		contentType = "application/json"
	}
	return serveTyped(t, method, target, contentType, body)
}

func serveTyped(t *testing.T, method, target, contentType, body string) (*httptest.ResponseRecorder, apiv1.Error) {
	t.Helper()

	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	NewHandler(Backend{}).ServeHTTP(response, request)

	var envelope apiv1.Error
	if response.Code >= 400 && method != http.MethodHead {
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s %s: error body: %v: %s", method, target, err, response.Body)
		}
	}

	return response, envelope
}

func TestWrongMethodOnKnownRoute(t *testing.T) {
	for _, tc := range []struct {
		method, target, allow string
	}{
		{http.MethodPut, "/api/v1/storage/work/path?path=atlas", "DELETE, GET, PATCH"},
		{http.MethodPost, "/api/v1/storage/work", "DELETE, GET, PATCH"},
		{http.MethodDelete, "/api/v1/storage", "GET, POST"},
		{http.MethodGet, "/api/v1/paths/query", "POST"},
		{http.MethodHead, "/api/v1/machines/-/mounts", "GET"},
	} {
		response, envelope := serveRequest(t, tc.method, tc.target, "")

		if response.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: HTTP %d, want 405", tc.method, tc.target, response.Code)
		}
		if got := response.Header().Get("Allow"); got != tc.allow {
			t.Errorf("%s %s: Allow %q, want %q", tc.method, tc.target, got, tc.allow)
		}
		if tc.method != http.MethodHead && envelope.Error.Code != "INVALID_REQUEST" {
			t.Errorf("%s %s: code %q, want INVALID_REQUEST", tc.method, tc.target, envelope.Error.Code)
		}
	}
}

func TestUnknownRouteNotFoundWhateverTheMethod(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodHead} {
		response, envelope := serveRequest(t, method, "/api/v1/missing", "")

		if response.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", method, response.Code)
		}
		if got := response.Header().Get("Allow"); got != "" {
			t.Errorf("%s: Allow %q on an unknown route", method, got)
		}
		if method != http.MethodHead && envelope.Error.Code != "NOT_FOUND" {
			t.Errorf("%s: code %q, want NOT_FOUND", method, envelope.Error.Code)
		}
	}
}

func TestBodyBudget(t *testing.T) {
	const prefix = `{"path":""}`
	atBudget := prefix + strings.Repeat(" ", maxBodyBytes-len(prefix))

	response, envelope := serveRequest(t, http.MethodPost, "/api/v1/storage/work/paths", atBudget)
	if response.Code != http.StatusNotImplemented {
		t.Errorf("body at the budget: HTTP %d %s, want 501 from the operation", response.Code, envelope.Error.Code)
	}

	response, envelope = serveRequest(t, http.MethodPost, "/api/v1/storage/work/paths", atBudget+" ")
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("body one byte over: HTTP %d, want 413", response.Code)
	}
	if envelope.Error.Code != "INVALID_REQUEST" {
		t.Errorf("body one byte over: code %q, want INVALID_REQUEST", envelope.Error.Code)
	}
	if limit, ok := envelope.Error.Details["limit_bytes"].(float64); !ok || limit != maxBodyBytes {
		t.Errorf("body one byte over: details %v, want limit_bytes %d", envelope.Error.Details, maxBodyBytes)
	}
	if _, ok := envelope.Error.Details["field"]; ok {
		t.Errorf("body one byte over: details %v name a field", envelope.Error.Details)
	}
	if !strings.Contains(envelope.Error.Message, "1048576 bytes") {
		t.Errorf("body one byte over: message %q does not name the budget", envelope.Error.Message)
	}
}

func TestBodyBudgetBeforeOtherFaults(t *testing.T) {
	const prefix = `{"path":""}`
	atBudget := prefix + strings.Repeat(" ", maxBodyBytes-len(prefix))
	overBudget := atBudget + " "

	for _, tc := range []struct {
		name, query, contentType, message, field string
	}{
		{"wrong media type", "", "text/plain", "expected Content-Type application/json", ""},
		{"unknown query parameter", "?unexpected=1", "application/json", "unknown query parameter", "unexpected"},
		{"both", "?unexpected=1", "text/plain", "expected Content-Type application/json", ""},
	} {
		target := "/api/v1/storage/work/paths" + tc.query

		response, envelope := serveTyped(t, http.MethodPost, target, tc.contentType, overBudget)
		if response.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s, body over: HTTP %d %q, want 413", tc.name, response.Code, envelope.Error.Message)
		}
		if limit, ok := envelope.Error.Details["limit_bytes"].(float64); !ok || limit != maxBodyBytes {
			t.Errorf("%s, body over: details %v, want limit_bytes %d", tc.name, envelope.Error.Details, maxBodyBytes)
		}

		response, envelope = serveTyped(t, http.MethodPost, target, tc.contentType, atBudget)
		if response.Code != http.StatusBadRequest || envelope.Error.Message != tc.message {
			t.Errorf("%s, body at the budget: HTTP %d %q, want 400 %q", tc.name, response.Code, envelope.Error.Message, tc.message)
		}
		if field, _ := envelope.Error.Details["field"].(string); field != tc.field {
			t.Errorf("%s, body at the budget: details %v, want field %q", tc.name, envelope.Error.Details, tc.field)
		}
	}
}

// TestRequestTypeErrorNamesTheWireMember registers a path whose attribute
// or tags JSON cannot decode. The refusal names the member as the request
// spells it, not the Go struct the decoder fills.
func TestRequestTypeErrorNamesTheWireMember(t *testing.T) {
	for _, tc := range []struct {
		body, field string
	}{
		{`{"path":"atlas","attributes":{"x":1e309}}`, "attributes"},
		{`{"path":"atlas","tags":5}`, "tags"},
	} {
		response, envelope := serveRequest(t, http.MethodPost, "/api/v1/storage/work/paths", tc.body)

		if response.Code != http.StatusBadRequest || envelope.Error.Code != "INVALID_REQUEST" {
			t.Errorf("%s: HTTP %d %s, want 400 INVALID_REQUEST", tc.body, response.Code, response.Body)
			continue
		}
		if field := envelope.Error.Details["field"]; field != tc.field {
			t.Errorf("%s: details.field %v, want %s", tc.body, field, tc.field)
		}
	}
}

// A body past the budget is within it only by the length of its own
// "cursor" member, spelled so, as the body writes it.
func TestBodyLimitLeavesOutTheCursorAlone(t *testing.T) {
	// body is `{"path":"…","NAME":VALUE}`, rest bytes long without that
	// member.
	body := func(rest int, name, value string) string {
		return `{"path":"` + strings.Repeat("p", rest-len(`{"path":""}`)) + `","` + name + `":` + value + `}`
	}
	cursor := `"` + strings.Repeat("c", 500) + `"`

	for _, test := range []struct {
		name string
		data string
		want bool
	}{
		{"at the budget without a cursor", strings.Repeat(" ", maxBodyBytes), true},
		{"over the budget without a cursor", `{"path":"` + strings.Repeat("p", maxBodyBytes) + `"}`, false},
		{"at the budget besides its cursor", body(maxBodyBytes, "cursor", cursor), true},
		{"one byte over besides its cursor", body(maxBodyBytes+1, "cursor", cursor), false},
		{"a cursor in another case", body(maxBodyBytes, "CURSOR", cursor), false},
		{"a cursor of invalid UTF-8", body(maxBodyBytes+100, "cursor", `"`+strings.Repeat("\xff", 500)+`"`), false},
		{"a null cursor", body(maxBodyBytes, "cursor", "null"), false},
		{"a cursor that is a number", body(maxBodyBytes, "cursor", strings.Repeat("7", 500)), false},
		{"not an object", `[` + strings.Repeat(" ", maxBodyBytes) + `]`, false},
	} {
		if got := withinBodyLimit([]byte(test.data)); got != test.want {
			t.Errorf("%s (%d bytes): within the limit = %v, want %v", test.name, len(test.data), got, test.want)
		}
	}
}

// A body is refused, before it is read as its operation's, when its media
// type is not the operation's: a PATCH takes a merge patch and nothing
// else, and any other body JSON.
func TestBodyMediaTypeIsItsOperations(t *testing.T) {
	for _, test := range []struct {
		method, target, media string
		refused               string
	}{
		{http.MethodPatch, "/api/v1/record/machine", "application/json", "expected Content-Type application/merge-patch+json"},
		{http.MethodPatch, "/api/v1/record/machine", "text/plain", "expected Content-Type application/merge-patch+json"},
		{http.MethodPatch, "/api/v1/record/machine", "", "expected Content-Type application/merge-patch+json"},
		{http.MethodPatch, "/api/v1/record/machine", "application/merge-patch+json", ""},
		{http.MethodPatch, "/api/v1/record/machine", "application/merge-patch+json; charset=utf-8", ""},
		{http.MethodPost, "/api/v1/storage/work/paths", "application/merge-patch+json", "expected Content-Type application/json"},
		{http.MethodPost, "/api/v1/storage/work/paths", "application/json", ""},
	} {
		response, envelope := serveTyped(t, test.method, test.target, test.media, `{}`)
		refused := response.Code == http.StatusBadRequest && strings.HasPrefix(envelope.Error.Message, "expected Content-Type")
		if test.refused == "" && refused {
			t.Errorf("%s %s as %q: refused for its media type: %s", test.method, test.target, test.media, envelope.Error.Message)
		}
		if test.refused != "" && (!refused || envelope.Error.Message != test.refused) {
			t.Errorf("%s %s as %q: HTTP %d %q, want 400 %q", test.method, test.target, test.media, response.Code, envelope.Error.Message, test.refused)
		}
	}
}
