// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// sentQuery runs args against a stand-in server and returns the body of
// the one queryPaths request they send, and its filter.query.
func sentQuery(t *testing.T, args ...string) (string, string) {
	t.Helper()
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
	})

	got := runAgainst(t, server, args...)
	if got.exit != exitDone || len(stand.sent) != 1 {
		t.Fatalf("%v: exit %d, %d requests: %s", args, got.exit, len(stand.sent), got.stderr)
	}
	var body struct {
		Filter struct {
			Query string `json:"query"`
		} `json:"filter"`
	}
	if err := json.Unmarshal([]byte(stand.sent[0].body), &body); err != nil {
		t.Fatal(err)
	}

	return stand.sent[0].body, body.Filter.Query
}

// TestFindFlagsWriteQueryText checks the filter.query the filter flags
// write: their terms first, in the order of the flags, each value quoted,
// then --query, in parentheses when its top level is joined by OR.
func TestFindFlagsWriteQueryText(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"find", "--query", "env:prod -stage:tmp"}, `env:prod -stage:tmp`},
		{[]string{"find", "-q", "-area:work"}, `-area:work`},
		{[]string{"find", "-q=-area:work"}, `-area:work`},
		{[]string{"find", "--tag", "team=core"}, `team:"core"`},
		{[]string{"find", "--tag", "team=core", "--tag", "env=prod", "--tag", "team=ops"}, `team:"core","ops" env:"prod"`},
		{[]string{"find", "--tag", `owner=Diaz, "A"`}, `owner:"Diaz, \"A\""`},
		{[]string{"find", "--tag", "size=big"}, `"size":"big"`},
		{[]string{"find", "--direct-tag", "owner=dana"}, `direct:owner:"dana"`},
		{[]string{"find", "--missing-tag", "owner", "--missing-tag", "stage"}, `-owner:* -stage:*`},
		{[]string{"find", "--refresh-status", "never", "--refresh-status", "absent"}, `refresh:never,absent`},
		{[]string{"find", "--min-size", "1K", "--max-file-size", "2K"}, `size:>=1024 file_size:<=2048`},
		{[]string{"find", "--registered-since", "2026-01-02T03:04:05Z", "--modified-before", "2026-02-01T00:00:00Z"}, `registered:>=2026-01-02T03:04:05Z modified:<2026-02-01T00:00:00Z`},
		{[]string{"find", "--refreshed-since", "2026-01-02T03:04:05Z", "--refreshed-before", "2026-02-01T00:00:00Z"}, `refreshed:>=2026-01-02T03:04:05Z refreshed:<2026-02-01T00:00:00Z`},
		{[]string{"find", "--registered-before", "2026-02-01T00:00:00Z", "--modified-since", "2026-01-02T03:04:05Z"}, `registered:<2026-02-01T00:00:00Z modified:>=2026-01-02T03:04:05Z`},
		{[]string{"find", "--tag", "team=core", "-q", "env:prod OR env:dev"}, `team:"core" (env:prod OR env:dev)`},
		{[]string{"find", "--tag", "team=core", "-q", "(env:prod OR env:dev) x"}, `team:"core" (env:prod OR env:dev) x`},
		{[]string{"search", "atlas", "env:prod"}, `"atlas" "env:prod"`},
		{[]string{"search", "s3://atlas/x", `say "hi"`, "--tag", "team=core", "-q", "a:b"}, `"s3://atlas/x" "say \"hi\"" team:"core" a:b`},
	} {
		if _, got := sentQuery(t, append([]string{test.args[0], "-o", "json"}, test.args[1:]...)...); got != test.want {
			t.Errorf("%q: query = %s, want %s", test.args, got, test.want)
		}
	}

	if body, query := sentQuery(t, "find", "-o", "json", "--include-varve"); query != "" || !strings.Contains(body, `"include_varve":true`) {
		t.Errorf("--include-varve alone sends %s", body)
	}
}

// find refuses, before any request, two flags that cannot be used
// together and a flag given without the one it needs.
func TestFindRefusesFlagsThatDoNotCombine(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--limit", "5", "--all"}, "--limit and --all cannot be used together"},
		{[]string{"--group-by", "team", "--limit", "5"}, "--group-by and --limit cannot be used together"},
		{[]string{"--group-by", "team", "--all"}, "--group-by and --all cannot be used together"},
		{[]string{"--group-by", "team", "--sort", "size"}, "--group-by and --sort cannot be used together"},
		{[]string{"--group-sort", "files"}, "--group-sort needs --group-by"},
		{[]string{"--group-limit", "1"}, "--group-limit needs --group-by"},
	} {
		server, stand := serveRoutes(t, nil)
		runAgainst(t, server, append([]string{"find"}, test.args...)...).check(t, commandRun{
			stderr: "error: " + test.want + "\n  see: varve find --help\n",
			exit:   exitUsage,
		})
		if len(stand.sent) != 0 {
			t.Errorf("%q: sent %d requests, want none", test.args, len(stand.sent))
		}
	}
}

// TestFindRefusesFlagsTheQueryWouldMisread refuses, before any request, a
// key, a value or a status that would read as something else once written
// into the query: a negation, free text, another condition, or a tag
// that matches nothing.
func TestFindRefusesFlagsTheQueryWouldMisread(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--tag", "-owner=-tmp"}, `--tag: "-owner" is not a key`},
		{[]string{"--tag", "a b=v"}, `--tag: "a b" is not a key`},
		{[]string{"--direct-tag", "Owner=dana"}, `--direct-tag: "Owner" is not a key`},
		{[]string{"--missing-tag", "threads:2"}, `--missing-tag: "threads:2" is not a key`},
		{[]string{"--tag", "owner="}, `--tag: a value of "owner" is empty`},
		{[]string{"--direct-tag", "owner=dana", "--direct-tag", "stage="}, `--direct-tag: a value of "stage" is empty`},
		{[]string{"--refresh-status", "full OR owner:-tmp"}, `--refresh-status needs never, absent, truncated or full, got "full OR owner:-tmp"`},
		// A time is sent in UTC, where these fall outside 0000 to 9999.
		{[]string{"--registered-since", "0000-01-01T00:00:00+01:00"}, `--registered-since needs TIME`},
		{[]string{"--modified-before", "9999-12-31T23:30:00-01:00"}, `--modified-before needs TIME`},
	} {
		server, stand := serveRoutes(t, nil)
		got := runAgainst(t, server, append([]string{"find"}, test.args...)...)
		if got.exit != exitUsage || len(stand.sent) != 0 || !strings.Contains(got.stderr, test.want) {
			t.Errorf("%q: exit %d, %d requests, stderr %q; want %q", test.args, got.exit, len(stand.sent), got.stderr, test.want)
		}
	}
}

// TestFindQueryErrorIsOfWhatWasTyped refuses a --query that cannot be read
// with where it goes wrong in the text typed, whatever the other flags
// write before it.
func TestFindQueryErrorIsOfWhatWasTyped(t *testing.T) {
	for _, args := range [][]string{
		{"find", "-q", `café "x`, "-o", "json"},
		{"find", "--tag", "owner=x", "--min-size", "1K", "-q", `café "x`, "-o", "json"},
		{"search", "word", "-q", `café "x`, "-o", "json"},
	} {
		server, stand := serveRoutes(t, nil)
		got := runAgainst(t, server, args...)
		var answer struct {
			Error struct {
				Code    string         `json:"code"`
				Message string         `json:"message"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(got.stderr), &answer); err != nil || len(stand.sent) != 0 {
			t.Fatalf("%q: exit %d, %d requests, stderr %q", args, got.exit, len(stand.sent), got.stderr)
		}
		if answer.Error.Code != "INVALID_REQUEST" || answer.Error.Details["field"] != "filter.query" ||
			answer.Error.Details["start"] != 5.0 || answer.Error.Details["end"] != 7.0 || !strings.Contains(answer.Error.Message, "(at character 6)") {
			t.Errorf("%q: %+v, want the quote at character 6", args, answer.Error)
		}
	}
}

// TestDuQueryErrorIsTheCLIs refuses a du --query that the server would
// refuse before any request, in the CLI's JSON error form under -o json,
// and after a TARGET that is a command-line mistake.
func TestDuQueryErrorIsTheCLIs(t *testing.T) {
	long := strings.Repeat("ext:bam ", 512) + "ext:bam"
	for _, test := range []struct {
		args    []string
		details map[string]any
	}{
		{[]string{"du", "archive:", "-q", "files:>10", "-o", "json"}, map[string]any{"field": "query", "start": 0.0, "end": 6.0}},
		{[]string{"du", "archive:", "-q", long, "-o", "json"}, map[string]any{"field": "query"}},
	} {
		server, stand := serveRoutes(t, nil)
		got := runAgainst(t, server, test.args...)
		var answer struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(got.stderr), &answer); err != nil || got.exit != exitFailure || len(stand.sent) != 0 {
			t.Errorf("%.40q: exit %d, %d requests, stderr %q", test.args, got.exit, len(stand.sent), got.stderr)
			continue
		}
		if answer.Error.Code != "INVALID_REQUEST" || !reflect.DeepEqual(answer.Error.Details, test.details) {
			t.Errorf("%.40q: %+v, want INVALID_REQUEST with %v", test.args, answer.Error, test.details)
		}
	}

	server, stand := serveRoutes(t, nil)
	got := runAgainst(t, server, "du", "ftp://x", "-q", "files:>10")
	if got.exit != exitUsage || len(stand.sent) != 0 || !strings.Contains(got.stderr, "scheme") {
		t.Errorf("a mistaken TARGET and query: exit %d, %d requests, stderr %q; want the TARGET's mistake", got.exit, len(stand.sent), got.stderr)
	}
}

// Find says how many automatic registrations the answer hid, after its
// other notes, in table and wide alone.
func TestFindNotesHiddenAutomaticRegistrations(t *testing.T) {
	for _, tc := range []struct {
		omitted string
		args    []string
		stderr  string
	}{
		{"3", nil, "note: no registered paths match\nnote: 3 automatic registrations are hidden; --include-automatic lists them\n"},
		{"1", []string{"-o", "wide"}, "note: no registered paths match\nnote: 1 automatic registration is hidden; --include-automatic lists it\n"},
		{"0", nil, "note: no registered paths match\n"},
		{"3", []string{"-o", "json"}, ""},
		{"3", []string{"-o", "tsv"}, ""},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"omitted_automatic_count":` + tc.omitted + `,"next_cursor":null,"groups":{}}`)},
		})
		got := runAgainst(t, server, append([]string{"find"}, tc.args...)...)
		if got.exit != exitDone || got.stderr != tc.stderr {
			t.Errorf("%v with %s hidden: exit %d, stderr %q, want %q", tc.args, tc.omitted, got.exit, got.stderr, tc.stderr)
		}
		if slices.Contains(tc.args, "json") && !strings.Contains(got.stdout, `"omitted_automatic_count": `+tc.omitted) {
			t.Errorf("-o json: %q", got.stdout)
		}
	}
}
