// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"testing"
)

// TestUnregister checks what unregister asks and prints: force only with
// --force, and the path removed with the description, tags and
// attributes that went with it, each line left out where there is none.
func TestUnregister(t *testing.T) {
	const route = "DELETE /api/v1/storage/" + receiptStorage + "/path"
	for _, tc := range []struct {
		name    string
		args    []string
		removed string
		query   string
		stdout  string
	}{
		{"without metadata", []string{"unregister", "work:runs"},
			`{"storage_id": "` + receiptStorage + `", "path": "runs", "registered_at": "2026-08-24T12:00:00Z", "tags": {}, "attributes": {}}`,
			"path=runs", "Unregistered work:runs\n"},
		{"--force", []string{"unregister", "work:runs", "--force"},
			`{"storage_id": "` + receiptStorage + `", "path": "runs", "registered_at": "2026-08-24T12:00:00Z", "description": "Benchmark outputs", "tags": {"owner": "platform", "lifecycle": "active"}, "attributes": {"seed": 7, "stage": "raw"}}`,
			"force=true&path=runs", "Unregistered work:runs\n  Description: Benchmark outputs\n  Tags: lifecycle=active owner=platform\n  Attributes: seed=7 stage=raw\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				route:                      {ok(tc.removed)},
			})
			runAgainst(t, server, tc.args...).check(t, commandRun{stdout: tc.stdout})
			if got := stand.queries(route); !slices.Equal(got, []string{tc.query}) {
				t.Errorf("unregisterPath queries = %q, want %q", got, tc.query)
			}
		})
	}
}
