// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The two pages of ls work:x --live --all, one entry each.
const (
	firstEntryPage  = `{"items": [{"display_name": "a", "path": "x /a", "kind": "file"}], "next_cursor": "c2", "total": 2, "listing": {"source": "live", "coverage": "full", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": []}`
	secondEntryPage = `{"items": [{"display_name": "b", "path": "x /b", "kind": "file"}], "next_cursor": null, "total": 2, "listing": {"source": "live", "coverage": "full", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": []}`
)

// TestListProgressLine checks the line of progress of a list on a
// terminal's standard error: the waiting line's frame, under the list's
// target as it prints, or the list's command where it has none, drawn
// before the first page of ls answers and between pages, and erased
// before anything else is written there and before the list is printed.
func TestListProgressLine(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	tests := []struct {
		args          []string
		first, second string
		holdFirst     bool
		frame         string
		want          string
		after         string
	}{
		{
			args:      []string{"ls", "work:x ", "--live"},
			first:     strings.Replace(firstEntryPage, `"c2"`, "null", 1),
			holdFirst: true,
			frame:     "\r\x1b[2K  reading work:x\\u{20} live · 0 rows · ",
			want: "Listed live at 10:00 UTC · one level\n" +
				"NAME  KIND  FILES  ON DISK  MODIFIED  REGISTERED\n" +
				"a     file      1        —  —         \n",
			after: "note: 1 path cannot be typed as printed; -o wide has the form to type\r\n",
		},
		{
			args:   []string{"ls", "work:x ", "--live", "--all"},
			first:  firstEntryPage,
			second: secondEntryPage,
			frame:  "\r\x1b[2K  reading work:x\\u{20} live · 1 of 2 rows · ",
			want: "Listed live at 10:00 UTC · one level\n" +
				"NAME  KIND  FILES  ON DISK  MODIFIED  REGISTERED\n" +
				"a     file      1        —  —         \n" +
				"b     file      1        —  —         \n",
			after: "note: 2 paths cannot be typed as printed; -o wide has the form to type\r\n",
		},
		{
			args:   []string{"find", "work:x", "--all"},
			first:  strings.Replace(firstPathPage, `"total": 3`, `"total": 2`, 1),
			second: strings.Replace(secondPathPage, `"total": 3`, `"total": 2`, 1),
			frame:  "\r\x1b[2K  reading work:x · 2 of 2 rows · ",
			want: "PATH    KIND  FILES  ON DISK  REFRESHED\n" +
				"work:a  —         —        —  never\n" +
				"work:b  —         —        —  never\n" +
				"work:c  —         —        —  never\n",
		},
		{
			args:   []string{"storage", "list", "--all"},
			first:  `{"items": [` + standInStorage + `], "next_cursor": "c2", "total": 2}`,
			second: `{"items": [{"id": "bk_d6jc2s8fctc5g3p2m7h0", "slug": "plain", "kind": "bucket", "reader": "server"}], "next_cursor": null, "total": 2}`,
			frame:  "\r\x1b[2K  reading storage list · 1 of 2 rows · ",
			want: "ADDRESS  KIND        URI  DESCRIPTION\n" +
				"work:    filesystem       \n" +
				"plain:   bucket           \n",
		},
	}
	for _, test := range tests {
		release := make(chan struct{})
		stdout, got := listOnTerminal(t, heldPages(t, test.first, test.second, test.holdFirst, release, nil), release, test.frame, test.args)
		erased := strings.LastIndex(got, eraseLine) + len(eraseLine)
		frames, after := got[:erased], got[erased:]
		if !strings.HasPrefix(frames, test.frame) || strings.Contains(frames, "\n") || after != test.after {
			t.Errorf("%v: the terminal had %q; want frames drawn over each other, erased, then %q", test.args, got, test.after)
		}
		if stdout != test.want {
			t.Errorf("%v: stdout %q, want %q", test.args, stdout, test.want)
		}
	}
}

// TestListProgressClearsBeforeTrace holds the first page until progress is
// visible, then checks the trace of the next request is written on a clear line.
func TestListProgressClearsBeforeTrace(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	release := make(chan struct{})
	server := heldPages(t, firstEntryPage, secondEntryPage, true, release, nil)
	args := []string{"ls", "work:x ", "--live", "--all", "--verbose"}
	_, got := listOnTerminal(t, server, release, "reading work:x\\u{20} live · 0 rows · ", args)
	if !strings.Contains(got, "\r"+eraseLine+"verbose: GET ") {
		t.Errorf("terminal stderr got %q; want the progress frame erased before the second request trace", got)
	}
}

// TestPublicReadProgressHidesACredential checks the progress line of each read
// of a public Bucket by an address that may hold a credential.
func TestPublicReadProgressHidesACredential(t *testing.T) {
	const common = `"uri": "s3://bucket", "options": {}, "observed_at": "2026-11-20T10:00:00Z"`
	for command, answer := range map[string]string{
		"ls":       `{` + common + `, "items": [], "next_cursor": null, "total": 0, "listing": {"source": "live", "coverage": "full"}, "warnings": []}`,
		"du":       `{` + common + `, "kind": "prefix", "path": "a", "coverage": "full", "subtree": {"file_count": 0, "size_bytes": 0}, "children": []}`,
		"patterns": `{` + common + `, "path": "a", "coverage": "full", "algorithm_version": "x", "abstained": true, "rows": [], "subtree": {"file_count": 0, "size_bytes": 0}, "direct": {"file_count": 0}, "covered": {"file_count": 0}, "outside": {"file_count": 0}, "descriptors": {"file_count": 0}}`,
	} {
		release := make(chan struct{})
		held := heldPages(t, answer, "", true, release, nil).Config.Handler
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/public-bucket/") {
				held.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		}))
		t.Cleanup(server.Close)
		listOnTerminal(t, server, release, "reading s3:///[redacted]@bucket/a live", []string{command, "--anonymous", "s3:///KEY:PRIVATE@bucket/a"})
	}
}

// listOnTerminal runs a list with args against server, standard error a
// terminal, until the terminal shows frame, then closes release, which
// server holds an answer for, and returns standard output and all the
// command wrote on the terminal.
func listOnTerminal(t *testing.T, server *httptest.Server, release chan struct{}, frame string, args []string) (string, string) {
	t.Helper()
	terminal := openTerminal(t)
	var stdout bytes.Buffer
	ended := make(chan int, 1)
	go func() {
		root := New(nil, nil, &stdout, terminal.tty, BuildInfo{}, Runners{})
		ended <- Run(context.Background(), root, append(args, "--endpoint", server.URL))
	}()

	if err := terminal.master.SetReadDeadline(time.Now().Add(streamDeadline)); err != nil {
		t.Fatal(err)
	}
	var shown []byte
	buffer := make([]byte, 4096)
	for !bytes.Contains(shown, []byte(frame)) {
		n, err := terminal.master.Read(buffer)
		shown = append(shown, buffer[:n]...)
		if err != nil {
			close(release)
			t.Fatalf("%v: the terminal had %q, and no frame %q: %v", args, shown, frame, err)
		}
	}
	close(release)

	if exit := <-ended; exit != 0 {
		t.Fatalf("%v: exit %d", args, exit)
	}
	return stdout.String(), strings.TrimSuffix(string(shown)+terminal.written(t), terminalEnd)
}
