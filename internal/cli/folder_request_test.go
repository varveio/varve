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
// one entry of the key, then of its folder, from the inventory in use,
// then getPath of the key, and the registration of the folder. Without an
// inventory in use, with a lookup that does not say the key is absent, and
// with --exact, it registers the key as typed.
func TestWriteLearnsWhichPathWasMeant(t *testing.T) {
	const (
		entries  = "GET " + tsvPathBase + "/entries"
		path     = "GET " + tsvPathBase + "/path"
		register = "POST " + tsvPathBase + "/paths"
		page     = `{"items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`
	)
	absent := refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_in_inventory"}`)
	inventory := `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	created := standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + answeredPath("events/") + `,"refresh":{"outcome":"skipped"}}`}
	for _, c := range []struct {
		name    string
		archive string
		entries []standInAnswer
		args    []string
		queries []string
		gets    []string
		body    string
	}{
		{
			name:    "from the inventory in use",
			archive: inventory,
			entries: []standInAnswer{absent, ok(page)},
			args:    []string{"register", "archive:events"},
			queries: []string{"path=events&limit=1", "path=events%2F&limit=1"},
			gets:    []string{"path=events"},
			body:    `{"path":"events/"}`,
		},
		{
			// A live lookup refused or failed is answered as an absent key.
			name:    "nothing read where no inventory is in use",
			archive: `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "live_listing": true}`,
			args:    []string{"register", "archive:events"},
			body:    `{"path":"events"}`,
		},
		{
			name:    "an inventory lookup that does not say the key is absent",
			archive: inventory,
			entries: []standInAnswer{refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events"}`)},
			args:    []string{"register", "archive:events"},
			queries: []string{"path=events&limit=1"},
			body:    `{"path":"events"}`,
		},
		{
			name:    "with --exact",
			archive: inventory,
			args:    []string{"register", "archive:events", "--exact"},
			body:    `{"path":"events"}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(c.archive)},
				entries:                       c.entries,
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

// TestFolderReadFailureNamesTheFolder checks that once the inventory in
// use has made the folder the target of ls, a failure of its listing is
// reported for the folder, with its slash: here the listing of events/
// that the inventory first offered is refused as not in it.
func TestFolderReadFailureNamesTheFolder(t *testing.T) {
	const entries = "GET " + tsvPathBase + "/entries"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(`{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
		entries: {
			refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_in_inventory"}`),
			ok(`{"items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`),
			refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events/","reason":"not_in_inventory"}`),
		},
	})
	got := runAgainst(t, server, "ls", "archive:events")
	if got.exit != 1 || !strings.HasPrefix(got.stderr, "error: no such path in the inventory in use: archive:events/\n") {
		t.Errorf("ls archive:events = %+v, want exit 1 and the error for archive:events/", got)
	}
	if sent := stand.queries(entries); !slices.Equal(sent, []string{"path=events", "path=events%2F&limit=1", "path=events%2F"}) {
		t.Errorf("listEntries queries = %q, want the key, the folder's one entry, then the folder", sent)
	}
}
