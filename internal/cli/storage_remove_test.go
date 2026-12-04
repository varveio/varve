// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestStorageRemove checks the request storage remove sends for each
// spelling of --force, and the receipt of a marker left on the disk.
func TestStorageRemove(t *testing.T) {
	const deleteRoute = "DELETE /api/v1/storage/work"
	const removed = `{"storage": ` + standInWork + `, "path_count": 2, "inventory_count": 1, "external_inventory_locations": [], "marker_path": "/mnt/work/.varve-marker"}`

	cases := []struct {
		name  string
		flags []string
		sent  string
	}{
		{"without --force", nil, deleteRoute},
		{"with --force", []string{"--force"}, deleteRoute + "?force=true"},
		{"with --force=false", []string{"--force=false"}, deleteRoute},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(removed)}})
			args := append([]string{"storage", "remove", "work"}, c.flags...)
			runAgainst(t, server, args...).check(t, commandRun{
				stdout: "Removed Filesystem work\n" +
					"  2 registered paths\n" +
					"  1 inventory\n" +
					"  marker left at: /mnt/work/.varve-marker\n" +
					"  remove that file before adding the disk again\n",
			})
			sameWrites(t, stand, c.sent)
		})
	}
}

// TestDotSegmentOperands checks that "." and ".." are refused as a
// STORAGE, MACHINE or CLOUD_ACCOUNT before any request: in a route they
// would name another resource.
func TestDotSegmentOperands(t *testing.T) {
	cases := []struct {
		args    []string
		stderr  string
		command string
	}{
		{[]string{"storage", "remove", "..", "--force"}, `error: ".." is not a STORAGE`, "storage remove"},
		{[]string{"storage", "remove", ".", "--force"}, `error: "." is not a STORAGE`, "storage remove"},
		{[]string{"storage", "remove", "..:", "--force"}, `error: "..:" is not a STORAGE`, "storage remove"},
		{[]string{"storage", "show", ".."}, `error: ".." is not a STORAGE`, "storage show"},
		{[]string{"machine", "show", ".."}, `error: ".." is not a MACHINE`, "machine show"},
	}

	for _, c := range cases {
		t.Run(c.command+" "+c.args[2], func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			runAgainst(t, server, c.args...).check(t, commandRun{
				stderr: c.stderr + "\n  see: varve " + c.command + " --help\n",
				exit:   2,
			})
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}

	t.Run("cloud-account remove ..", func(t *testing.T) {
		const listRoute = "GET /api/v1/cloud-accounts"
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			listRoute: {ok(`{"items": [], "total": 0, "next_cursor": null}`)},
		})
		runAgainst(t, server, "cloud-account", "remove", "..").check(t, commandRun{
			stderr: "error: no cloud account is called \"..\"\n  to see what is recorded: varve cloud-account list\n",
			exit:   1,
		})

		// Matching the only request's full route also excludes any ".." path segment.
		want := sentRequest{route: listRoute}
		if len(stand.sent) != 1 || stand.sent[0] != want {
			t.Errorf("sent %v, want only %s", stand.sent, listRoute)
		}
	})
}

// TestExplicitOwnMachine checks that "-" typed as MACHINE is refused,
// not read as the record's own machine, which only a MACHINE left out
// names.
func TestExplicitOwnMachine(t *testing.T) {
	cases := [][]string{
		{"machine", "edit", "--slug", "renamed", "--", "-"},
		{"machine", "show", "-"},
		{"machine", "check", "-"},
		{"machine", "refresh", "-"},
		{"machine", "mounts", "-"},
	}

	for _, args := range cases {
		t.Run(args[1], func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			full := append([]string{args[0], args[1], "--endpoint", server.URL}, args[2:]...)
			stdout, stderr, exit := runCommand(t, full)
			commandRun{stdout, stderr, exit}.check(t, commandRun{
				stderr: "error: \"-\" is not a MACHINE\n  see: varve machine " + args[1] + " --help\n",
				exit:   2,
			})
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}
}
