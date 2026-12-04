// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

func TestVerboseRequestsHideEndpointBasePath(t *testing.T) {
	const basePath = "/private/review-capability"
	const trace = "verbose: GET /api/v1/inventories\n"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET " + basePath + "/api/v1/inventories": {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	endpoint := server.URL + basePath
	for _, format := range []string{"json", "table"} {
		t.Run(format, func(t *testing.T) {
			got := runAgainst(t, server, "--endpoint", endpoint, "-v", "-o", format, "inventory", "list")
			if got.exit != 0 {
				t.Fatalf("inventory list exit = %d, want 0", got.exit)
			}
			want := trace
			if format == "table" {
				want += "note: no inventories\n" +
					"  to request one: varve --endpoint " + endpoint + " inventory create STORAGE\n" +
					"  to import one: varve --endpoint " + endpoint + " inventory import STORAGE LOCATION\n"
			}
			if got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
		})
	}
}
