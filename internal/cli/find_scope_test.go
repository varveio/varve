// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestFindWindowsMachineScopeFromPOSIX checks the paths that find and status send from a POSIX client.
func TestFindWindowsMachineScopeFromPOSIX(t *testing.T) {
	t.Setenv("VARVE_PATH_MAP", "")
	hostWindows := windowsTargetGrammar
	t.Cleanup(func() { windowsTargetGrammar = hostWindows })
	windowsTargetGrammar = false

	for _, test := range []struct {
		name, target, want string
	}{
		{"linux", "pc:/srv/work", "/srv/work"},
		{"macos", "pc:/Volumes/Work", "/Volumes/Work"},
		{"posix-backslash", `pc:/data/a\b`, `/data/a\b`},
		{"drive", "pc:D:\\work", "/D:/work"},
		{"share", "pc:\\\\Server\\Share\\Work", "/server/share/Work"},
	} {
		t.Run(test.name, func(t *testing.T) {
			machine := apiv1.Machine{ID: fixtureMachineID, Slug: "pc"}
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":       {fixtureAnswer(http.StatusOK, apiv1.Record{})},
				"GET /api/v1/storage/pc":   {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", "{}")},
				"GET /api/v1/machines/pc":  {fixtureAnswer(http.StatusOK, machine)},
				"POST /api/v1/paths/query": {filesystemQueryRows()},
			})

			got := runAgainst(t, server, "find", test.target, "-o", "json")
			if got.exit != 0 {
				t.Fatalf("find exit %d: %s", got.exit, got.stderr)
			}
			writes := stand.writes()
			if len(writes) != 1 {
				t.Fatalf("find sent %v, want one path query", writes)
			}
			var query apiv1.PathQuery
			if err := json.Unmarshal([]byte(strings.TrimPrefix(writes[0], "POST /api/v1/paths/query ")), &query); err != nil {
				t.Fatal(err)
			}
			if query.Filter == nil {
				t.Fatalf("find query = %+v, want a filter", query)
			}
			scope := query.Filter.Machine
			if scope == nil || scope.ID != machine.ID || scope.Path == nil {
				t.Fatalf("machine scope = %+v, want machine %s and a path", scope, machine.ID)
			}
			if *scope.Path != test.want {
				t.Errorf("find machine scope path = %q, want %q", *scope.Path, test.want)
			}

			got = runAgainst(t, server, "status", "--under", test.target, "-o", "json")
			if got.exit != 0 {
				t.Fatalf("status exit %d: %s", got.exit, got.stderr)
			}
			requests := stand.queries("GET /api/v1/record")
			params, err := url.ParseQuery(requests[len(requests)-1])
			if err != nil {
				t.Fatal(err)
			}
			var under apiv1.MachineScope
			if err := json.Unmarshal([]byte(params.Get("under")), &under); err != nil {
				t.Fatalf("status under = %q: %v", params.Get("under"), err)
			}
			if under.ID != machine.ID || under.Path == nil {
				t.Fatalf("status scope = %+v, want machine %s and a path", under, machine.ID)
			}
			if *under.Path != test.want {
				t.Errorf("status machine scope path = %q, want %q", *under.Path, test.want)
			}
		})
	}
}
