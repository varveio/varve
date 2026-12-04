// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/server"
)

// TestRequestTimestampTakesAnyRFC3339Instant sends a paths query whose
// registered_at lower bound is spelled several ways. Every RFC 3339
// date-time with at most nine fractional digits and a UTC year from 0000
// to 9999 passes binding and reaches the operation, which the zero backend
// answers NOT_IMPLEMENTED; more digits, a leap second, a year outside that
// range, or a spelling that is not RFC 3339, is INVALID_REQUEST naming the
// member, before any instant is rounded.
func TestRequestTimestampTakesAnyRFC3339Instant(t *testing.T) {
	handler := server.NewHandler(server.Backend{})
	cases := []struct {
		at   string
		code string
	}{
		{"2026-01-01T00:00:00.123456789Z", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00+01:00", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00.000000000+00:00", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00.5Z", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00.123-05:30", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00Z", "NOT_IMPLEMENTED"},
		{"2026-01-01t00:00:00.5z", "NOT_IMPLEMENTED"},
		{"0000-01-01T00:00:00Z", "NOT_IMPLEMENTED"},
		{"9999-12-31T23:59:59.999999999Z", "NOT_IMPLEMENTED"},
		{"2026-01-01T00:00:00.1234567899Z", "INVALID_REQUEST"},
		{"2026-01-01T00:00:00,5Z", "INVALID_REQUEST"},
		{"2026-01-01T00:00:00", "INVALID_REQUEST"},
		{"2026-01-01 00:00:00Z", "INVALID_REQUEST"},
		{"2026-01-01T0:00:00Z", "INVALID_REQUEST"},
		{"2026-01-01T0:00:00.1234567899Z", "INVALID_REQUEST"},
		{"2026-01-01T00:00:00+24:60", "INVALID_REQUEST"},
		{"2016-12-31T23:59:60Z", "INVALID_REQUEST"},
		{"9999-12-31T23:59:59-01:00", "INVALID_REQUEST"},
		{"0000-01-01T00:00:00+01:00", "INVALID_REQUEST"},
	}

	for _, c := range cases {
		body := `{"filter":{"registered_at":{"gte":"` + c.at + `"}}}`
		request := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		var envelope struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s: answer %d %s", c.at, response.Code, response.Body)
		}

		if envelope.Error.Code != c.code {
			t.Errorf("%s: answer %d %s, want %s", c.at, response.Code, response.Body, c.code)
			continue
		}
		if c.code == "INVALID_REQUEST" && envelope.Error.Details["field"] != "filter.registered_at.gte" {
			t.Errorf("%s: details %v, want field filter.registered_at.gte", c.at, envelope.Error.Details)
		}
	}
}
