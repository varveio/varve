// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestErrorColorFollowsStderr checks that redirecting either stream does
// not change how the other stream is styled.
func TestErrorColorFollowsStderr(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("VARVE_OUTPUT", "")

	t.Run("stderr is a terminal", func(t *testing.T) {
		terminal, written := openDrainedTerminal(t, 120)
		var stdout bytes.Buffer

		root := New(nil, nil, &stdout, terminal, BuildInfo{}, Runners{})
		exit := Run(t.Context(), root, []string{"noncommand"})
		if got := written(); exit != 2 || !strings.HasPrefix(got, "\x1b[31merror\x1b[0m: ") {
			t.Errorf("exit %d, terminal stderr %q, want exit 2 and a red error prefix", exit, got)
		}
	})

	t.Run("stdout is a terminal", func(t *testing.T) {
		terminal, written := openDrainedTerminal(t, 120)
		var stderr bytes.Buffer

		root := New(nil, nil, terminal, &stderr, BuildInfo{}, Runners{})
		exit := Run(t.Context(), root, []string{"noncommand"})
		_ = written()
		if got := stderr.String(); exit != 2 || !strings.HasPrefix(got, "error: ") || strings.Contains(got, "\x1b") {
			t.Errorf("exit %d, redirected stderr %q, want exit 2 and an unstyled error", exit, got)
		}
	})
}

// TestInventoryTips checks the exact stderr on the terminal and checks the
// inventory command offered in the note.
func TestInventoryTips(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	const note = "note: an inventory makes exploring archive faster\n  to take an inventory: varve inventory create archive\n"

	run := func(t *testing.T, connect Connect, destination string, args ...string) (int, string) {
		t.Helper()
		terminal, written := openDrainedTerminal(t, 120)
		var out io.Writer = terminal
		switch destination {
		case "pipe":
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			out = writer
		case "other terminal":
			other, readOther := openDrainedTerminal(t, 120)
			defer readOther()
			out = other
		}
		root := New(connect, connect, out, terminal, BuildInfo{}, Runners{})
		var stderr bytes.Buffer
		// Separate stderr from stdout after New detects their terminal.
		root.SetErr(&stderr)
		var status int
		synctest.Test(t, func(t *testing.T) { status = Run(t.Context(), root, args) })
		_ = written()

		return status, stderr.String()
	}

	for _, cmd := range []string{"du", "patterns", "ls"} {
		t.Run("public "+cmd, func(t *testing.T) {
			const want = "note: an inventory makes exploring s3://example-public faster\n  to add the Bucket: varve storage add s3://example-public --anonymous --s3-region eu-west-1\n  then use the slug printed by storage add: varve inventory create SLUG\n"
			for _, test := range []struct {
				duration           time.Duration
				dest, format, want string
			}{{2 * time.Second, "same terminal", "table", want}, {2*time.Second - time.Nanosecond, "same terminal", "table", ""}, {2 * time.Second, "pipe", "table", ""}, {2 * time.Second, "same terminal", "tsv", ""}, {2 * time.Second, "same terminal", "json", ""}} {
				connect := inventoryTipStandIn(t, false, true, "[]", false, test.duration)
				status, stderr := run(t, connect, test.dest, cmd, "s3://example-public/private/", "--anonymous", "-o", test.format)
				if status != 0 || stderr != test.want {
					t.Errorf("%s/%s after %v: exit %d, stderr %q, want %q", test.dest, test.format, test.duration, status, stderr, test.want)
				}
			}
		})
	}

	for _, args := range [][]string{
		{"du", "archive:private/"},
		{"patterns", "archive:private/"},
		{"ls", "archive:private/"},
		{"ls", "archive:private/", "--live"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			connect := inventoryTipStandIn(t, false, true, "[]", false, 2*time.Second-time.Nanosecond)
			if exit, stderr := run(t, connect, "same terminal", args...); exit != 0 || stderr != "" {
				t.Fatalf("just below two seconds: exit %d, stderr %q, want exit 0 and empty stderr", exit, stderr)
			}

			connect = inventoryTipStandIn(t, false, true, "[]", false, 2*time.Second)
			if exit, stderr := run(t, connect, "same terminal", args...); exit != 0 || stderr != note {
				t.Fatalf("exit %d, stderr %q, want exit 0 and stderr %q", exit, stderr, note)
			}

			for _, destination := range []string{"pipe", "other terminal"} {
				if status, got := run(t, connect, destination, args...); status != 0 || got != "" {
					t.Errorf("stdout to %s: exit %d, stderr %q, want exit 0 and empty stderr", destination, status, got)
				}
			}

			for _, format := range []string{"json", "tsv"} {
				if status, got := run(t, connect, "same terminal", append(args, "-o", format)...); status != 0 || got != "" {
					t.Errorf("%s: exit %d, stderr %q, want exit 0 and empty stderr", format, status, got)
				}
			}

			forced := args[len(args)-1] == "--live"
			connect = inventoryTipStandIn(t, true, forced, "[]", false, 2*time.Second)
			if status, got := run(t, connect, "same terminal", args...); status != 0 || got != "" {
				t.Errorf("inventory in use: exit %d, stderr %q, want exit 0 and empty stderr", status, got)
			}
		})
	}
}

// TestInventoryTipOfADiskWithAnInventory offers the inventory in use after a
// slow --live read of a disk that has one, and no inventory create.
func TestInventoryTipOfADiskWithAnInventory(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const observed = `"observed_at":"2999-01-01T00:00:00.000000000Z"`
	const measure = `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
	work := strings.TrimSuffix(standInWorkAt("/mnt/work"), "}") + `,"live_listing":true,"inventory_id":"` + standInInventoryID + `"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":                           {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/storage/work":                     {ok(work)},
		"GET /api/v1/storage/" + id:                    {ok(work)},
		"POST /api/v1/paths/query":                     {ok(`{"items":[]}`)},
		"GET /api/v1/storage/" + id + "/usage":         {ok(`{"kind":"directory",` + observed + `,"path":"data","coverage":"full","subtree":` + measure + `,"children":[]}`)},
		"GET /api/v1/storage/" + id + "/entries":       {ok(`{"items":[],"listing":{"source":"live","coverage":"full"},"warnings":[]}`)},
		"GET /api/v1/storage/" + id + "/path-patterns": {ok(`{"path":"data",` + observed + `,"coverage":"full","algorithm_version":"sample-frozen-22","abstained":true,"rows":[],"subtree":` + measure + `,"direct":` + measure + `,"covered":` + measure + `,"outside":` + measure + `,"descriptors":` + measure + `}`)},
	})
	for _, tc := range []struct{ typed, step string }{
		{"du work:data --live --depth 0", "varve du --depth=0 work:data"},
		{"ls work:data --live --max-duration 9s", "varve ls work:data"},
		{"patterns work:data --live --values", "varve patterns --values work:data"},
	} {
		terminal, written := openDrainedTerminal(t, 120)
		synctest.Test(t, func(t *testing.T) {
			connect := connectHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/api/v1/storage/"+id+"/") {
					time.Sleep(2 * time.Second) // the bubble's clock: no time passes
				}
				server.Config.Handler.ServeHTTP(w, r)
			}))
			Run(t.Context(), New(connect, connect, terminal, terminal, BuildInfo{}, Runners{}), strings.Fields(tc.typed))
		})
		want := "note: the inventory in use of work answers faster\n  to read it from that inventory: " + tc.step + "\n"
		if got := written(); !strings.HasSuffix(got, want) || strings.Contains(got, "inventory create") {
			t.Errorf("%s: the terminal has %q, want it to end %q", tc.typed, got, want)
		}
	}
}

// inventoryTipStandIn serves the Bucket archive, with an inventory in use
// when inUse and read live when live, and the public Bucket
// s3://example-public, whose live listings hold items, a JSON array, and
// are cut short when truncated. Each read of either takes duration on the
// clock of the synctest bubble the command runs in, and of archive is
// live when it should be.
func inventoryTipStandIn(t *testing.T, inUse, live bool, items string, truncated bool, duration time.Duration) Connect {
	t.Helper()
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const inv = "inv_d6jf8q0fctc5g3p2m7k0"
	const archive = "/api/v1/storage/" + id
	storage := fmt.Sprintf(`{"id":%q,"slug":"archive","kind":"bucket","reader":"server","live_listing":%t,"anonymous":true}`, id, live)
	if inUse {
		storage = strings.TrimSuffix(storage, "}") + `,"inventory_id":"` + inv + `"}`
	}
	const common = `"uri":"s3://example-public/private/","options":{"region":"eu-west-1"}`
	const observed = `"observed_at":"2999-01-01T00:00:00.000000000Z"`
	routes := map[string][]standInAnswer{
		"GET /api/v1/storage":                     {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		"GET /api/v1/storage/archive":             {ok(storage)},
		"GET " + archive:                          {ok(storage)},
		"POST /api/v1/paths/query":                {ok(`{"items":[]}`)},
		"GET /api/v1/public-bucket/usage":         {ok(`{` + common + `,"kind":"prefix","path":"private/","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"children":[]}`)},
		"GET /api/v1/public-bucket/entries":       {ok(`{` + common + `,"items":[],"listing":{"source":"live","coverage":"full"},"warnings":[]}`)},
		"GET /api/v1/public-bucket/path-patterns": {ok(`{` + common + `,"path":"private/","coverage":"full","algorithm_version":"sample-frozen-22","abstained":true,"rows":[],"subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0}}`)},
		"GET " + archive + "/usage":               {ok(`{"kind":"prefix",` + observed + `,"path":"private/","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"children":[]}`)},
		"GET " + archive + "/path-patterns":       {ok(`{"path":"private/",` + observed + `,"coverage":"full","algorithm_version":"sample-frozen-22","abstained":true,"rows":[],"subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0}}`)},
		"GET " + archive + "/entries":             {ok(`{"items":[{"display_name":"a","kind":"object"}],"listing":{"source":"inventory",` + observed + `,"coverage":"full","inventory_id":"` + inv + `"},"warnings":[]}`)},
	}
	switch {
	case live && truncated:
		routes["GET "+archive+"/entries"] = []standInAnswer{ok(`{"items":[],"listing":{"source":"live","coverage":"truncated"},"warnings":[]}`)}
	case live:
		routes["GET "+archive+"/entries"] = []standInAnswer{ok(`{"items":` + items + `,"listing":{"source":"live","coverage":"full"},"warnings":[]}`)}
	case !inUse:
		refused := refusal(http.StatusConflict, "INVENTORY_REQUIRED", fmt.Sprintf(`{"reason":"live_listing_off","storage_id":%q}`, id))
		for _, read := range []string{"/usage", "/path-patterns", "/entries"} {
			routes["GET "+archive+read] = []standInAnswer{refused}
		}
	}
	server, _ := serveRoutes(t, routes)

	return connectHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read := strings.TrimPrefix(r.URL.Path, archive)
		ofArchive := read != r.URL.Path && read != ""
		if ofArchive || strings.HasPrefix(r.URL.Path, "/api/v1/public-bucket/") {
			time.Sleep(duration) // the bubble's clock: no time passes
		}
		if ofArchive {
			if wantLive := live || !inUse; (r.URL.Query().Get("source") == "live") != wantLive {
				t.Errorf("%s: source = %q, want live = %t", r.URL.Path, r.URL.Query().Get("source"), wantLive)
			}
		}
		server.Config.Handler.ServeHTTP(w, r)
	}))
}

// TestNoteSetApartOnTheSameTerminal writes standard output and standard
// error on one terminal: one empty line sets the first note apart from
// the rows standard output printed above it, and none comes after a
// source line with no row under it or before a diagnostic.
func TestNoteSetApartOnTheSameTerminal(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	const note = "note: an inventory makes exploring archive faster\n  to take an inventory: varve inventory create archive\n"
	for _, tc := range []struct {
		name  string
		args  []string
		live  bool
		items string
		want  string
	}{
		{"no row", []string{"ls", "archive:private/", "--live"}, true, "[]", "one level\n" + note},
		{"cut short", []string{"ls", "archive:private/", "--live", "--max-duration", "2s"}, true, "[]", "warning: the listing is not complete\n" + note},
		{"a row", []string{"ls", "archive:private/", "--live"}, true, `[{"display_name":"a","path":"private/a","kind":"object"}]`, "\n\nnote: 1 row\n" + note},
		{"an error", []string{"du", "archive:private/"}, false, "[]", "error: archive is not read live\n  to allow live reads: varve storage edit archive --live-listing\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terminal, written := openDrainedTerminal(t, 120)
			connect := inventoryTipStandIn(t, false, tc.live, tc.items, slices.Contains(tc.args, "--max-duration"), 2*time.Second)
			synctest.Test(t, func(t *testing.T) {
				Run(t.Context(), New(connect, connect, terminal, terminal, BuildInfo{}, Runners{}), tc.args)
			})
			if got := written(); !strings.HasSuffix(got, tc.want) || strings.Contains(got, "\n\n\n") {
				t.Fatalf("the terminal has %q, want it to end %q", got, tc.want)
			}
		})
	}
}
