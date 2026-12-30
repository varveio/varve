// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"net/url"
	"testing"
)

// TestPublicBucketOptionRefusals refuses, on every public Bucket operation
// and before any provider is read, an option that is not one NAME=VALUE for
// its name, and one a Bucket the record does not hold is not read with: an
// option that costs its reader, or names a credential.
func TestPublicBucketOptionRefusals(t *testing.T) {
	record := newTestRecord(t)
	handler := NewHandler(record.backend)
	for _, test := range []struct {
		name    string
		options []string
		field   string
	}{
		{"no value", []string{"region"}, "option"},
		{"no name", []string{"=eu-west-1"}, "option"},
		{"repeated", []string{"region=eu-west-1", "region=eu-west-1"}, "option"},
		{"costs", []string{"requester_pays=true"}, "options.requester_pays"},
		{"credential", []string{"region=eu-west-1", "profile=lab"}, "options.profile"},
		{"endpoint", []string{"endpoint_url=https://minio.example"}, "options.endpoint_url"},
		{"unknown", []string{"zebra=x"}, "options.zebra"},
		{"not a region", []string{"region=eu_west_1"}, "options.region"},
	} {
		t.Run(test.name, func(t *testing.T) {
			query := url.Values{"uri": {"s3://example-public/atlas/"}, "option": test.options}.Encode()
			for _, operation := range []string{"usage", "path-patterns", "entries"} {
				status, answer := serveJSON(t, handler, http.MethodGet, "/api/v1/public-bucket/"+operation+"?"+query, "")
				failure, _ := answer["error"].(map[string]any)
				if status != http.StatusBadRequest || failure["code"] != "INVALID_REQUEST" {
					t.Fatalf("%s: %d %v, want 400 INVALID_REQUEST", operation, status, answer)
				}
				wantJSON(t, failure["details"], `{"field": "`+test.field+`"}`)
			}
		})
	}
}

// TestPublicBucketAliasRefusals refuses non-public, pending, or
// option-tainted alias URIs on every public Bucket operation before any
// provider or discovery request is made.
func TestPublicBucketAliasRefusals(t *testing.T) {
	record := newTestRecord(t)
	handler := NewHandler(record.backend)
	for _, test := range []struct {
		name    string
		uri     string
		options []string
		field   string
	}{
		{"r2", "r2://example-public/logs/", nil, "uri"},
		{"bare b2", "b2://example-public/logs/", nil, "uri"},
		{"b2 invalid region", "b2://example-public/logs/", []string{"region=us-east-1"}, "options.region"},
		{"t3 custom endpoint", "t3://example-public/logs/", []string{"endpoint_url=https://evil.example"}, "options.endpoint_url"},
		{"t3 profile", "t3://example-public/logs/", []string{"profile=prod"}, "options.profile"},
		{"t3 costs", "t3://example-public/logs/", []string{"requester_pays=true"}, "options.requester_pays"},
	} {
		t.Run(test.name, func(t *testing.T) {
			query := url.Values{"uri": {test.uri}, "option": test.options}.Encode()
			for _, operation := range []string{"usage", "path-patterns", "entries"} {
				status, answer := serveJSON(t, handler, http.MethodGet, "/api/v1/public-bucket/"+operation+"?"+query, "")
				failure, _ := answer["error"].(map[string]any)
				if status != http.StatusBadRequest || failure["code"] != "INVALID_REQUEST" {
					t.Fatalf("%s: %d %v, want 400 INVALID_REQUEST", operation, status, answer)
				}
				wantJSON(t, failure["details"], `{"field": "`+test.field+`"}`)
			}
		})
	}
}
