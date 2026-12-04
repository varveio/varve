// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// standInBigFailed is a listing that failed, with a number in its error's
// details that a float64 cannot hold.
const standInBigFailed = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "failed", "in_use": false, "result": null, ` +
	`"error": {"code": "STORAGE_UNREACHABLE", "message": "the disk went away", "details": {"bytes_seen": 9007199254740993}, "request_id": null}, "use_error": null}`

// TestWaitedJSONKeepsNumbers checks that -o json prints a waited listing
// as the server answered it: a number above 2^53 in an error's details is
// printed as it came, not rounded through a float64.
func TestWaitedJSONKeepsNumbers(t *testing.T) {
	cases := []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   []string
	}{
		{
			name:   "inventory show --wait",
			routes: map[string][]standInAnswer{inventoryRoute: {ok(standInRunning), ok(standInBigFailed)}, workByID: {ok(standInWork)}},
			args:   []string{"inventory", "show", standInInventoryID, "--wait"},
			want:   []string{"9007199254740993"},
		},
		{
			name: "inventory create",
			routes: map[string][]standInAnswer{
				"POST /api/v1/storage/work/inventories": {{201, started(standInRunning)}},
				inventoryRoute:                          {ok(standInBigFailed)},
				workByID:                                {ok(standInWork)},
			},
			args: []string{"inventory", "create", "work"},
			want: []string{"9007199254740993", `"created":true`},
		},
		{
			name: "inventory resume",
			routes: map[string][]standInAnswer{
				"POST /api/v1/inventories/" + standInInventoryID + "/resume": {ok(changedInventory(standInRunning, true))},
				inventoryRoute: {ok(standInBigFailed)},
				workByID:       {ok(standInWork)},
			},
			args: []string{"inventory", "resume", standInInventoryID},
			want: []string{"9007199254740993", `"changed":true`},
		},
		{
			name: "machine refresh",
			routes: map[string][]standInAnswer{
				refreshMachineRoute: {{202, `{"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "items": [` +
					`{"slug": "media", "storage_id": "fs_d6jc2t0fctc5g3p2m7h0", "created": false, "inventory": null, "error": {"code": "STORAGE_UNREACHABLE", "message": "media is not mounted", "details": {"bytes_seen": 9007199254740995}, "request_id": null}},` +
					`{"slug": "work", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "created": true, "inventory": ` + standInRunning + `, "error": null}]}`}},
				inventoryRoute: {ok(standInBigFailed)},
			},
			args: []string{"machine", "refresh", "mch_d6jc2rofctc5g3p2m7f0"},
			want: []string{"9007199254740993", "9007199254740995", `"status":"failed"`},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, _ := serveRoutes(t, c.routes)
			got := runAgainst(t, server, append(c.args, "-o", "json")...)
			if got.exit != 1 {
				t.Errorf("exit = %d, want 1", got.exit)
			}
			printed := strings.Join(strings.Fields(got.stdout), "")
			for _, want := range c.want {
				if !strings.Contains(printed, want) {
					t.Errorf("stdout %q does not hold %s", got.stdout, want)
				}
			}
		})
	}
}
