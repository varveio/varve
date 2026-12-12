// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestWriteLearnsWhichPathWasMeant checks the reads register makes before
// its operation for a Bucket path typed without its final slash
// (api/v1/spec/cli/one-command-one-operation.md#reads-that-learn-which-path-was-meant):
// one entry of the key, then of its folder, from the source the first
// reading would use, then getPath of the key, and the registration of
// the folder. With --exact it reads nothing first.
func TestWriteLearnsWhichPathWasMeant(t *testing.T) {
	const (
		entries  = "GET " + tsvPathBase + "/entries"
		path     = "GET " + tsvPathBase + "/path"
		register = "POST " + tsvPathBase + "/paths"
		page     = `{"items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`
	)
	absent := refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_in_inventory"}`)
	created := standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + answeredPath("events/") + `,"refresh":{"outcome":"skipped"}}`}
	for _, c := range []struct {
		name    string
		archive string
		args    []string
		queries []string
		gets    []string
		body    string
	}{
		{
			name:    "from the inventory in use",
			archive: `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			args:    []string{"register", "archive:events"},
			queries: []string{"path=events&limit=1", "path=events%2F&limit=1"},
			gets:    []string{"path=events"},
			body:    `{"path":"events/"}`,
		},
		{
			name:    "live where no inventory is in use",
			archive: `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "live_listing": true}`,
			args:    []string{"register", "archive:events"},
			queries: []string{"path=events&source=live&max_duration_seconds=5&limit=1", "path=events%2F&source=live&max_duration_seconds=5&limit=1"},
			gets:    []string{"path=events"},
			body:    `{"path":"events/"}`,
		},
		{
			name:    "with --exact",
			archive: `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			args:    []string{"register", "archive:events", "--exact"},
			body:    `{"path":"events"}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(c.archive)},
				entries:                       {absent, ok(page)},
				path:                          {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"path":"events","nearest_registered_path":""}`)},
				register:                      {created},
			})
			got := runAgainst(t, server, append(c.args, "-o", "json")...)
			if got.exit != 0 {
				t.Fatalf("%v: %+v", c.args, got)
			}
			if sent := stand.queries(entries); !slices.Equal(sent, c.queries) {
				t.Errorf("listEntries queries = %q, want %q", sent, c.queries)
			}
			if sent := stand.queries(path); !slices.Equal(sent, c.gets) {
				t.Errorf("getPath queries = %q, want %q", sent, c.gets)
			}
			writes := stand.writes()
			if len(writes) != 1 {
				t.Fatalf("writes = %q, want one registration of %s", writes, c.body)
			}
			if body, ok := strings.CutPrefix(writes[0], register+" "); !ok || !sameJSON(t, body, c.body) {
				t.Errorf("write = %q, want the registration of %s", writes[0], c.body)
			}
		})
	}
}
