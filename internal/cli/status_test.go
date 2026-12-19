// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func TestStatusFirstCommandHint(t *testing.T) {
	t.Chdir(t.TempDir())

	const fresh = `{
  "home_path": "/record",
  "own_machine": null,
  "default_machine_slug": null,
  "server": {
    "features": [
      "future-capability"
    ]
  }
}` + "\n"
	const recorded = `{"home_path": "/record", "own_machine": ` + standInMachine + `}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(fresh)},
	})

	t.Run("fresh human", func(t *testing.T) {
		runAgainst(t, server, "status").check(t, commandRun{stdout: "Record:   /record at " + server.URL + "\n" +
			"Machine:  none yet\n" +
			"Here:     not in a recorded Filesystem\n" +
			"To see this machine's disks, run varve machine mounts.\n"})
	})
	t.Run("fresh human, endpoint typed", func(t *testing.T) {
		t.Setenv("VARVE_ENDPOINT", "")
		stdout, _, exit := runCommand(t, []string{"--endpoint", server.URL, "status"})
		want := "To see this machine's disks, run varve --endpoint " + server.URL + " machine mounts.\n"
		if exit != 0 || !strings.HasSuffix(stdout, want) {
			t.Errorf("exit %d, stdout %q, want it to end %q", exit, stdout, want)
		}
	})
	t.Run("fresh JSON", func(t *testing.T) {
		runAgainst(t, server, "status", "-o", "json").check(t, commandRun{stdout: fresh})
	})
	t.Run("recorded machine", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/record": {ok(recorded)},
		})
		runAgainst(t, server, "status").check(t, commandRun{stdout: "Record:   /record at " + server.URL + "\n" +
			"Machine:  devbox (the server's machine)\n" +
			"Here:     not in a recorded Filesystem\n"})
	})
}

// TestStatusOlderServer keeps the ID spelling when the server sends only identities.
func TestStatusOlderServer(t *testing.T) {
	t.Chdir(t.TempDir())
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const answer = `{"home_path":"/record","own_machine":` + standInMachine + `,
		"status":{"here":{"state":"registered_ancestor",
			"target":{"storage_id":"` + id + `","path":"atlas/runs"},
			"nearest":{"target":{"storage_id":"` + id + `","path":"atlas"},"effective_tags":{}}}}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(answer)},
	})

	runAgainst(t, server, "status").check(t, commandRun{stdout: "Record:   /record at " + server.URL + "\n" +
		"Machine:  devbox (the server's machine)\n" +
		"Here:     " + id + ":atlas/runs\n" +
		"ID:       " + id + "\n" +
		"Nearest registered path:  " + id + ":atlas\n" +
		"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n"})
}
