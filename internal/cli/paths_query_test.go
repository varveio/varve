// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// TestPathsQueryForm checks the form in which find asks each page of a
// query through a server: GET /api/v1/paths when the request target is
// at most maxGetAddress bytes and its parameters carry the query, POST
// /api/v1/paths/query otherwise. With --all each page takes the form its
// own address allows, with the cursor of the page before. A key the
// server refuses (INVALID_KEY) is named in the refusal of either form.
func TestPathsQueryForm(t *testing.T) {
	work := url.Values{"storage_ids": {"fs_d6jc2s8fctc5g3p2m7g0"}, "under_path": {""}}
	with := func(pairs ...string) url.Values {
		values := url.Values{}
		for key, value := range work {
			values[key] = value
		}
		for i := 0; i < len(pairs); i += 2 {
			values.Add(pairs[i], pairs[i+1])
		}
		return values
	}
	page := func(path, cursor string) standInAnswer {
		next := "null"
		if cursor != "" {
			next = `"` + cursor + `"`
		}
		return ok(`{"items":[{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"` + path + `","registered_at":"2026-11-24T03:10:00Z"}],"total":3,"next_cursor":` + next + `,"groups":{}}`)
	}
	rows := func(paths ...string) string {
		out := "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tunsized_files\tunmeasured_entries\n"
		for _, path := range paths {
			out += "fs_d6jc2s8fctc5g3p2m7g0\t" + path + "\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t2026-11-24T03:10:00.000000000Z\t\\N\t\\N\t\\N\t\\N\n"
		}
		return out
	}
	long := strings.TrimSpace(strings.Repeat("path:* ", 400))
	const keyStep = "  a key has: lowercase letters, digits, . _ and -, and starts with a letter or digit\n"
	longCursor := strings.Repeat("c", maxGetAddress)

	for _, tc := range []struct {
		name   string
		args   []string
		pages  []standInAnswer
		asked  []url.Values // nil for a POST
		stdout string
		// stderr, when set, is the refusal printed, with exit 1.
		stderr string
	}{
		{"a short query is a GET", []string{"-q", "path:*"}, []standInAnswer{page("a", "")},
			[]url.Values{with("query", "path:*")}, rows("a"), ""},
		{"a long query is a POST", []string{"-q", long}, []standInAnswer{page("a", "")},
			[]url.Values{nil}, rows("a"), ""},
		{"a key holding a comma is one element, refused as the server refuses it", []string{"--group-by", "project,area"}, []standInAnswer{refusal(http.StatusBadRequest, "INVALID_KEY", `{"key": "project,area", "reason": "grammar"}`)},
			[]url.Values{with("include", "groups", "group_by", "project,area")}, "", "error: \"project,area\" is not a valid key\n" + keyStep},
		{"an empty key has no GET form, refused as the server refuses it", []string{"--group-by", ""}, []standInAnswer{refusal(http.StatusBadRequest, "INVALID_KEY", `{"key": "", "reason": "grammar"}`)},
			[]url.Values{nil}, "", "error: \"\" is not a valid key\n" + keyStep},
		{"two keys are group_by twice, in order", []string{"--group-by", "project", "--group-by", "area", "-o", "json"}, []standInAnswer{ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
			[]url.Values{with("include", "groups", "group_by", "project", "group_by", "area")}, "", ""},
		{"each page of --all is a GET with its cursor", []string{"-q", "path:*", "--all"}, []standInAnswer{page("a", "c2"), page("b", "c3"), page("c", "")},
			[]url.Values{with("query", "path:*"), with("query", "path:*", "cursor", "c2"), with("query", "path:*", "cursor", "c3")}, rows("a", "b", "c"), ""},
		{"a page whose cursor makes the address too long is a POST", []string{"-q", "path:*", "--all"}, []standInAnswer{page("a", longCursor), page("b", "")},
			[]url.Values{with("query", "path:*"), nil}, rows("a", "b"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"POST /api/v1/paths/query": tc.pages,
			})

			got := runAgainst(t, server, append([]string{"find", "work:", "-o", "tsv"}, tc.args...)...)
			if tc.stderr != "" {
				got.check(t, commandRun{stderr: tc.stderr, exit: 1})
			} else if got.exit != exitDone || (tc.stdout != "" && got.stdout != tc.stdout) {
				t.Errorf("exit %d, stdout %q, stderr %q; want stdout %q", got.exit, got.stdout, got.stderr, tc.stdout)
			}
			var asked []string
			for _, request := range stand.sent {
				if request.route == "POST /api/v1/paths/query" {
					asked = append(asked, request.asked)
				}
			}
			if len(asked) != len(tc.asked) {
				t.Fatalf("asked %q, want %d requests", asked, len(tc.asked))
			}
			for i, want := range tc.asked {
				method, target, _ := strings.Cut(asked[i], " ")
				path, query, _ := strings.Cut(target, "?")
				params, err := url.ParseQuery(query)
				switch {
				case want == nil && asked[i] != "POST /api/v1/paths/query":
					t.Errorf("request %d = %q, want POST /api/v1/paths/query", i, asked[i])
				case want != nil && (method != "GET" || path != "/api/v1/paths" || err != nil || !reflect.DeepEqual(params, want)):
					t.Errorf("request %d = %q, want GET /api/v1/paths with %v", i, asked[i], want)
				}
			}
			if last := stand.sent[len(stand.sent)-1]; tc.name == "a page whose cursor makes the address too long is a POST" && !strings.Contains(last.body, `"cursor":"`+longCursor+`"`) {
				t.Errorf("the POST sent %.80s…, want the cursor of the page before", last.body)
			}
		})
	}
}
