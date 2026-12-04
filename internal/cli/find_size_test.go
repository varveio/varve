// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestFindSizeBoundsSent checks the integers find sends for --min-size
// and --max-size: exact past 2^53, a fraction of a byte rounded inward,
// and the largest int64 as a maximum leaving the upper end open. They
// bound shown_bytes, the figure a row shows, and --min-file-size and
// --max-file-size bound size_bytes.
func TestFindSizeBoundsSent(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--min-size", "9007199254740993"}, `{"gte":9007199254740993}`},
		{[]string{"--min-size", "9223372036854775807"}, `{"gte":9223372036854775807}`},
		{[]string{"--max-size", "9223372036854775806"}, `{"lt":9223372036854775807}`},
		{[]string{"--max-size", "9223372036854775807"}, `{"gte":0}`},
		{[]string{"--min-size", "5", "--max-size", "9223372036854775807"}, `{"gte":5}`},
		{[]string{"--min-size", "1.1K", "--max-size", "1.1K"}, `{"gte":1127,"lt":1127}`},
		{[]string{"--min-size", "1.5GB", "--max-size", "2TiB"}, `{"gte":1500000000,"lt":2199023255553}`},
		{[]string{"--min-size", "5", "--max-size", "1.1K"}, `{"gte":5,"lt":1127}`},
		{[]string{"--min-file-size", "5", "--max-file-size", "1.1K"}, `{"gte":5,"lt":1127}`},
	} {
		field := "shown_bytes"
		if strings.HasSuffix(tc.args[0], "-file-size") {
			field = "size_bytes"
		}
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
		})

		got := runAgainst(t, server, append([]string{"find", "-o", "json"}, tc.args...)...)
		if got.exit != exitDone || len(stand.sent) != 1 {
			t.Errorf("%v: exit %d, %d requests: %s", tc.args, got.exit, len(stand.sent), got.stderr)
			continue
		}
		var body struct {
			Filter map[string]json.RawMessage `json:"filter"`
		}
		if err := json.Unmarshal([]byte(stand.sent[0].body), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Filter) != 1 {
			t.Errorf("%v: filter = %s, want %s alone", tc.args, stand.sent[0].body, field)
		}

		var sent bytes.Buffer
		if err := json.Compact(&sent, body.Filter[field]); err != nil || sent.String() != tc.want {
			t.Errorf("%v: %s = %s, want %s", tc.args, field, sent.String(), tc.want)
		}
	}
}

// TestFindSizeMistakes checks that a SIZE that is malformed or above the
// largest int64 is a mistake of the command line and sends nothing.
func TestFindSizeMistakes(t *testing.T) {
	for _, value := range []string{"1i", "1Ki", "1P", "1KiBB", "9223372036854775808", "9223372036854775807.5", "8EiB"} {
		server, stand := serveRoutes(t, nil)

		got := runAgainst(t, server, "find", "--min-size", value)
		if got.exit != exitUsage || !strings.HasPrefix(got.stderr, "error: ") || len(stand.sent) != 0 {
			t.Errorf("--min-size %s: exit %d, %d requests, stderr %q", value, got.exit, len(stand.sent), got.stderr)
		}
	}
}

func TestFindSizeWithExplicitRefreshStatus(t *testing.T) {
	for _, tc := range []struct {
		statuses   []string
		wantSize   string
		wantStatus string
	}{
		{[]string{"truncated"}, `{"gte":5}`, `["truncated"]`},
		{[]string{"truncated", "full"}, `{"gte":5}`, `["truncated","full"]`},
	} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
		})
		args := []string{"find", "-o", "json", "--min-size", "5"}
		for _, status := range tc.statuses {
			args = append(args, "--refresh-status", status)
		}
		got := runAgainst(t, server, args...)
		if got.exit != exitDone || len(stand.sent) != 1 {
			t.Fatalf("find with %q: exit %d, %d requests", tc.statuses, got.exit, len(stand.sent))
		}
		for _, want := range []string{`"shown_bytes":` + tc.wantSize, `"observation_status":` + tc.wantStatus} {
			if !strings.Contains(stand.sent[0].body, want) {
				t.Errorf("find with %q: expected %s in %s", tc.statuses, want, stand.sent[0].body)
			}
		}
	}
}

func TestFindAndSearchShownSizeBoundsSent(t *testing.T) {
	for _, args := range [][]string{{"find"}, {"search", "atlas"}} {
		t.Run(args[0], func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
			})

			got := runAgainst(t, server, append(args, "--min-size", "1GiB", "--max-size", "2GiB", "--sort", "size")...)
			if got.exit != exitDone || len(stand.sent) != 1 {
				t.Fatalf("exit %d, %d requests: %s", got.exit, len(stand.sent), got.stderr)
			}
			if strings.Contains(stand.sent[0].body, `"observation_status"`) {
				t.Errorf("query = %s, want no observation_status", stand.sent[0].body)
			}
			for _, want := range []string{
				`"shown_bytes":{"gte":1073741824,"lt":2147483649}`,
				`"sort":"shown_bytes"`,
			} {
				if !strings.Contains(stand.sent[0].body, want) {
					t.Errorf("query = %s, want %s", stand.sent[0].body, want)
				}
			}
		})
	}
}
