// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

// TestBoundHandlerServesEachRequestItsBackend: one handler answers each
// request from the Backend bound to it, answers a refusal of the bind as
// it is.
func TestBoundHandlerServesEachRequestItsBackend(t *testing.T) {
	records := map[string]testRecord{"a": newTestRecord(t), "b": newTestRecord(t)}
	refusal := apierr.New(apierr.CodeUnauthorized, "who are you", nil)
	handler := NewBoundHandler(func(r *http.Request) (Backend, error) {
		record, found := records[r.Header.Get("X-Record")]
		if !found {
			return Backend{}, refusal
		}
		return record.backend, nil
	}, slog.New(slog.DiscardHandler))

	for _, tc := range []struct {
		record string
		status int
		want   string
	}{
		{"a", http.StatusOK, records["a"].id.String()},
		{"b", http.StatusOK, records["b"].id.String()},
		{"a", http.StatusOK, records["a"].id.String()},
		{"", http.StatusUnauthorized, string(apierr.CodeUnauthorized)},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/storage/work", nil)
		request.Header.Set("X-Record", tc.record)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		var answer struct {
			ID    string
			Error struct{ Code string }
		}
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("record %q: %d %s", tc.record, response.Code, response.Body)
		}
		if got := answer.ID + answer.Error.Code; response.Code != tc.status || got != tc.want {
			t.Errorf("record %q = %d %s, want %d %s", tc.record, response.Code, response.Body, tc.status, tc.want)
		}
	}
}

// TestBoundHandlerRefusesAReadOnlyBackend: a read-only Backend from bind
// is refused rather than served without its read-only refusals; a
// Bucket addition through it is not stored.
func TestBoundHandlerRefusesAReadOnlyBackend(t *testing.T) {
	record := newTestRecord(t)
	readOnly := record.backend
	readOnly.ReadOnly = true
	handler := NewBoundHandler(func(*http.Request) (Backend, error) { return readOnly, nil }, slog.New(slog.DiscardHandler))

	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/storage", strings.NewReader(
		`{"slug":"archive","kind":"bucket","protocol":"s3","settings":{"bucket":"example-archive","region":"eu-west-1"}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Errorf("add through a read-only bound Backend = %d %s, want 500", response.Code, response.Body)
	}

	check := httptest.NewRecorder()
	NewLoggedHandler(record.backend, slog.New(slog.DiscardHandler)).ServeHTTP(check,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/storage/archive", nil))
	if check.Code != http.StatusNotFound {
		t.Errorf("the Bucket added through a read-only bound Backend: %d %s, want 404", check.Code, check.Body)
	}
}

// TestBoundHandlerRefusesAnIncompleteBackend: a Backend from bind that
// cannot be served as it asks is refused before anything is answered, as
// an internal error whose cause is logged. Without a Service there is no
// cursor secret to seal a cursor's anchor under one key across requests;
// a Service without Explore cannot resolve the paths its operations name;
// and a Service and an Explore given different cursor secrets would take
// the path cursors they issue and refuse the entry cursors.
// NewLoggedHandler panics on the last two with the same error.
func TestBoundHandlerRefusesAnIncompleteBackend(t *testing.T) {
	record := newTestRecord(t)
	withoutExplore := record.backend
	withoutExplore.Explore = nil
	mismatched := record.backend
	mismatched.Explore = record.overSecret(t, bytes.Repeat([]byte{2}, storage.MinCursorSecret)).Explore
	for name, test := range map[string]struct {
		backend Backend
		want    error
	}{
		"without a Service":                                         {Backend{Store: record.backend.Store}, errBoundWithoutService},
		"with a Service and no Explore":                             {withoutExplore, errServiceWithoutExplore},
		"with a Service and an Explore given another cursor secret": {mismatched, errCursorSecretsDiffer},
	} {
		var logged bytes.Buffer
		handler := NewBoundHandler(func(*http.Request) (Backend, error) { return test.backend, nil }, slog.New(slog.NewTextHandler(&logged, nil)))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/storage/work/paths", nil))
		if response.Code != http.StatusInternalServerError || !strings.Contains(logged.String(), test.want.Error()) {
			t.Errorf("a bound Backend %s = %d %s, logged %q; want 500 and the cause %q", name, response.Code, response.Body, logged.String(), test.want)
		}

		if test.backend.Service == nil {
			continue
		}
		func() {
			defer func() {
				if value := recover(); value != test.want {
					t.Errorf("NewLoggedHandler of a Backend %s panicked with %v, want %v", name, value, test.want)
				}
			}()
			NewLoggedHandler(test.backend, slog.New(slog.DiscardHandler))
		}()
	}
}

// TestAnEntriesCursorHoldsAcrossHandlersOfOneSecret: the cursor of a
// listing of entries one handler issues is taken by a bound handler over
// a Backend built again with the same cursor secret, as a server
// restarted with the record's configured secret builds it, and refused by
// one built with another secret.
func TestAnEntriesCursorHoldsAcrossHandlersOfOneSecret(t *testing.T) {
	record := newTestRecord(t)
	writeTree(t, record.root, map[string]string{"paged/a.txt": "a", "paged/b.txt": "b"})
	secret := bytes.Repeat([]byte{1}, storage.MinCursorSecret)
	path, limit := "paged", 1
	params := apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Limit: &limit}

	response, err := localClient(t, record.overSecret(t, secret)).ListEntriesWithResponse(t.Context(), "work", &params)
	if err != nil || response.JSON200 == nil || response.JSON200.NextCursor == nil {
		t.Fatalf("the first page = (%v, %s), want one with a next cursor", err, response.Body)
	}
	if got := entryNames(response.JSON200); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("the first page = %v, want [a.txt]", got)
	}
	params.Cursor = response.JSON200.NextCursor

	bound := func(secret []byte) *apiv1.ClientWithResponses {
		backend := record.overSecret(t, secret)
		client, err := apiclient.Local(responsecheck.Handler(t, NewBoundHandler(func(*http.Request) (Backend, error) { return backend, nil }, slog.New(slog.DiscardHandler))))
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	response, err = bound(secret).ListEntriesWithResponse(t.Context(), "work", &params)
	if err != nil || response.JSON200 == nil {
		t.Fatalf("the next page over the same secret = (%v, %s)", err, response.Body)
	}
	if got := entryNames(response.JSON200); !slices.Equal(got, []string{"b.txt"}) || response.JSON200.NextCursor != nil {
		t.Fatalf("the next page over the same secret = %v, next %v; want [b.txt] and no next", got, response.JSON200.NextCursor)
	}

	_, err = bound(bytes.Repeat([]byte{2}, storage.MinCursorSecret)).ListEntriesWithResponse(t.Context(), "work", &params)
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
}

// TestBoundHandlerWithoutALogger: a nil logger is the default logger, so
// a failed bind is answered as an internal error, not a panic.
func TestBoundHandlerWithoutALogger(t *testing.T) {
	handler := NewBoundHandler(func(*http.Request) (Backend, error) { return Backend{}, errors.New("no record") }, nil)
	response := httptest.NewRecorder()
	func() {
		defer func() {
			if value := recover(); value != nil {
				t.Fatalf("a failed bind with a nil logger panicked: %v", value)
			}
		}()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record", nil))
	}()
	if response.Code != http.StatusInternalServerError {
		t.Errorf("a failed bind with a nil logger = %d %s, want 500", response.Code, response.Body)
	}
}

// TestBoundHandlerLogsARecordFailureOfTheBind: a failure of the record
// that bind answers with is the request's answer and is logged once, as
// it is from an operation.
func TestBoundHandlerLogsARecordFailureOfTheBind(t *testing.T) {
	var logged bytes.Buffer
	failure := apierr.Wrap(apierr.CodeUnavailable, "the record cannot be read", nil, apierr.RecordFailure(errors.New("disk I/O error")))
	handler := NewBoundHandler(func(*http.Request) (Backend, error) { return Backend{}, failure }, slog.New(slog.NewTextHandler(&logged, nil)))

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Errorf("a bind that fails on the record = %d %s, want 503", response.Code, response.Body)
	}
	if got := strings.Count(logged.String(), `msg="record failure"`); got != 1 || !strings.Contains(logged.String(), "disk I/O error") {
		t.Errorf("logged %d record failures, want 1 naming its cause:\n%s", got, logged.String())
	}
}
