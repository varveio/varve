// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// TestPathCursorStaysWithItsRequest refuses a path cursor sent back with
// any member of the request changed, the page size and groups included,
// and takes it back with the grouping keys in another order.
func TestPathCursorStaysWithItsRequest(t *testing.T) {
	record := newQueryRecord(t)
	for _, path := range []string{"atlas", "atlas/runs", "notes"} {
		record.register(t, "work", path, `,"tags":{"retention":"keep"},"refresh":false`)
	}
	members := `"include":["items","groups"],"group_by":["retention","stage"],"group_sort":"paths","group_limit":5,"limit":1`
	first := record.query(t, `{`+members+`}`)
	if first.NextCursor == nil {
		t.Fatal("the first page has no cursor")
	}
	cursor := `,"cursor":"` + *first.NextCursor + `"`

	again := record.query(t, `{`+members+cursor+`}`)
	if len(again.Items) != 1 || again.Items[0].Path == first.Items[0].Path {
		t.Fatalf("the same request with the cursor = %s", paths(again))
	}
	reordered := record.query(t, `{`+strings.Replace(members, `["retention","stage"]`, `["stage","retention"]`, 1)+cursor+`}`)
	if paths(reordered) != paths(again) {
		t.Fatalf("the grouping keys reordered = %s, want %s", paths(reordered), paths(again))
	}

	for name, filter := range map[string]string{
		"empty_filter":  `{}`,
		"include_varve": `{"include_varve":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			page := record.query(t, `{`+members+`,"filter":`+filter+cursor+`}`)
			if paths(page) != paths(again) {
				t.Fatalf("page with explicit default = %s, want %s", paths(page), paths(again))
			}
		})
	}

	for name, changed := range map[string]string{
		"limit":       strings.Replace(members, `"limit":1`, `"limit":2`, 1),
		"include":     strings.Replace(members, `["items","groups"]`, `["groups"]`, 1),
		"group_by":    strings.Replace(members, `["retention","stage"]`, `["retention"]`, 1),
		"group_sort":  strings.Replace(members, `"paths"`, `"files"`, 1),
		"group_limit": strings.Replace(members, `"group_limit":5`, `"group_limit":6`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+changed+cursor+`}`, apierr.CodeInvalidCursor, nil)
		})
	}
}

// TestTagListCursorStaysWithItsLimit refuses a tag key or value cursor sent
// back with another page size.
func TestTagListCursorStaysWithItsLimit(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"retention":"keep","owner":"dana"},"refresh":false`)
	record.register(t, "work", "notes", `,"tags":{"retention":"scratch"},"refresh":false`)

	for _, target := range []string{"/api/v1/tag-keys", "/api/v1/tag-keys/retention/values"} {
		t.Run(target, func(t *testing.T) {
			status, body := record.call(t, http.MethodGet, target+"?limit=1", "")
			var page struct {
				NextCursor *string `json:"next_cursor"`
			}
			if status != http.StatusOK || json.Unmarshal(body, &page) != nil || page.NextCursor == nil {
				t.Fatalf("first page = %d %s", status, body)
			}
			if status, body := record.call(t, http.MethodGet, target+"?limit=1&cursor="+*page.NextCursor, ""); status != http.StatusOK {
				t.Fatalf("the same request with the cursor = %d %s", status, body)
			}
			record.refused(t, http.MethodGet, target+"?limit=2&cursor="+*page.NextCursor, "", apierr.CodeInvalidCursor, nil)
		})
	}
}

// reissue decodes a cursor, lets change edit its members, and encodes it
// with the members it kept in their issued order and any added after, so
// the result differs from the encoder's spelling only by the change.
func reissue(t *testing.T, cursor string, change func(map[string]any)) string {
	t.Helper()
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]any{}
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatal(err)
	}
	order := memberOrder(t, data)

	change(members)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if !slices.Contains(order, name) {
			order = append(order, name)
		}
	}

	var out bytes.Buffer
	out.WriteByte('{')
	for _, name := range order {
		value, kept := members[name]
		if !kept {
			continue
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		pair, err := json.Marshal(map[string]any{name: value})
		if err != nil {
			t.Fatal(err)
		}
		out.Write(pair[1 : len(pair)-1])
	}
	out.WriteByte('}')

	return base64.RawURLEncoding.EncodeToString(out.Bytes())
}

// memberOrder is the names of a JSON object's members in the order given.
func memberOrder(t *testing.T, data []byte) []string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		t.Fatal(err)
	}
	var order []string
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		order = append(order, name.(string))
	}

	return order
}

// TestCursorKeepsItsSortValue refuses a cursor that lost its value of the
// sort, a number or a time, and takes back one whose value is null, which
// continues among the paths without one.
func TestCursorKeepsItsSortValue(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", ``)
	record.register(t, "work", "atlas/README.md", ``)
	record.register(t, "work", "atlas/runs/42", ``)
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)
	scope := fmt.Sprintf(`"filter":{"storage_ids":[%q],"under_path":"atlas"},"direction":"desc"`, record.id.String())

	for _, test := range []struct{ sort, member string }{
		{"file_size", "n"},
		{"refreshed", "t"},
	} {
		t.Run(test.sort, func(t *testing.T) {
			body := `{` + scope + `,"sort":"` + test.sort + `","limit":1`
			first := record.query(t, body+`}`)
			if first.NextCursor == nil {
				t.Fatal("the first page has no cursor")
			}
			if same := reissue(t, *first.NextCursor, func(map[string]any) {}); same != *first.NextCursor {
				t.Fatalf("reissue respelled %s as %s", *first.NextCursor, same)
			}
			lost := reissue(t, *first.NextCursor, func(members map[string]any) {
				if members[test.member] == nil {
					t.Fatalf("cursor has no value in %q: %v", test.member, members)
				}
				delete(members, test.member)
			})
			record.refused(t, http.MethodPost, "/api/v1/paths/query", body+`,"cursor":"`+lost+`"}`, apierr.CodeInvalidCursor, nil)
		})
	}

	body := `{` + scope + `,"sort":"file_size","limit":4`
	measured := record.query(t, body+`}`)
	if paths(measured) != "atlas,atlas/README.md,atlas/runs/42,atlas/drafts" || measured.NextCursor == nil {
		t.Fatalf("a page ending at the first null = %s", paths(measured))
	}
	tail := record.query(t, body+`,"cursor":"`+*measured.NextCursor+`"}`)
	if paths(tail) != "atlas/runs" || tail.NextCursor != nil {
		t.Fatalf("after a null value = %s", paths(tail))
	}
}

// TestCursorIsReadOnlyAsIssued refuses a cursor with a member left out or
// added, or longer than the encoder can emit, and takes back one issued
// for a long path or tag value.
func TestCursorIsReadOnlyAsIssued(t *testing.T) {
	record := newQueryRecord(t)
	long := strings.Repeat("<deep & \"quoted\"> ", 64)
	value := strings.Repeat("v<&>", 4096)
	record.register(t, "work", "atlas", `,"refresh":false`)
	record.register(t, "work", "atlas/"+long, `,"tags":{"note":"`+value+`"},"refresh":false`)
	record.register(t, "work", "atlas/zz", `,"refresh":false`)
	record.register(t, "work", "notes", `,"tags":{"note":"`+value+`z"},"refresh":false`)
	scope := `"filter":{"storage_ids":["` + record.id.String() + `"],"under_path":"atlas"},"limit":1`

	first := record.query(t, `{`+scope+`}`)
	if paths(first) != "atlas" {
		t.Fatalf("first page = %s", paths(first))
	}
	second := record.query(t, `{`+scope+`,"cursor":"`+*first.NextCursor+`"}`)
	if paths(second) != "atlas/"+long || second.NextCursor == nil {
		t.Fatalf("second page = %s", paths(second))
	}
	third := record.query(t, `{`+scope+`,"cursor":"`+*second.NextCursor+`"}`)
	if paths(third) != "atlas/zz" || third.NextCursor != nil {
		t.Fatalf("after the long path = %s", paths(third))
	}
	all := `"filter":{"storage_ids":["` + record.id.String() + `"]},"limit":2`
	ending := record.query(t, `{`+all+`}`)
	if paths(ending) != ",atlas" || ending.NextCursor == nil {
		t.Fatalf("a page ending at atlas = %s", paths(ending))
	}
	status, body := record.call(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1", "")
	var values apiv1.TagValuePage
	if status != http.StatusOK || json.Unmarshal(body, &values) != nil || values.NextCursor == nil {
		t.Fatalf("first page of values = %d %.200s", status, body)
	}
	status, body = record.call(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+*values.NextCursor, "")
	if status != http.StatusOK || !strings.Contains(string(body), `z"}],"key":"note","next_cursor":null`) {
		t.Fatalf("after a long value = %d %.200s", status, body)
	}

	for name, cursor := range map[string]string{
		"no path":        reissue(t, *ending.NextCursor, func(members map[string]any) { delete(members, "p") }),
		"no storage":     reissue(t, *ending.NextCursor, func(members map[string]any) { delete(members, "s") }),
		"unknown member": reissue(t, *ending.NextCursor, func(members map[string]any) { members["x"] = "y" }),
		"now no instant": reissue(t, *ending.NextCursor, func(members map[string]any) { members["now"] = "yesterday" }),
		"now added":      reissue(t, *ending.NextCursor, func(members map[string]any) { members["now"] = "2026-12-08T00:00:00.000000000Z" }),
	} {
		t.Run(name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+all+`,"cursor":"`+cursor+`"}`, apierr.CodeInvalidCursor, nil)
		})
	}
	reading := `"filter":{"storage_ids":["` + record.id.String() + `"],"query":"registered:<=now"},"limit":2`
	timed := record.query(t, `{`+reading+`}`)
	if timed.NextCursor == nil {
		t.Fatalf("a page of a query that reads now = %s", paths(timed))
	}
	record.query(t, `{`+reading+`,"cursor":"`+*timed.NextCursor+`"}`)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+reading+`,"cursor":"`+reissue(t, *timed.NextCursor, func(members map[string]any) { delete(members, "now") })+`"}`, apierr.CodeInvalidCursor, nil)

	unknown := reissue(t, *values.NextCursor, func(members map[string]any) { members["x"] = "y" })
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+unknown, "", apierr.CodeInvalidCursor, nil)

	// A path cursor this long cannot fit in a request body; a tag-list one
	// travels in the query string. This one is spelled as the encoder
	// would and carries the request's fingerprint, so only its length
	// refuses it.
	if same := reissue(t, *values.NextCursor, func(map[string]any) {}); same != *values.NextCursor {
		t.Fatalf("reissue respelled %s as %s", *values.NextCursor, same)
	}
	oversized := reissue(t, *values.NextCursor, func(members map[string]any) {
		members["a"] = strings.Repeat("v", 6*maxBodyBytes+cursorMembersLength)
	})
	if len(oversized) <= maxCursorLength {
		t.Fatalf("an oversized cursor is %d long, the most is %d", len(oversized), maxCursorLength)
	}
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+oversized, "", apierr.CodeInvalidCursor, nil)
}
