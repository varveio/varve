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
		bucket        = `{"id":"` + bucketID + `","slug":"archive","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://example-results","options":{"region":"us-east-1"}}`
		storageList   = "GET /api/v1/storage"
		inventoryList = "GET /api/v1/inventories"
		create        = "POST /api/v1/storage/" + bucketID + "/inventories"
		importListing = create + "/commit"
	)
	for _, tc := range []struct {
		name  string
		args  []string
		write string
		query string
	}{
		{"create", []string{"create", "s3://example-results", "--no-wait"}, create + " {}", ""},
		{"import", []string{"import", "s3://example-results/", "s3://example-listings/a"}, importListing + ` {"location":"s3://example-listings/a"}`, ""},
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

func TestInventoryAcceptsAliasURI(t *testing.T) {
	const (
		accountID  = "0123456789abcdef0123456789abcdef"
		r2Endpoint = "https://" + accountID + ".r2.cloudflarestorage.com"
		minioID    = "bk_d6jc2u0fctc5g3p2m7hg"
		tigrisID   = "bk_d6jc2u0fctc5g3p2m7j0"
		r2ID       = "bk_d6jc2u0fctc5g3p2m7k0"
		minioBkt   = `{"id":"` + minioID + `","slug":"minio-results","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://example-results","options":{"endpoint_url":"https://minio.example","region":"us-east-1","path_style":true}}`
		tigrisBkt  = `{"id":"` + tigrisID + `","slug":"tigris-results","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://example-results","options":{"endpoint_url":"https://t3.storage.dev","region":"auto","path_style":false}}`
		r2Bkt      = `{"id":"` + r2ID + `","slug":"r2-results","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://example-results","options":{"endpoint_url":"` + r2Endpoint + `","region":"auto","path_style":true}}`
		storageURL = "GET /api/v1/storage"
	)

	clearEnv := func(t *testing.T) {
		t.Helper()
		t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
		t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/empty-config")
		t.Setenv("AWS_ENDPOINT_URL", "")
		t.Setenv("AWS_ENDPOINT_URL_S3", "")
		t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
		t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	}

	for _, tc := range []struct {
		name  string
		env   map[string]string
		args  []string
		write string
		query string
	}{
		{
			name:  "create t3",
			args:  []string{"create", "t3://example-results", "--no-wait"},
			write: "POST /api/v1/storage/" + tigrisID + "/inventories {}",
		},
		{
			name:  "create tigris trailing slash",
			args:  []string{"create", "tigris://example-results/", "--no-wait"},
			write: "POST /api/v1/storage/" + tigrisID + "/inventories {}",
		},
		{
			name:  "list t3",
			args:  []string{"list", "t3://example-results"},
			query: "storage=" + tigrisID,
		},
		{
			name:  "create r2 via CLOUDFLARE_ACCOUNT_ID",
			env:   map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID},
			args:  []string{"create", "r2://example-results", "--no-wait"},
			write: "POST /api/v1/storage/" + r2ID + "/inventories {}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			server, requests := serveRoutes(t, map[string][]standInAnswer{
				storageURL:                {ok(`{"items":[` + minioBkt + `,` + tigrisBkt + `,` + r2Bkt + `],"next_cursor":null,"total":3}`)},
				"GET /api/v1/inventories": {ok(`{"items":[],"next_cursor":null,"total":0}`)},
				"POST /api/v1/storage/" + tigrisID + "/inventories": {{201, started(standInRunning)}},
				"POST /api/v1/storage/" + r2ID + "/inventories":     {{201, started(standInRunning)}},
			})
			got := runAgainst(t, server, append([]string{"inventory", "-o", "json"}, tc.args...)...)
			if got.exit != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", got.exit, got.stderr)
			}
			if tc.write != "" && !slices.Equal(requests.writes(), []string{tc.write}) {
				t.Errorf("writes = %q, want [%q]", requests.writes(), tc.write)
			}
			if tc.query != "" && !slices.Equal(requests.queries("GET /api/v1/inventories"), []string{tc.query}) {
				t.Errorf("inventory list queries = %q, want [%q]", requests.queries("GET /api/v1/inventories"), tc.query)
			}
		})
	}

	t.Run("keyed alias refused", func(t *testing.T) {
		server, requests := serveRoutes(t, nil)
		got := runAgainst(t, server, "inventory", "create", "t3://example-results/prefix", "--no-wait")
		requests.mu.Lock()
		defer requests.mu.Unlock()
		if got.exit != 2 || !strings.Contains(got.stderr, `"t3://example-results/prefix" is not a STORAGE`) || len(requests.sent) != 0 {
			t.Fatalf("keyed alias: %+v; requests = %+v", got, requests.sent)
		}
	})

	t.Run("unresolved r2 never matches MinIO", func(t *testing.T) {
		clearEnv(t)
		server, requests := serveRoutes(t, map[string][]standInAnswer{
			storageURL: {ok(`{"items":[` + minioBkt + `],"next_cursor":null,"total":1}`)},
		})
		got := runAgainst(t, server, "inventory", "create", "r2://example-results", "--no-wait")
		if got.exit != 1 || len(requests.writes()) != 0 {
			t.Fatalf("unresolved r2: %+v; writes = %q", got, requests.writes())
		}
	})
}
