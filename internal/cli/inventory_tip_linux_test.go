// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
)

// TestErrorColorFollowsStderr checks that redirecting either stream does
// not change how the other stream is styled.
func TestErrorColorFollowsStderr(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("VARVE_OUTPUT", "")

	t.Run("stderr is a terminal", func(t *testing.T) {
		terminal, written := openTerminal(t, 120)
		var stdout bytes.Buffer

		root := cli.New(nil, nil, &stdout, terminal, cli.BuildInfo{}, cli.Runners{})
		exit := cli.Run(t.Context(), root, []string{"noncommand"})
		if got := written(); exit != 2 || !strings.HasPrefix(got, "\x1b[31merror\x1b[0m: ") {
			t.Errorf("exit %d, terminal stderr %q, want exit 2 and a red error prefix", exit, got)
		}
	})

	t.Run("stdout is a terminal", func(t *testing.T) {
		terminal, written := openTerminal(t, 120)
		var stderr bytes.Buffer

		root := cli.New(nil, nil, terminal, &stderr, cli.BuildInfo{}, cli.Runners{})
		exit := cli.Run(t.Context(), root, []string{"noncommand"})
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

	run := func(t *testing.T, connect cli.Connect, destination string, args ...string) (int, string) {
		t.Helper()
		terminal, written := openTerminal(t, 120)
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
			other, readOther := openTerminal(t, 120)
			defer readOther()
			out = other
		}
		root := cli.New(connect, connect, out, terminal, cli.BuildInfo{}, cli.Runners{})
		var stderr bytes.Buffer
		// Separate stderr from stdout after New detects their terminal.
		root.SetErr(&stderr)
		var status int
		synctest.Test(t, func(t *testing.T) { status = cli.Run(t.Context(), root, args) })
		_ = written()

		return status, stderr.String()
	}

	for _, cmd := range []string{"du", "summary", "ls"} {
		t.Run("public "+cmd, func(t *testing.T) {
			const want = "note: an inventory makes exploring s3://example-public faster\n  to add the Bucket: varve storage add s3://example-public --anonymous --s3-region eu-west-1\n  then use the slug printed by storage add: varve inventory create SLUG\n"
			for _, test := range []struct {
				duration           time.Duration
				dest, format, want string
			}{{2 * time.Second, "same terminal", "table", want}, {2*time.Second - time.Nanosecond, "same terminal", "table", ""}, {2 * time.Second, "pipe", "table", ""}, {2 * time.Second, "same terminal", "tsv", ""}, {2 * time.Second, "same terminal", "json", ""}} {
				connect := inventoryTipStandIn(t, false, true, "[]", test.duration)
				status, stderr := run(t, connect, test.dest, cmd, "s3://example-public/private/", "--anonymous", "-o", test.format)
				if status != 0 || stderr != test.want {
					t.Errorf("%s/%s after %v: exit %d, stderr %q, want %q", test.dest, test.format, test.duration, status, stderr, test.want)
				}
			}
		})
	}

	for _, args := range [][]string{
		{"du", "archive:private/"},
		{"summary", "archive:private/"},
		{"ls", "archive:private/"},
		{"ls", "archive:private/", "--live"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			connect := inventoryTipStandIn(t, false, true, "[]", 2*time.Second-time.Nanosecond)
			if exit, stderr := run(t, connect, "same terminal", args...); exit != 0 || stderr != "" {
				t.Fatalf("just below two seconds: exit %d, stderr %q, want exit 0 and empty stderr", exit, stderr)
			}

			connect = inventoryTipStandIn(t, false, true, "[]", 2*time.Second)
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
			connect = inventoryTipStandIn(t, true, forced, "[]", 2*time.Second)
			if status, got := run(t, connect, "same terminal", args...); status != 0 || got != "" {
				t.Errorf("inventory in use: exit %d, stderr %q, want exit 0 and empty stderr", status, got)
			}
		})
	}
}

// inventoryTipStandIn serves the storage and the listing responses without
// opening a record or contacting a Bucket; a live listing has items, a
// JSON array. The command runs on synctest's virtual clock.
func inventoryTipStandIn(t *testing.T, inUse, live bool, items string, duration time.Duration) cli.Connect {
	t.Helper()

	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const inv = "inv_d6jf8q0fctc5g3p2m7k0"
	const storagePath = "/api/v1/storage/"
	storage := fmt.Sprintf(`{"id":%q,"slug":"archive","kind":"bucket","live_listing":%t,"anonymous":true}`, id, live)
	if inUse {
		storage = strings.TrimSuffix(storage, "}") + `,"inventory_id":"` + inv + `"}`
	}
	client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/storage":
			io.WriteString(w, `{"items":[],"next_cursor":null,"total":0}`)
		case "/api/v1/public-bucket/usage", "/api/v1/public-bucket/file-patterns", "/api/v1/public-bucket/entries":
			time.Sleep(duration)
			const common = `"uri":"s3://example-public/private/","s3_region":"eu-west-1"`
			switch {
			case strings.HasSuffix(r.URL.Path, "/usage"):
				io.WriteString(w, `{`+common+`,"kind":"prefix","path":"private/","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"children":[]}`)
			case strings.HasSuffix(r.URL.Path, "/entries"):
				io.WriteString(w, `{`+common+`,"items":[],"listing":{"source":"live","coverage":"full"},"warnings":[]}`)
			default:
				io.WriteString(w, `{`+common+`,"path":"private/","coverage":"full","abstained":true,"rows":[],"subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0}}`)
			}
		case storagePath + "archive", storagePath + id:
			io.WriteString(w, storage)
		case "/api/v1/paths/query":
			io.WriteString(w, `{"items":[]}`)
		case storagePath + id + "/usage", storagePath + id + "/file-patterns", storagePath + id + "/entries":
			time.Sleep(duration)
			if wantLive := live || !inUse; (r.URL.Query().Get("source") == "live") != wantLive {
				t.Errorf("%s: source = %q, want live = %t", r.URL.Path, r.URL.Query().Get("source"), wantLive)
			}
			if !inUse && !live {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprintf(w, `{"error":{"code":"INVENTORY_REQUIRED","message":"live listing off","details":{"reason":"live_listing_off","storage_id":%q}}}`, id)
				return
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/usage"):
				io.WriteString(w, `{"kind":"prefix","observed_at":"2999-01-01T00:00:00.000000000Z","path":"private/","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"children":[]}`)
			case strings.HasSuffix(r.URL.Path, "/file-patterns"):
				io.WriteString(w, `{"path":"private/","observed_at":"2999-01-01T00:00:00.000000000Z","coverage":"full","abstained":true,"rows":[],"subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0}}`)
			case live && r.URL.Query().Has("max_duration_seconds"):
				io.WriteString(w, `{"items":[],"listing":{"source":"live","coverage":"truncated"},"warnings":[]}`)
			case live:
				io.WriteString(w, `{"items":`+items+`,"listing":{"source":"live","coverage":"full"},"warnings":[]}`)
			default:
				io.WriteString(w, `{"items":[{"display_name":"a","kind":"object"}],"listing":{"source":"inventory","observed_at":"2999-01-01T00:00:00.000000000Z","coverage":"full","inventory_id":"`+inv+`"},"warnings":[]}`)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	return func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}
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
			terminal, written := openTerminal(t, 120)
			connect := inventoryTipStandIn(t, false, tc.live, tc.items, 2*time.Second)
			synctest.Test(t, func(t *testing.T) {
				cli.Run(t.Context(), cli.New(connect, connect, terminal, terminal, cli.BuildInfo{}, cli.Runners{}), tc.args)
			})
			if got := written(); !strings.HasSuffix(got, tc.want) || strings.Contains(got, "\n\n\n") {
				t.Fatalf("the terminal has %q, want it to end %q", got, tc.want)
			}
		})
	}
}
