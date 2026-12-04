// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestInventoryAcceptsBucketURI(t *testing.T) {
	const (
		bucketID      = "bk_d6jc2u0fctc5g3p2m7hg"
		bucket        = `{"id":"` + bucketID + `","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-results","settings":{"bucket":"example-results","region":"us-east-1"}}`
		storageList   = "GET /api/v1/storage"
		inventoryList = "GET /api/v1/inventories"
		create        = "POST /api/v1/storage/" + bucketID + "/inventories"
		importListing = create + "/import"
	)
	for _, tc := range []struct {
		name  string
		args  []string
		write string
		query string
	}{
		{"create", []string{"create", "s3://example-results", "--no-wait"}, create + " {}", ""},
		{"import", []string{"import", "s3://example-results/", nativeFixturePath("/runs/a")}, importListing + ` {"location":` + nativeFixtureQuote(nativeFixturePath("/runs/a")) + `}`, ""},
		{"list", []string{"list", "s3://example-results"}, "", "storage=" + bucketID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := serveRoutes(t, map[string][]standInAnswer{
				storageList:   {ok(`{"items":[` + bucket + `],"next_cursor":null,"total":1}`)},
				inventoryList: {ok(`{"items":[],"next_cursor":null,"total":0}`)},
				create:        {{201, started(standInRunning)}},
				importListing: {{201, started(standInRunning)}},
			})
			got := runAgainst(t, server, append([]string{"inventory", "-o", "json"}, tc.args...)...)
			if got.exit != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", got.exit, got.stderr)
			}
			if queries := requests.queries(storageList); !slices.Equal(queries, []string{"kind=bucket"}) {
				t.Errorf("storage list queries = %q, want [kind=bucket]", queries)
			}
			if tc.write != "" && !slices.Equal(requests.writes(), []string{tc.write}) {
				t.Errorf("writes = %q, want [%q]", requests.writes(), tc.write)
			}
			if tc.query != "" && !slices.Equal(requests.queries(inventoryList), []string{tc.query}) {
				t.Errorf("inventory list queries = %q, want [%q]", requests.queries(inventoryList), tc.query)
			}
		})
	}

	t.Run("unrecorded", func(t *testing.T) {
		server, requests := serveRoutes(t, map[string][]standInAnswer{
			storageList: {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		})
		got := runAgainst(t, server, "inventory", "create", "s3://missing", "--no-wait", "-o", "json")
		if got.exit != 1 || !strings.Contains(got.stderr, `"code": "STORAGE_NOT_FOUND"`) || len(requests.writes()) != 0 {
			t.Fatalf("unrecorded URI: %+v; writes = %q", got, requests.writes())
		}
	})

	t.Run("key", func(t *testing.T) {
		server, requests := serveRoutes(t, nil)
		got := runAgainst(t, server, "inventory", "create", "s3://example-results/key", "--no-wait")
		requests.mu.Lock()
		defer requests.mu.Unlock()
		if got.exit != 2 || !strings.Contains(got.stderr, `"s3://example-results/key" is not a STORAGE`) || len(requests.sent) != 0 {
			t.Fatalf("Bucket key: %+v; requests = %+v", got, requests.sent)
		}
	})
}
