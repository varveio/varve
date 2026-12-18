// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestWriteLearnsWhichPathWasMeant checks that a command that adds to a
// Bucket path typed without its final slash learns which path is meant
// with one read, then sends that path, which the operation takes exactly
// (api/v1/spec/cli/one-command-one-operation.md#reads-that-learn-which-path-was-meant),
// and that one that removes sends the key as typed and reads nothing:
// one entry of the key's listing with an inventory in use, getPath
// without one. The read's answer or refusal names the path. A refusal as
// not_a_folder says the object is there, and the receipt has no note of a
// folder. With --exact the command reads nothing and sends the key.
// A refusal of the key that names its folder (folder_path) gives the step
// that names it.
func TestWriteLearnsWhichPathWasMeant(t *testing.T) {
	const (
		entries  = "GET " + tsvPathBase + "/entries"
		getPath  = "GET " + tsvPathBase + "/path"
		register = "POST " + tsvPathBase + "/paths"
		remove   = "DELETE " + tsvPathBase + "/path"
		note     = "note: a folder of a Bucket ends in /: archive:events/\n"
	)
	inventory := `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	none := `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket"}`
	page := ok(`{"path":"events/","items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`)
	created := func(path string) standInAnswer {
		return standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + answeredPath(path) + `,"refresh":{"outcome":"skipped"}}`}
	}
	for _, c := range []struct {
		name    string
		archive string
		args    []string
		entries []standInAnswer
		paths   []standInAnswer
		reads   []string
		write   string
		stdout  string
		stderr  string
	}{
		{
			name:    "the folder, from the inventory in use",
			archive: inventory,
			args:    []string{"register", "archive:events"},
			entries: []standInAnswer{page},
			reads:   []string{entries + " path=events&limit=1"},
			write:   register + ` {"path":"events/"}`,
			stdout:  "Registered archive:events/\n",
		},
		{
			name:    "the key, where the inventory has nothing",
			archive: inventory,
			args:    []string{"register", "archive:events"},
			entries: []standInAnswer{refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_in_inventory"}`)},
			reads:   []string{entries + " path=events&limit=1"},
			write:   register + ` {"path":"events"}`,
			stdout:  "Registered archive:events\n",
			stderr:  note,
		},
		{
			name:    "the key of an object",
			archive: inventory,
			args:    []string{"register", "archive:events"},
			entries: []standInAnswer{refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_a_folder"}`)},
			reads:   []string{entries + " path=events&limit=1"},
			write:   register + ` {"path":"events"}`,
			stdout:  "Registered archive:events\n",
		},
		{
			name:    "the folder registered, without an inventory in use",
			archive: none,
			args:    []string{"register", "archive:events"},
			paths:   []standInAnswer{ok(answeredPath("events/"))},
			reads:   []string{getPath + " path=events"},
			write:   register + ` {"path":"events/"}`,
			stdout:  "Registered archive:events/\n",
		},
		{
			name:    "with --exact",
			archive: inventory,
			args:    []string{"register", "archive:events", "--exact"},
			write:   register + ` {"path":"events"}`,
			stdout:  "Registered archive:events\n",
		},
		{
			name:    "unregister sends the key as typed",
			archive: inventory,
			args:    []string{"unregister", "archive:events"},
			write:   remove + "?path=events",
			stdout:  "Unregistered archive:events\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(c.archive)},
				entries:                       c.entries,
				getPath:                       c.paths,
				register:                      {created(strings.TrimSuffix(strings.TrimPrefix(c.write, register+` {"path":"`), `"}`))},
				remove:                        {ok(answeredPath(strings.ReplaceAll(strings.TrimPrefix(c.write, remove+"?path="), "%2F", "/")))},
			})
			got := runAgainst(t, server, c.args...)
			if got.exit != 0 || !strings.HasPrefix(got.stdout, c.stdout) || got.stderr != c.stderr {
				t.Errorf("%v = %+v, want stdout beginning %q and stderr %q", c.args, got, c.stdout, c.stderr)
			}
			var reads []string
			for _, route := range []string{entries, getPath} {
				for _, query := range stand.queries(route) {
					reads = append(reads, route+" "+query)
				}
			}
			if !slices.Equal(reads, c.reads) {
				t.Errorf("reads = %q, want %q", reads, c.reads)
			}
			writes := stand.writes()
			if len(writes) != 1 {
				t.Fatalf("writes = %q, want %s", writes, c.write)
			}
			if route, body, _ := strings.Cut(c.write, " {"); body != "" {
				if sent, ok := strings.CutPrefix(writes[0], route+" "); !ok || !sameJSON(t, sent, "{"+body) {
					t.Errorf("write = %q, want %s", writes[0], c.write)
				}
			} else if writes[0] != c.write {
				t.Errorf("write = %q, want %s", writes[0], c.write)
			}
		})
	}
}

// TestReadNamesThePathAnswered checks that ls sends a Bucket path typed
// without its final slash once, as typed, and names the folder where the
// operation answered or refused for it.
func TestReadNamesThePathAnswered(t *testing.T) {
	const entries = "GET " + tsvPathBase + "/entries"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(`{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
		entries:                       {refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events/","reason":"not_in_inventory"}`)},
	})
	got := runAgainst(t, server, "ls", "archive:events")
	if got.exit != 1 || !strings.HasPrefix(got.stderr, "error: no such path in the inventory in use: archive:events/\n") {
		t.Errorf("ls archive:events = %+v, want exit 1 and the error for archive:events/", got)
	}
	if sent := stand.queries(entries); !slices.Equal(sent, []string{"path=events"}) {
		t.Errorf("listEntries queries = %q, want the path as typed", sent)
	}
}

// TestRemovalNamesTheFolder: unregister of a Bucket key refused with
// folder_path names the folder in its one step.
func TestRemovalNamesTheFolder(t *testing.T) {
	const remove = "DELETE " + tsvPathBase + "/path"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(`{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
		remove:                        {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"storage_id":"`+tsvPathID+`","path":"events","nearest_registered_path":"","folder_path":"events/"}`)},
	})
	got := runAgainst(t, server, "unregister", "archive:events", "--force")
	if want := "error: archive:events is not registered\n  to name the folder: varve unregister --force archive:events/\n"; got.exit != 1 || got.stderr != want {
		t.Errorf("unregister archive:events = %+v, want exit 1 and %q", got, want)
	}
}
