// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/pathquery"
)

// TestQueryPathsFiltersByQuery matches the same paths in each read of
// the matching paths: a page, a page with effective tags, a value-sorted
// page, a summary, a group with and without group_unfiltered_keys, and
// the attribute key list. A missing key or a value of another type is no
// match.
func TestQueryPathsFiltersByQuery(t *testing.T) {
	record := newAttributeRecord(t)
	all := "runs,runs/a,runs/b,runs/c,runs/d,runs/e"
	for _, test := range []struct{ query, want string }{
		{`pipeline:rnaseq`, all},
		{`pipeline:other`, ""},
		{`pipeline:rna*`, all},
		{`-pipeline:*`, ""},
		{`-owner:*`, all},
		{`@task.realtime-s:>=3600`, "runs/a,runs/e"},
		{`@task.realtime-s:7200`, "runs/a"},
		{`@task.realtime-s:n/a`, "runs/c"},
		{`@task.status:OK,FAILED`, "runs/a,runs/b,runs/c"},
		{`-@task.status:*`, "runs,runs/d,runs/e"},
		{`-@task.status:OK`, "runs,runs/b,runs/d,runs/e"},
		{`(@task.status:FAILED OR @task.realtime-s:>7000)`, "runs/a,runs/b,runs/e"},
		{`path:*/a OR path:runs`, "runs,runs/a"},
		{`@task.cached:true`, "runs/a"},
		{`path:runs/*`, "runs/a,runs/b,runs/c,runs/d,runs/e"},
		{`rnaseq`, "runs"},
		{`pipeline:rnaseq -(@task.status:OK path:*/c)`, "runs,runs/a,runs/b,runs/d,runs/e"},
		{`@task.realtime-s:>=30 @task.realtime-s:<7200`, "runs/b"},
		{`@task.realtime-s:<o`, "runs/c"},
		{`@task.realtime-s:7200,n/a`, "runs/a,runs/c"},
		{`@task.realtime-s:"7200"`, ""},
		{`@task.cached:1`, ""},
		{`@task.status:OK @task.realtime-s:>=0`, "runs/a"},
		{`@task.status:*`, "runs/a,runs/b,runs/c"},
		{`-@task.realtime-s:*`, "runs,runs/d"},
		{`pipeline:rnaseq -@task.status:*`, "runs,runs/d,runs/e"},
		{`-owner:core`, all},
		{`owner:* -owner:core`, ""},
	} {
		count := int64(0)
		if test.want != "" {
			count = int64(len(strings.Split(test.want, ",")))
		}
		filter := `"under_path":"runs","query":` + strconv.Quote(test.query)
		for _, body := range []string{
			`{"filter":{` + filter + `}}`,
			`{"filter":{"under_path":"runs","query":` + strconv.Quote(pathquery.And(test.query, "pipeline:rnaseq")) + `}}`,
			`{"filter":{` + filter + `},"sort":"registered"}`,
			`{"filter":{` + filter + `},"sort":"@task.status"}`,
		} {
			result := record.query(t, body)
			listed := strings.Split(paths(result), ",")
			slices.Sort(listed)
			if got := strings.Join(listed, ","); got != test.want || result.Total != count {
				t.Errorf("%s = %s (%d); want %s", body, got, result.Total, test.want)
			}
		}

		body := `{"filter":{` + filter + `},"include":["summary"],"group_figures":"record"}`
		if summary := record.query(t, body); summary.Summary.PathCount != count {
			t.Errorf("%s: summary counts %d, want %d", body, summary.Summary.PathCount, count)
		}
		for _, unfiltered := range []bool{false, true} {
			body = `{"filter":{` + filter + `},"include":["groups"],"group_by":["pipeline"],"group_unfiltered_keys":` + strconv.FormatBool(unfiltered) + `,"group_figures":"record"}`
			group := record.query(t, body)
			counted := int64(0)
			for _, value := range group.Groups["pipeline"].Values {
				counted += value.PathCount
			}
			// group_unfiltered_keys leaves out each condition that reads
			// pipeline alone, so a query of those alone counts every path.
			want := count
			if unfiltered && !strings.Contains(test.query, " ") && strings.Contains(test.query, "pipeline:") {
				want = int64(len(strings.Split(all, ",")))
			}
			if counted != want {
				t.Errorf("%s: the group counts %d, want %d", body, counted, want)
			}
		}

		body = `{"filter":{` + filter + `},"include":["attribute_keys"]}`
		if keys := record.query(t, body); keys.Total != count {
			t.Errorf("%s: total %d, want %d", body, keys.Total, count)
		}
	}
}

// TestQueryPathsJoinsConditions holds every condition of a query
// together, those the server reads into one member as well: tag values
// each allows, and free text beside conditions.
func TestQueryPathsJoinsConditions(t *testing.T) {
	record := newAttributeRecord(t)
	for _, test := range []struct{ query, want string }{
		{"pipeline:rnaseq pipeline:other", ""},
		{"pipeline:rnaseq,other pipeline:rnaseq,x path:*/a", "runs/a"},
		{"runs/b @task.status:FAILED", "runs/b"},
		{"-owner:* -owner:* -team:* path:*/d", "runs/d"},
		{"direct:pipeline:rnaseq", "runs"},
		{"direct:pipeline:rnaseq direct:pipeline:other", ""},
		{"direct:pipeline:rnaseq,x direct:pipeline:rnaseq,y", "runs"},
	} {
		body := `{"filter":{"under_path":"runs","query":` + strconv.Quote(test.query) + `}}`
		if got := paths(record.query(t, body)); got != test.want {
			t.Errorf("%s = %s, want %s", body, got, test.want)
		}
	}
}

// TestQueryPathsRefusesAQuery names filter.query, and where there is one
// the part at fault, counted in characters, in details and the message.
func TestQueryPathsRefusesAQuery(t *testing.T) {
	record := newQueryRecord(t)
	refuse := func(query string, details map[string]any) {
		t.Helper()
		details["field"] = "filter.query"
		record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":`+strconv.Quote(query)+`}}`, apierr.CodeInvalidRequest, details)
	}
	refuse("a b OR c", map[string]any{"start": float64(4), "end": float64(6)})
	refuse("café a OR b", map[string]any{"start": float64(7), "end": float64(9)})
	refuse("a:😀 b OR c", map[string]any{"start": float64(6), "end": float64(8)})
	refuse("modified:<90d", map[string]any{"start": float64(10), "end": float64(13)})
	refuse("   ", map[string]any{"start": nil})
	refuse(strings.Repeat("x ", 33), map[string]any{})
	refuse(strings.Repeat("a", 4097), map[string]any{})

	var keys []string
	for index := range 33 {
		keys = append(keys, fmt.Sprintf("-k%d:x", index))
	}
	refuse(strings.Join(keys, " "), map[string]any{"start": nil})
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":""}}`, apierr.CodeInvalidRequest, nil)

	_, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":"café \"x"}}`)
	var envelope apiv1.Error
	if err := json.Unmarshal(answer, &envelope); err != nil || envelope.Error.Message != `filter.query: a quote is not closed (at character 6)` {
		t.Errorf("the message does not say where: %s", answer)
	}
}

// TestQueryPathsPagesAQuery pages with cursors, and refuses a cursor
// with another query.
func TestQueryPathsPagesAQuery(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"query":"@task.status:*"},"limit":2`
	first := record.query(t, base+`}`)
	if paths(first) != "runs/a,runs/b" || first.Total != 3 || first.NextCursor == nil {
		t.Fatalf("first page = %s of %d", paths(first), first.Total)
	}
	second := record.query(t, base+fmt.Sprintf(`,"cursor":%q}`, *first.NextCursor))
	if paths(second) != "runs/c" || second.NextCursor != nil {
		t.Errorf("second page = %s", paths(second))
	}

	other := fmt.Sprintf(`{"filter":{"query":"@task.cached:*"},"limit":2,"cursor":%q}`, *first.NextCursor)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", other, apierr.CodeInvalidCursor, nil)
}

// TestQueryPathsCursorNamesTheRequest continues a request written with a
// default spelled out or its keys in another order, and refuses a cursor
// with a request that asks for another answer.
func TestQueryPathsCursorNamesTheRequest(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"under_path":"runs"},"limit":2,"include":["items","summary"],"group_attributes":["task.status","task.realtime-s"]`
	first := record.query(t, base+`}`)
	if first.NextCursor == nil {
		t.Fatalf("first page = %s of %d", paths(first), first.Total)
	}
	cursor := fmt.Sprintf(`,"cursor":%q}`, *first.NextCursor)

	for _, same := range []string{
		`{"filter":{"under_path":"runs","strictly_under":false},"limit":2,"include":["items","summary"],"group_attributes":["task.status","task.realtime-s"]`,
		`{"filter":{"under_path":"runs"},"limit":2,"include":["summary","items"],"group_attributes":["task.realtime-s","task.status"]`,
	} {
		if page := record.query(t, same+cursor); paths(page) != "runs/b,runs/c" {
			t.Errorf("%s: page = %s", same, paths(page))
		}
	}
	for _, other := range []string{
		`{"filter":{"under_path":"runs"},"limit":2,"include":["items"]`,
		`{"filter":{"under_path":"runs"},"limit":2,"include":["items","summary","attribute_keys"],"group_attributes":["task.status","task.realtime-s"]`,
		base + `,"item_attributes":["task.status"]`,
		base + `,"item_attributes":[]`,
	} {
		record.refused(t, http.MethodPost, "/api/v1/paths/query", other+cursor, apierr.CodeInvalidCursor, nil)
	}
}

// TestQueryPathsRefusesRemovedMembers refuses a filter's attributes and
// expression members as unknown members: filter.query carries a condition.
func TestQueryPathsRefusesRemovedMembers(t *testing.T) {
	record := newAttributeRecord(t)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"attributes":[{"key":"task.status","present":true}]}}`, apierr.CodeInvalidRequest, nil)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"expression":"true"}}`, apierr.CodeInvalidRequest, nil)
}

// TestQueryPathsPagesReadOneNow continues a query that reads now with the
// first page's now: a path registered after it is not on a later page.
func TestQueryPathsPagesReadOneNow(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"under_path":"runs","query":"registered:<now"},"limit":2`
	page := record.query(t, base+`}`)
	got := []string{paths(page)}
	record.register(t, "work", "runs/f", `,"refresh":false`)
	for page.NextCursor != nil {
		page = record.query(t, base+fmt.Sprintf(`,"cursor":%q}`, *page.NextCursor))
		got = append(got, paths(page))
	}
	if joined := strings.Join(got, ","); joined != "runs,runs/a,runs/b,runs/c,runs/d,runs/e" {
		t.Errorf("pages = %s", joined)
	}
	if total := record.query(t, base+`}`).Total; total != 7 {
		t.Errorf("a new request counts %d paths, want 7", total)
	}
}

// TestFreeTextWithNULMatchesNothing reads a word that holds U+0000,
// which nothing the record holds can contain, as matching no path, alone
// and beside a condition the query lowers to members.
func TestFreeTextWithNULMatchesNothing(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "p/a", `,"refresh":false`)
	for _, query := range []string{`\"p/a\u0000zzzz\"`, `\"p/a\u0000zzzz\" -owner:*`} {
		if got := record.query(t, `{"filter":{"query":"`+query+`"}}`); got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("%s = %d paths, want none", query, got.Total)
		}
	}
}
