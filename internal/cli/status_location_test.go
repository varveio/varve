// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// TestStatusMappedWorkingDirectoryLocation checks the location plain status
// sends for a mapped working directory.
func TestStatusMappedWorkingDirectoryLocation(t *testing.T) {
	cwd := testtemp.ResolvedDir(t)
	t.Chdir(cwd)

	for _, test := range []struct {
		name, target, path string
	}{
		{"drive", `pc:D:\work`, "/D:/work"},
		{"share", `pc:\\Server\Share\Work`, "/server/share/Work"},
		{"linux", "pc:/srv/work", "/srv/work"},
		{"macos", "pc:/Volumes/Work", "/Volumes/Work"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("VARVE_PATH_MAP", cwd+"="+test.target)
			machine := apiv1.Machine{ID: fixtureMachineID, Slug: "pc"}
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":      {fixtureAnswer(http.StatusOK, apiv1.Record{})},
				"GET /api/v1/storage/pc":  {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", "{}")},
				"GET /api/v1/machines/pc": {fixtureAnswer(http.StatusOK, machine)},
			})

			if got := runAgainst(t, server, "status", "-o", "json"); got.exit != 0 {
				t.Fatalf("status exit %d: %s", got.exit, got.stderr)
			}

			var statusRequests []url.Values
			for _, query := range stand.queries("GET /api/v1/record") {
				params, err := url.ParseQuery(query)
				if err != nil {
					t.Fatal(err)
				}
				if params.Get("view") == "status" {
					statusRequests = append(statusRequests, params)
				}
			}
			if len(statusRequests) != 1 {
				t.Fatalf("status view requests = %v, want one", statusRequests)
			}

			params := statusRequests[0]
			if params.Has("under") {
				t.Errorf("plain status sent under = %q", params["under"])
			}
			want := `{"id":"` + string(machine.ID) + `","path":"` + test.path + `"}`
			if locations := params["location"]; len(locations) != 1 || locations[0] != want {
				t.Errorf("location = %q, want [%q]", locations, want)
			}
		})
	}
}
