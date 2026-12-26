// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strconv"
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
// folder; -o json prints the answer, the folder's path with its slash.
// With --exact the command reads nothing and sends the key.
// A refusal of the key that names its folder (folder_path) gives the step
// that names it.
func TestWriteLearnsWhichPathWasMeant(t *testing.T) {
	const (
		entries  = "GET " + tsvPathBase + "/entries"
		getPath  = "GET " + tsvPathBase + "/path"
		register = "POST " + tsvPathBase + "/paths"
		remove   = "DELETE " + tsvPathBase + "/path"
		tag      = "PATCH " + tsvPathBase + "/path"
		note     = "note: a folder of a Bucket ends in /: archive:events/\n"
	)
	inventory := `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "reader": "server", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	none := `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "reader": "server"}`
	page := ok(`{"path":"events/","items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`)
	created := func(path string) standInAnswer {
		return standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + answeredPath(path) + `,"refresh":{"outcome":"skipped"}}`}
	}
	tagged := func(path string, created bool) standInAnswer {
		return ok(`{"created":` + strconv.FormatBool(created) + `,"changed":true,"registration":` + answeredPath(path) + `,"refresh":{"outcome":"skipped"}}`)
	}
	for _, c := range []struct {
		name    string
		archive string
		args    []string
		entries []standInAnswer
		paths   []standInAnswer
		tagged  standInAnswer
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
			name:    "the folder, -o json",
			archive: inventory,
			args:    []string{"register", "archive:events", "-o", "json"},
			entries: []standInAnswer{page},
			reads:   []string{entries + " path=events&limit=1"},
			write:   register + ` {"path":"events/"}`,
			stdout: "{\n" +
				"  \"created\": true,\n" +
				"  \"changed\": true,\n" +
				"  \"registration\": {\n" +
				"    \"storage_id\": \"bk_d6jc2u0fctc5g3p2m7hg\",\n" +
				"    \"path\": \"events/\",\n" +
				"    \"registered_at\": \"2026-11-24T03:10:00.000000000Z\",\n" +
				"    \"description\": \"a\\tb\\nc\",\n" +
				"    \"tags\": {\n" +
				"      \"team\": \"lab\"\n" +
				"    },\n" +
				"    \"attributes\": {\n" +
				"      \"run\": 7\n" +
				"    }\n" +
				"  },\n" +
				"  \"refresh\": {\n" +
				"    \"outcome\": \"skipped\"\n" +
				"  }\n" +
				"}\n",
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
			name:    "tag the folder",
			archive: inventory,
			args:    []string{"tag", "archive:events", "owner=dana", "--no-refresh"},
			entries: []standInAnswer{page},
			tagged:  tagged("events/", true),
			reads:   []string{entries + " path=events&limit=1"},
			write:   tag + `?refresh=false&path=events%2F {"tags":{"owner":"dana"}}`,
			stdout:  "Registered archive:events/\n",
		},
		{
			name:    "tag the key registered, where the inventory has nothing",
			archive: inventory,
			args:    []string{"tag", "archive:events", "owner=dana", "--no-refresh"},
			entries: []standInAnswer{refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"events","reason":"not_in_inventory"}`)},
			tagged:  tagged("events", false),
			reads:   []string{entries + " path=events&limit=1"},
			write:   tag + `?refresh=false&path=events {"tags":{"owner":"dana"}}`,
			stdout:  "Updated archive:events\n",
		},
		{
			name:    "unregister --force",
			archive: inventory,
			args:    []string{"unregister", "archive:events", "--force"},
			write:   remove + "?force=true&path=events",
			stdout:  "Unregistered archive:events\n",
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
				remove:                        {ok(answeredPath("events"))},
				tag:                           {c.tagged},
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

// TestReadNamesThePathAnswered checks that a read sends a Bucket path
// typed without its final slash once, as typed, and names the path the
// operation answered or refused for: ls asks for the paths registered under
// the folder answered, summary heads its answer with the folder, show
// prints it and asks the cost of it, and the error of one refused names
// it. du --refresh, which takes a key prefix alone, learns the path first.
func TestReadNamesThePathAnswered(t *testing.T) {
	const (
		entries  = "GET " + tsvPathBase + "/entries"
		patterns = "GET " + tsvPathBase + "/path-patterns"
		query    = "POST /api/v1/paths/query"
		archive  = `{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "reader": "server", "live_listing": true, "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "inventory_use": {"published_at": "2026-11-25T12:23:40Z"}}`
		imported = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "` + tsvPathID + `", "origin": "imported", "files_kept": "in_place", "refreshable": false, "status": "completed", "in_use": true, "result": {"coverage": "full", "file_count": 12, "size_bytes": 335650}, "error": null, "use_error": null}`
		listing  = `{"path":"ia/","listing":{"coverage":"full","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","observed_at":"2026-11-25T12:23:40.998079000Z","current_through":"2026-11-25T12:23:40.998079000Z","source":"inventory"},` +
			`"items":[{"display_name":"exact","path":"ia/exact","kind":"object","entry":{"size_bytes":131072}}],"total":1,"next_cursor":null,"warnings":[]}`
		noRows = `{"groups":{},"items":[],"next_cursor":null,"total":0}`
		// The paths registered under ia/ and measured after the inventory.
		measuredAfter = query + ` {"filter":{"query":"refreshed:\u003e=2026-11-25T12:23:40.998079001Z","storage_ids":["` + tsvPathID + `"],"under_path":"ia/"},"limit":1000,"sort":"path"}`
	)
	summary := `{"abstained":true,"algorithm_version":"sample-frozen-17","candidate_count":0,"caps":[],"coverage":"full","covered":{"allocated_bytes":null,"file_count":0,"size_bytes":0,"unmeasured_entries":0,"unsized_files":0},"descriptor_files":[],"descriptors":{"allocated_bytes":null,"file_count":0,"size_bytes":0,"unmeasured_entries":0,"unsized_files":0},"direct":{"allocated_bytes":null,"file_count":3,"size_bytes":332072,"unmeasured_entries":0,"unsized_files":0},"immediate_folders":[{"name":"nested","pattern_confirmed":false,"subtree":{"allocated_bytes":null,"file_count":2,"size_bytes":510,"unmeasured_entries":0,"unsized_files":0}}],"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","largest_files":[{"allocated_bytes":null,"path":"large","size_bytes":200000},{"allocated_bytes":null,"path":"exact","size_bytes":131072},{"allocated_bytes":null,"path":"small","size_bytes":1000},{"allocated_bytes":null,"path":"nested/y","size_bytes":500}],"observed_at":"2026-11-25T12:23:40.998079000Z","current_through":"2026-11-25T12:23:40.998079000Z","outside":{"allocated_bytes":null,"file_count":5,"size_bytes":332582,"unmeasured_entries":0,"unsized_files":0},"outside_examples":[{"allocated_bytes":null,"path":"exact","size_bytes":131072},{"allocated_bytes":null,"path":"large","size_bytes":200000},{"allocated_bytes":null,"path":"small","size_bytes":1000},{"allocated_bytes":null,"path":"nested/y","size_bytes":500}],"outside_unnamed_count":0,"path":"ia/","rows":[],"sampled_file_count":5,"storage_id":"` + tsvPathID + `","subtree":{"allocated_bytes":null,"file_count":5,"size_bytes":332582,"unmeasured_entries":0,"unsized_files":0},"uncovered_branches":[]}`

	for _, c := range []struct {
		name   string
		args   []string
		routes map[string][]standInAnswer
		want   commandRun
		sent   []string // the requests sent after the read of archive, as "ROUTE?QUERY BODY"
	}{
		{
			name:   "ls, refused for the folder",
			args:   []string{"ls", "archive:ia"},
			routes: map[string][]standInAnswer{entries: {refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"ia/","reason":"not_in_inventory"}`)}},
			want:   commandRun{stderr: "error: no such path in the inventory in use: archive:ia/\n  to read it live: varve ls archive:ia/ --live\n", exit: 1},
			sent:   []string{entries + "?path=ia", "GET /api/v1/record"},
		},
		{
			name:   "summary, answered for the folder",
			args:   []string{"summary", "archive:ia"},
			routes: map[string][]standInAnswer{patterns: {ok(summary)}, query: {ok(noRows)}},
			want: commandRun{stdout: "Inventory as of 2026-11-25 12:23 UTC · @AGE@\n" +
				"archive:ia/  5 files · 324.8 KiB\n" +
				"  No pattern sums this prefix up. Default shows 0 pattern groups.\n" +
				"  No pattern repeats here.\n" +
				"      FILES        SIZE  FOLDER\n" +
				"          2       510 B  nested/\n" +
				"  3 files directly in this folder · 324.3 KiB\n" +
				"  Largest files: large (195.3 KiB), exact (128.0 KiB)\n" +
				"  Next: varve summary archive:ia/nested/\n"},
			sent: []string{patterns + "?path=ia", measuredAfter},
		},
		{
			name:   "ls, answered for the folder",
			args:   []string{"ls", "archive:ia"},
			routes: map[string][]standInAnswer{entries: {ok(listing)}, query: {ok(noRows)}},
			want: commandRun{stdout: "Inventory as of 2026-11-25 12:23 UTC · @AGE@\n" +
				"NAME   KIND    FILES       SIZE  MODIFIED  REGISTERED\n" +
				"exact  object      1  128.0 KiB  —         \n"},
			sent: []string{entries + "?path=ia", measuredAfter},
		},
		{
			name: "show, answered for the folder",
			args: []string{"show", "archive:ia"},
			routes: map[string][]standInAnswer{
				"GET " + tsvPathBase + "/path":  {ok(`{"storage_id":"` + tsvPathID + `","path":"ia/","registered_at":"2026-11-25T12:30:00Z"}`)},
				"GET " + tsvPathBase + "/usage": {ok(`{"storage_id":"` + tsvPathID + `","path":"ia/","kind":"prefix","coverage":"full","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","observed_at":"2026-11-25T12:23:40Z","current_through":"2026-11-25T12:23:40Z","subtree":{"file_count":5,"size_bytes":332582},"estimated_storage_cost":{"billable_bytes":593716,"monthly_usd":"0.000007","price_basis":"provider","unpriced_bytes":0,"unpriced_objects":0}}`)},
			},
			want: commandRun{stdout: "Path:           archive:ia/\n" +
				"Registered:     2026-11-25 12:30 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           <$1 a month, storage only. Inventory as of 2026-11-25 12:23 UTC\n" +
				"                Deleting these objects may save less.\n"},
			sent: []string{"GET " + tsvPathBase + "/path?path=ia", "GET " + tsvPathBase + "/usage?path=ia%2F&depth=0"},
		},
		{
			name: "du --refresh",
			args: []string{"du", "archive:ia", "--refresh"},
			routes: map[string][]standInAnswer{
				entries: {ok(listing)},
				"GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0": {ok(imported)},
			},
			want: commandRun{stderr: "error: the inventory in use was imported\n  to read it live: varve du --live archive:ia/\n", exit: 1},
			sent: []string{entries + "?path=ia&limit=1", "GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0", "GET /api/v1/record"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.routes["GET /api/v1/storage/archive"] = []standInAnswer{ok(archive)}
			c.routes["GET /api/v1/record"] = []standInAnswer{ok(`{"server": {"read_only": false}}`)}
			server, stand := serveRoutes(t, c.routes)
			got := runAgainst(t, server, c.args...)

			var sent []string
			for _, request := range stand.sent[1:] {
				line := request.route
				if request.query != "" {
					line += "?" + request.query
				}
				if request.body != "" {
					line += " " + request.body
				}
				sent = append(sent, line)
			}
			c.want.stdout = withInventoryAge(c.want.stdout, got.stdout)
			got.check(t, c.want)
			if !slices.Equal(sent, c.sent) {
				t.Errorf("sent %q, want %q", sent, c.sent)
			}
		})
	}
}

// TestRemovalNamesTheFolder checks that a command that removes sends a
// Bucket key typed without its final slash as typed, and where the key is
// not registered and its folder is, names the folder in its one step: in
// the error of a refusal that names it (folder_path), and in the note of a
// patch of removals alone, after one read learns the folder.
func TestRemovalNamesTheFolder(t *testing.T) {
	const (
		remove  = "DELETE " + tsvPathBase + "/path"
		patch   = "PATCH " + tsvPathBase + "/path"
		refresh = "POST " + tsvPathBase + "/path/refresh"
		entries = "GET " + tsvPathBase + "/entries"
	)
	notRegistered := refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"storage_id":"`+tsvPathID+`","path":"events","nearest_registered_path":"","folder_path":"events/"}`)
	nothingRemoved := ok(`{"changed":false,"created":false,"refresh":{"error":null,"outcome":"skipped","source":null},"registration":null}`)
	folder := ok(`{"path":"events/","items":[{"name":"part-0","path":"events/part-0","kind":"object"}],"total":null,"next_cursor":null,"warnings":[]}`)

	for _, c := range []struct {
		args []string
		want commandRun
		sent []string
	}{
		{
			[]string{"unregister", "archive:events", "--force"},
			commandRun{stderr: "error: archive:events is not registered\n  to name the folder: varve unregister --force archive:events/\n", exit: 1},
			[]string{remove + "?force=true&path=events"},
		},
		{
			[]string{"unregister", "archive:events"},
			commandRun{stderr: "error: archive:events is not registered\n  to name the folder: varve unregister archive:events/\n", exit: 1},
			[]string{remove + "?path=events"},
		},
		{
			[]string{"refresh", "archive:events", "--exact"},
			commandRun{stderr: "error: archive:events is not registered\n  to name the folder: varve refresh --exact archive:events/\n", exit: 1},
			[]string{refresh + "?path=events {}"},
		},
		{
			[]string{"untag", "archive:events", "owner"},
			commandRun{stderr: "note: archive:events is not registered; nothing to remove\n  to name the folder: varve untag archive:events/ owner\n"},
			[]string{patch + `?path=events {"tags":{"owner":null}}`, entries + "?path=events&limit=1"},
		},
		{
			[]string{"edit", "archive:events", "--remove-description"},
			commandRun{stderr: "note: archive:events is not registered; nothing to remove\n  to name the folder: varve edit --remove-description archive:events/\n"},
			[]string{patch + `?path=events {"description":null}`, entries + "?path=events&limit=1"},
		},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(`{"id": "` + tsvPathID + `", "slug": "archive", "kind": "bucket", "reader": "server", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
				remove:                        {notRegistered},
				refresh:                       {notRegistered},
				patch:                         {nothingRemoved},
				entries:                       {folder},
			})
			runAgainst(t, server, c.args...).check(t, c.want)

			var sent []string
			for _, request := range stand.sent[1:] {
				line := request.route
				if request.query != "" {
					line += "?" + request.query
				}
				if request.body != "" {
					line += " " + request.body
				}
				sent = append(sent, line)
			}
			if !slices.Equal(sent, c.sent) {
				t.Errorf("sent %q, want %q", sent, c.sent)
			}
		})
	}
}
