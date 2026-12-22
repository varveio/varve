// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"testing"
)

// TestTag checks what tag prints and asks. With a TARGET it prints what
// edit prints: -o wide is a mistake before any request, and wide from
// VARVE_OUTPUT reads as the table receipt, which says how a Bucket's
// folder is written where nothing says the key is there. With --list it
// prints each key's path and value counts, and for a KEY counts a path
// under the value it inherits (cli.yaml, tag).
func TestTag(t *testing.T) {
	const (
		id         = "bk_d6jc2u0fctc5g3p2m7hg"
		valuesRead = "GET /api/v1/tag-keys/retention/values"
	)
	routes := map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"GET /api/v1/storage/" + id + "/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"nearest_registered_path": "", "path": "sample", "storage_id": "`+id+`"}`)},
		"PATCH /api/v1/storage/" + id + "/path": {ok(`{"changed": true, "created": true, "refresh": {"error": null, "outcome": "skipped", "source": null}, ` +
			`"registration": {"attributes": {}, "description": null, "effective_tags": {"project": {"inherited": false, "inherited_from": null, "value": "test"}}, ` +
			`"observation": null, "path": "sample", "registered_at": "2026-11-24T03:10:00Z", "registration_method": "manual", "storage_id": "` + id + `", "tags": {"project": "test"}}}`)},
		"GET /api/v1/tag-keys": {ok(`{"items": [{"key": "retention", "path_count": 5, "value_count": 2}], "next_cursor": null, "total": 1}`)},
		valuesRead:             {ok(`{"key": "retention", "items": [{"value": "1y", "path_count": 3}, {"value": "90d", "path_count": 2}], "next_cursor": null, "total": 2}`)},
	}

	for _, tc := range []struct {
		name string
		// output is VARVE_OUTPUT.
		output string
		args   []string
		want   commandRun
		// writes are the requests sent that are not a GET; values are
		// the queries listTagValues is sent.
		writes, values []string
	}{
		{"-o wide", "", []string{"tag", "archive:sample", "project=test", "-o", "wide", "--no-refresh"},
			commandRun{stderr: "error: varve tag has no -o wide\n  see: varve tag --help\n", exit: exitUsage}, nil, nil},
		{"wide from VARVE_OUTPUT", "wide", []string{"tag", "archive:sample", "project=test", "--no-refresh"},
			commandRun{
				stdout: "Registered archive:sample\n" +
					"Path:           archive:sample\n" +
					"Registered:     2026-11-24 03:10 UTC\n" +
					"Tags:           project=test\n" +
					"Path measured:  never\n",
				stderr: "note: a folder of a Bucket ends in /: archive:sample/\n",
			},
			[]string{"PATCH /api/v1/storage/" + id + `/path?refresh=false&path=sample {"tags":{"project":"test"}}`}, nil},
		{"--list", "", []string{"tag", "--list"}, commandRun{stdout: "KEY        PATHS  VALUES\nretention      5       2\n"}, nil, nil},
		{"--list KEY", "", []string{"tag", "--list", "retention"}, commandRun{stdout: "VALUE  PATHS\n1y         3\n90d        2\n"}, nil, []string{"basis=effective"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_OUTPUT", tc.output)
			server, stand := serveRoutes(t, routes)
			runAgainst(t, server, tc.args...).check(t, tc.want)
			sameWrites(t, stand, tc.writes...)
			if got := stand.queries(valuesRead); !slices.Equal(got, tc.values) {
				t.Errorf("listTagValues queries = %q, want %q", got, tc.values)
			}
		})
	}
}
