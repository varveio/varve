// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestStoragePricingAnswers(t *testing.T) {
	data, err := os.ReadFile("../objprice/testdata/storage-pricing.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Bucket  json.RawMessage
		Pricing json.RawMessage
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}

	record := newTestRecord(t)
	handler := NewHandler(record.backend)
	const storageRoute = "/api/v1/storage"
	type storageJSON = map[string]json.RawMessage
	request := func(t *testing.T, method, path, body string, status int, answer any) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if method == http.MethodPatch {
			req.Header.Set("Content-Type", "application/merge-patch+json")
		} else if body != "" {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Body = http.NoBody
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), answer); err != nil {
			t.Fatal(err)
		}
	}
	type receipt struct {
		Storage storageJSON
	}
	var bucket, filesystem receipt
	request(t, http.MethodPost, storageRoute, string(fixture.Bucket), http.StatusCreated, &bucket)
	request(t, http.MethodPost, storageRoute, `{"slug":"work","kind": "filesystem", "settings":{"path":`+jsonText(t, record.root)+`}}`, http.StatusOK, &filesystem)

	assertPricing := func(t *testing.T, got storageJSON, want json.RawMessage) {
		t.Helper()
		if got["pricing"] == nil {
			t.Fatal("pricing member is missing")
		}
		wantJSON(t, got["pricing"], string(want))
	}
	t.Run("add", func(t *testing.T) {
		assertPricing(t, filesystem.Storage, json.RawMessage("null"))
		assertPricing(t, bucket.Storage, fixture.Pricing)
	})
	t.Run("list", func(t *testing.T) {
		var page struct{ Items []storageJSON }
		request(t, http.MethodGet, storageRoute, "", http.StatusOK, &page)
		if len(page.Items) != 2 {
			t.Fatalf("want two storages, got %v", page.Items)
		}
		for _, item := range page.Items {
			want := fixture.Pricing
			if string(item["slug"]) == `"work"` {
				want = json.RawMessage("null")
			}
			assertPricing(t, item, want)
		}
	})

	for _, tc := range []struct {
		name, method, body string
	}{
		{"get", http.MethodGet, ""},
		{"update", http.MethodPatch, `{"description":"updated"}`},
		{"remove", http.MethodDelete, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, item := range []struct {
				slug string
				want json.RawMessage
			}{
				{"work", json.RawMessage("null")},
				{"archive", fixture.Pricing},
			} {
				path := storageRoute + "/" + item.slug
				var got storageJSON
				if tc.method == http.MethodDelete {
					var removed receipt
					request(t, tc.method, path+"?force=true", tc.body, http.StatusOK, &removed)
					got = removed.Storage
				} else {
					request(t, tc.method, path, tc.body, http.StatusOK, &got)
				}
				assertPricing(t, got, item.want)
			}
		})
	}
}
