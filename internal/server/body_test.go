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

// TestPublishBodyBudget sends completePathRefresh a body past the server's
// body budget, which it reads as a request, and one past its own, which it
// refuses with 413 naming that budget: its body grows with the registered
// paths it serves.
func TestPublishBodyBudget(t *testing.T) {
	const prefix = `{"plan_token":"x","paths":[],"results":[]}`
	const target = "/api/v1/storage/work/path/refresh/complete?path=a"

	// A body within its budget is read as a request, which passes the
	// body's checks: this server reads no client's refresh, so it is
	// then NOT_IMPLEMENTED.
	readAsRequest := func(name string, response *httptest.ResponseRecorder, envelope apiv1.Error) {
		t.Helper()
		if response.Code != http.StatusNotImplemented || envelope.Error.Code != "NOT_IMPLEMENTED" {
			t.Errorf("%s: HTTP %d %v, want it read as a request, past the body's checks", name, response.Code, envelope.Error)
		}
	}
	response, envelope := serveRequest(t, http.MethodPost, target, prefix+strings.Repeat(" ", 2*maxBodyBytes))
	readAsRequest("body past the server's budget", response, envelope)

	atBudget := prefix + strings.Repeat(" ", maxPublishBodyBytes-len(prefix))
	response, envelope = serveRequest(t, http.MethodPost, target, atBudget)
	readAsRequest("body at its budget", response, envelope)
	response, envelope = serveRequest(t, http.MethodPost, target, atBudget+" ")
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body one byte over its budget: HTTP %d, want 413", response.Code)
	}
	if limit, ok := envelope.Error.Details["limit_bytes"].(float64); !ok || limit != maxPublishBodyBytes {
		t.Errorf("body one byte over its budget: details %v, want limit_bytes %d", envelope.Error.Details, maxPublishBodyBytes)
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

// TestRequestBodyMemberRefusals sends bodies whose members break their
// schema: each is INVALID_REQUEST whose details name exactly the member at
// fault, as the request spells it, and nothing else. A null body has empty
// details, while an empty member name is itself a field. The form of a body
// is checked before its query, so a fault of the body is the one named when
// the query lacks a path or has a parameter the operation does not take.
func TestRequestBodyMemberRefusals(t *testing.T) {
	for _, tc := range []struct {
		target, body, field string
		message             string // when set, the exact message
	}{
		{"/api/v1/storage", `{"zebra":1}`, "zebra", ""},
		{"/api/v1/storage", `{"zebra":1,"aardvark":2}`, "zebra", ""},
		{"/api/v1/storage", `{"zebra":1,"kind":"bucket","kind":"filesystem"}`, "kind", ""},
		{"/api/v1/storage/review/paths", `{"zebra":1,"aardvark":2}`, "zebra", ""},
		{"/api/v1/storage/review/paths/batch", `{"items":[{"path":"a","zebra":1}]}`, "items[0].zebra", ""},
		{"/api/v1/storage/review/paths/batch", `{"items":[{"path":"a","zebra":1}],"aardvark":2}`, "items[0].zebra", ""},
		{"/api/v1/paths/query", `{"zebra":1}`, "zebra", ""},
		{"/api/v1/paths/query", `{"filter":{"bogus":1}}`, "filter.bogus", ""},
		{"/api/v1/paths/query", `{"filter":{"size_bytes":{"gte":1}}}`, "filter.size_bytes", ""},
		{"/api/v1/paths/query", `{"filter":{"machine":{"id":"m","bogus":1}}}`, "filter.machine.bogus", ""},
		{"/api/v1/paths/query", `{"filter":{"zebra":1},"aardvark":2}`, "filter.zebra", ""},
		{"/api/v1/paths/query", `{"":1}`, "", ""},
		{"/api/v1/storage/review/path/refresh?path=a", `{"zebra":1}`, "zebra", ""},
		{"/api/v1/storage/review/path/refresh?path=a", `{"source":null}`, "source", ""},
		{"/api/v1/paths/query", `{"filter":{"machine":null}}`, "filter.machine", ""},
		{"/api/v1/cloud-accounts", `{"zebra":1,"aardvark":2}`, "zebra", ""},
		{"/api/v1/cloud-accounts", `{"aws":{"zebra":1},"aardvark":2}`, "aws.zebra", ""},
		{"/api/v1/cloud-accounts", `{"zebra":1,"name":"a","name":"b"}`, "name", ""},

		{"/api/v1/storage/bucket/paths", `{}`, "path", ""},
		{"/api/v1/storage/bucket/paths/batch", `{}`, "items", ""},
		{"/api/v1/paths/query", `{"filter":{"machine":{}}}`, "filter.machine.id", ""},
		{"/api/v1/storage/bucket/paths", `null`, "", ""},

		// A value the decoder cannot hold is named by its wire member.
		{"/api/v1/storage/work/paths", `{"path":"atlas","attributes":{"x":1e309}}`, "attributes", ""},
		{"/api/v1/storage/work/paths", `{"path":"atlas","tags":5}`, "tags", ""},

		// The body before the query.
		{"/api/v1/storage/work/path/refresh", `{"source":null}`, "source", `can't decode JSON body: member "source" is null`},
		{"/api/v1/storage/work/path/refresh", `{"max_duration_seconds":0}`, "max_duration_seconds", ""},
		{"/api/v1/storage/work/path/refresh", `{"source":"bogus"}`, "source", ""},
		{"/api/v1/storage/work/path/refresh", `{"expected_inventory_id":"broken"}`, "expected_inventory_id", ""},
		{"/api/v1/storage/work/path/refresh", `{"inventory_id":"broken"}`, "inventory_id", ""},
		{"/api/v1/storage/archive/path/refresh", `{"source": "live", "source": "inventory"}`, "source", ""},
		{"/api/v1/storage/archive/path/refresh?path=data&bogus=1", `{"source": "live", "source": "inventory"}`, "source", ""},
	} {
		response, envelope := serveRequest(t, http.MethodPost, tc.target, tc.body)

		if response.Code != http.StatusBadRequest || envelope.Error.Code != "INVALID_REQUEST" {
			t.Errorf("POST %s %s: HTTP %d %s, want 400 INVALID_REQUEST", tc.target, tc.body, response.Code, envelope.Error.Code)
			continue
		}
		if tc.body == "null" {
			if envelope.Error.Details == nil || len(envelope.Error.Details) != 0 {
				t.Errorf("POST %s %s: details %#v, want {}", tc.target, tc.body, envelope.Error.Details)
			}
			continue
		}
		if got := envelope.Error.Details["field"]; got != tc.field || len(envelope.Error.Details) != 1 {
			t.Errorf("POST %s %s: details %v, want field %q", tc.target, tc.body, envelope.Error.Details, tc.field)
		}
		if tc.message != "" && envelope.Error.Message != tc.message {
			t.Errorf("POST %s %s: message %q, want %q", tc.target, tc.body, envelope.Error.Message, tc.message)
		}
	}
}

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

	// Backend{} implements no operation: reaching it is NOT_IMPLEMENTED.
	unframed, chunked := answers[false], answers[true]
	if unframed.Code != http.StatusNotImplemented || !strings.Contains(unframed.Body.String(), `"code":"NOT_IMPLEMENTED"`) {
		t.Fatalf("Content-Length: 0 answered HTTP %d %s, want the operation's NOT_IMPLEMENTED", unframed.Code, unframed.Body)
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
