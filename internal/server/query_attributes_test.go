// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// newAttributeRecord registers, in path order, five paths whose attribute keys
// hold numbers, strings, a boolean or nothing, under a tagged parent.
func newAttributeRecord(t *testing.T) queryRecord {
	t.Helper()
	record := newQueryRecord(t)
	record.register(t, "work", "runs", `,"tags":{"pipeline":"rnaseq"},"refresh":false`)
	for _, path := range []struct{ name, attributes string }{
		{"runs/a", `{"task.realtime-s":7200,"task.status":"OK","task.cached":true}`},
		{"runs/b", `{"task.realtime-s":30,"task.status":"FAILED"}`},
		{"runs/c", `{"task.realtime-s":"n/a","task.status":"OK"}`},
		{"runs/d", `{}`},
		{"runs/e", `{"task.realtime-s":7200.5}`},
	} {
		record.register(t, "work", path.name, `,"attributes":`+path.attributes+`,"refresh":false`)
	}
	return record
}

// TestQueryPathsSortsByAttribute puts numbers before strings, a path
// without the key last in either direction, and pages through equal and
// missing values with cursors.
func TestQueryPathsSortsByAttribute(t *testing.T) {
	record := newAttributeRecord(t)
	for _, test := range []struct{ key, direction, want string }{
		{"task.realtime-s", "asc", "runs/b,runs/a,runs/e,runs/c,runs,runs/d"},
		{"task.realtime-s", "desc", "runs/c,runs/e,runs/a,runs/b,runs,runs/d"},
		{"task.status", "asc", "runs/b,runs/a,runs/c,runs,runs/d,runs/e"},
		{"task.status", "desc", "runs/a,runs/c,runs/b,runs,runs/d,runs/e"},
		{"task.cached", "desc", "runs/a,runs,runs/b,runs/c,runs/d,runs/e"},
	} {
		base := fmt.Sprintf(`{"filter":{"under_path":"runs"},"sort":"@%s","direction":%q`, test.key, test.direction)
		if whole := record.query(t, base+`}`); paths(whole) != test.want || whole.Total != 6 {
			t.Errorf("%s %s = %s, want %s", test.key, test.direction, paths(whole), test.want)
		}

		got := []string{}
		body := base + `,"limit":2}`
		for range 3 {
			page := record.query(t, body)
			got = append(got, paths(page))
			if page.NextCursor == nil {
				break
			}
			body = base + fmt.Sprintf(`,"limit":2,"cursor":%q}`, *page.NextCursor)
		}
		if joined := fmt.Sprint(got); joined != fmt.Sprint(splitPairs(test.want)) {
			t.Errorf("%s %s by pages = %s, want %s", test.key, test.direction, joined, test.want)
		}
	}

	first := record.query(t, `{"sort":"@task.status","limit":1}`)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"sort":"@task.cached","limit":1,"cursor":"`+*first.NextCursor+`"}`, apierr.CodeInvalidCursor, nil)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"sort":"path","sort_attribute":"task.status"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort_attribute"})
}

// splitPairs cuts a list of paths into pages of two.
func splitPairs(list string) []string {
	parts := strings.Split(list, ",")
	pages := []string{}
	for start := 0; start < len(parts); start += 2 {
		pages = append(pages, strings.Join(parts[start:min(start+2, len(parts))], ","))
	}
	return pages
}

// TestValueSortMatchesEffectiveTags pages through the paths of an
// effective tag in a value sort, where a child overrides the tag it
// inherits and its own child inherits the override, with the set, order
// and total of each page as the whole answer has them.
func TestValueSortMatchesEffectiveTags(t *testing.T) {
	record := newQueryRecord(t)
	for _, path := range []struct{ name, members string }{
		{"t", `"tags":{"team":"x"}`},
		{"t/a", `"attributes":{"n":3}`},
		{"t/b", `"tags":{"team":"y"},"attributes":{"n":1}`},
		{"t/b/c", `"attributes":{"n":2}`},
		{"t/d", `"attributes":{"n":5}`},
		{"t/e", `"attributes":{}`},
		{"u", `"attributes":{"n":4}`},
	} {
		record.register(t, "work", path.name, `,`+path.members+`,"refresh":false`)
	}

	for _, test := range []struct{ team, order, want string }{
		{"x", `"sort":"@n","direction":"desc"`, "t/d,t/a,t,t/e"},
		{"x", `"sort":"@n"`, "t/a,t/d,t,t/e"},
		{"x", `"sort":"registered","direction":"desc"`, "t/e,t/d,t/a,t"},
		{"y", `"sort":"@n","direction":"desc"`, "t/b/c,t/b"},
		{"y", `"sort":"registered"`, "t/b,t/b/c"},
	} {
		base := fmt.Sprintf(`{"filter":{"query":"team:%s"},%s`, test.team, test.order)
		if whole := record.query(t, base+`}`); paths(whole) != test.want || whole.Total != int64(len(whole.Items)) {
			t.Errorf("team %s, %s = %s, total %d; want %s", test.team, test.order, paths(whole), whole.Total, test.want)
		}

		got := []string{}
		body := base + `,"limit":1}`
		for len(got) < 10 {
			page := record.query(t, body)
			got = append(got, paths(page))
			if page.Total != int64(len(strings.Split(test.want, ","))) {
				t.Errorf("team %s, %s: a page has total %d", test.team, test.order, page.Total)
			}
			if page.NextCursor == nil {
				break
			}
			body = base + fmt.Sprintf(`,"limit":1,"cursor":%q}`, *page.NextCursor)
		}
		if joined := strings.Join(got, ","); joined != test.want {
			t.Errorf("team %s, %s by pages = %s, want %s", test.team, test.order, joined, test.want)
		}
	}
}

// TestQueryPathsProjectsAttributes returns only the keys asked for, none
// for an empty list, and every one without the member.
func TestQueryPathsProjectsAttributes(t *testing.T) {
	record := newAttributeRecord(t)
	for _, test := range []struct{ keys, want string }{
		{`,"item_attributes":["task.status","task.cached"]`, "map[task.cached:true task.status:OK]"},
		{`,"item_attributes":[]`, "map[]"},
		{``, "map[task.cached:true task.realtime-s:7200 task.status:OK]"},
	} {
		result := record.query(t, `{"filter":{"under_path":"runs/a"}`+test.keys+`}`)
		if len(result.Items) != 1 || fmt.Sprint(result.Items[0].Attributes) != test.want {
			t.Errorf("attributes%s = %+v, want %s", test.keys, result.Items, test.want)
		}
	}
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"item_attributes":["task.status","task.status"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "item_attributes"})
}

// TestQueryPathsListsAttributeKeys lists the keys of the matching paths
// alone, with the types of their values, and counts those paths.
func TestQueryPathsListsAttributeKeys(t *testing.T) {
	record := newAttributeRecord(t)
	keys := func(result apiv1.PathQueryResult) string {
		listed := []string{}
		for _, key := range *result.AttributeKeys {
			bounds := "-"
			if key.Min != nil {
				bounds = fmt.Sprintf("%v..%v", *key.Min, *key.Max)
			}
			listed = append(listed, fmt.Sprintf("%s:%d/%d/%d:%s", key.Key, key.PathCount, key.NumberCount, key.StringCount, bounds))
		}
		return strings.Join(listed, " ")
	}

	all := record.query(t, `{"filter":{"under_path":"runs","query":"pipeline:rnaseq"},"include":["attribute_keys"]}`)
	if got := keys(all); got != "task.cached:1/0/0:- task.realtime-s:4/3/1:30..7200.5 task.status:3/0/3:-" || all.Total != 6 || len(all.Items) != 0 {
		t.Errorf("keys = %s, total %d", got, all.Total)
	}
	ok := record.query(t, `{"filter":{"query":"@task.status:OK"},"include":["items","attribute_keys"]}`)
	if got := keys(ok); got != "task.cached:1/0/0:- task.realtime-s:2/1/1:7200..7200 task.status:2/0/2:-" || ok.Total != 2 {
		t.Errorf("keys of the OK paths = %s, total %d", got, ok.Total)
	}
	// The keys come from every matching path, whichever read collects them:
	// a page of one, the summary, the groups or a value-sorted page.
	for _, body := range []string{
		`{"filter":{"under_path":"runs","query":"pipeline:rnaseq"},"include":["items","attribute_keys"],"limit":1}`,
		`{"filter":{"under_path":"runs","query":"pipeline:rnaseq"},"include":["items","summary","attribute_keys"],"limit":1}`,
		`{"filter":{"under_path":"runs","query":"pipeline:rnaseq"},"include":["groups","attribute_keys"],"group_by":["pipeline"]}`,
		`{"filter":{"under_path":"runs"},"include":["items","attribute_keys"],"limit":1,"sort":"@task.status"}`,
	} {
		if got := keys(record.query(t, body)); got != "task.cached:1/0/0:- task.realtime-s:4/3/1:30..7200.5 task.status:3/0/3:-" {
			t.Errorf("%s: keys = %s", body, got)
		}
	}
	unfiltered := record.query(t, `{"filter":{"query":"pipeline:none"},"include":["groups","attribute_keys"],"group_by":["pipeline"],"group_unfiltered_keys":true}`)
	if got := keys(unfiltered); got != "" {
		t.Errorf("keys of a group's members that fail its own condition = %s", got)
	}
	if none := record.query(t, `{"filter":{"under_path":"none"},"include":["attribute_keys"]}`); none.AttributeKeys == nil || len(*none.AttributeKeys) != 0 || none.Total != 0 {
		t.Errorf("keys of no path = %+v", none)
	}
}

// TestGroupColumnsGroupEachValueAgain groups the paths of each pipeline by
// their kind, with the attribute figures of each cell, and leaves the
// group of kind itself, and a query without group_columns, without them.
func TestGroupColumnsGroupEachValueAgain(t *testing.T) {
	record := newQueryRecord(t)
	for path, members := range map[string]string{
		"p1":   `"tags":{"pipeline":"a"}`,
		"p1/x": `"tags":{"kind":"task"},"attributes":{"cpu.hours":2}`,
		"p1/y": `"tags":{"kind":"output"},"attributes":{"cpu.hours":"n/a"}`,
		"p1/w": `"tags":{"kind":"task"},"attributes":{"cpu.hours":3}`,
		"p2":   `"tags":{"pipeline":"b"}`,
		"p2/z": `"tags":{"kind":"task"},"attributes":{"cpu.hours":5}`,
	} {
		record.register(t, "work", path, `,`+members+`,"refresh":false`)
	}
	cells := func(group apiv1.PathGroup) string {
		listed := []string{}
		for _, row := range group.Values {
			if row.Columns == nil {
				listed = append(listed, fmt.Sprintf("%s:-", text(row.Value)))
				continue
			}
			for _, cell := range row.Columns.Values {
				hours := (*cell.Attributes)["cpu.hours"]
				listed = append(listed, fmt.Sprintf("%s/%s:%d/%d/%d", text(row.Value), text(cell.Value), cell.PathCount, hours.Count, hours.OtherCount))
			}
		}
		return strings.Join(listed, " ")
	}

	for _, keys := range []string{`["pipeline","kind"]`, `["pipeline"]`} {
		result := record.query(t, `{"filter":{"query":"pipeline:a,b"},"include":["groups"],"group_by":`+keys+`,"group_columns":"kind","group_attributes":["cpu.hours"],"group_sort":"paths"}`)
		if got := cells(result.Groups["pipeline"]); got != "a/task:2/2/0 a/output:1/0/1 a/<nil>:1/0/0 b/task:1/1/0 b/<nil>:1/0/0" {
			t.Errorf("%s: pipeline by kind = %s", keys, got)
		}
		if kind, grouped := result.Groups["kind"]; grouped != (keys != `["pipeline"]`) || (grouped && cells(kind) != "task:- <nil>:- output:-") {
			t.Errorf("%s: kind = %s", keys, cells(kind))
		}
	}
	if plain := record.query(t, `{"include":["groups"],"group_by":["pipeline"]}`); plain.Groups["pipeline"].Values[0].Columns != nil {
		t.Errorf("a group without group_columns has columns")
	}
	for _, keys := range []string{``, `,"include":["groups"],"group_by":["kind"]`, `,"include":["groups"],"group_by":["pipeline","team"]`, `,"include":["groups"],"group_by":["pipeline","team","kind"]`} {
		record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"group_columns":"kind"`+keys+`}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_columns"})
	}
}

// TestGroupColumnsAreLimited returns at most group_limit, and never more
// than 50, values of each value's columns, and counts them all; the
// totals of the columns follow group_limit alone.
func TestGroupColumnsAreLimited(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "p", `,"tags":{"pipeline":"a"},"refresh":false`)
	for index := range 52 {
		record.register(t, "work", fmt.Sprintf("p/%02d", index), fmt.Sprintf(`,"tags":{"kind":"k%02d"},"refresh":false`, index))
	}

	for _, test := range []struct {
		limit         string
		cells, totals int
	}{{`,"group_limit":3`, 3, 3}, {``, 50, 53}} {
		result := record.query(t, `{"filter":{"query":"pipeline:a"},"include":["groups"],"group_by":["pipeline","kind"],"group_columns":"kind"`+test.limit+`}`)
		rows, totals := result.Groups["pipeline"], result.Groups["kind"]
		cells := rows.Values[0].Columns
		if len(rows.Values) != 1 || len(cells.Values) != test.cells || cells.TotalValues != 53 || len(totals.Values) != test.totals || totals.TotalValues != 53 {
			t.Errorf("group_limit%s: %d rows, %d of %d cells, %d of %d totals", test.limit, len(rows.Values), len(cells.Values), cells.TotalValues, len(totals.Values), totals.TotalValues)
		}
	}
}

// TestQuerySummaryCountsEveryMatchingPath adds up the matching paths
// without group_by, leaves out those a group alone counts under
// group_unfiltered_keys, and has no figures when no path matches.
func TestQuerySummaryCountsEveryMatchingPath(t *testing.T) {
	record := newAttributeRecord(t)
	summary := func(body string) (int64, string) {
		t.Helper()
		result := record.query(t, body)
		if result.Summary == nil || result.Summary.Basis != apiv1.PathSummaryBasisSubtree || int64(len(result.Summary.Storages)) != min(result.Total, 1) {
			t.Fatalf("%s: summary = %+v", body, result.Summary)
		}
		hours := (*result.Summary.Attributes)["task.realtime-s"]
		return result.Total, fmt.Sprintf("%d %d/%d", result.Summary.PathCount, hours.Count, hours.OtherCount)
	}

	for body, want := range map[string]string{
		`{"include":["summary"],"group_attributes":["task.realtime-s","task.status"],"group_figures":"record"}`:                                                           "7 3/1",
		`{"include":["summary","groups"],"filter":{"query":"pipeline:none"},"group_by":["pipeline"],"group_unfiltered_keys":true,"group_attributes":["task.realtime-s"]}`: "0 0/0",
		`{"include":["summary"],"filter":{"query":"@task.status:OK"},"group_attributes":["task.realtime-s"]}`:                                                             "2 1/1",
	} {
		if total, got := summary(body); got != want || fmt.Sprint(total) != want[:1] {
			t.Errorf("%s: summary %s of %d, want %s", body, got, total, want)
		}
	}
	for _, member := range []string{"group_attributes", "group_figures"} {
		value := map[string]string{"group_attributes": `["task.status"]`, "group_figures": `"record"`}[member]
		record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"`+member+`":`+value+`}`, apierr.CodeInvalidRequest, map[string]any{"field": member})
	}
}

// TestQueryStrictlyUnderLeavesOutTheLocation matches the paths under
// under_path and never the path itself, in the plain, value-sorted and
// summary reads alike, and refuses strictly_under without under_path.
func TestQueryStrictlyUnderLeavesOutTheLocation(t *testing.T) {
	record := newAttributeRecord(t)
	for _, body := range []string{
		`{"filter":{"under_path":"runs","strictly_under":true}}`,
		`{"filter":{"under_path":"runs","strictly_under":true},"sort":"@task.status"}`,
		`{"filter":{"under_path":"runs","strictly_under":true,"query":"pipeline:rnaseq"}}`,
	} {
		result := record.query(t, body)
		if got := strings.Split(paths(result), ","); len(got) != 5 || slices.Contains(got, "runs") || result.Total != 5 {
			t.Errorf("%s = %v, total %d", body, got, result.Total)
		}
	}
	if result := record.query(t, `{"filter":{"under_path":"runs","strictly_under":false}}`); result.Total != 6 {
		t.Errorf("strictly_under false matched %d paths, want 6", result.Total)
	}
	summary := record.query(t, `{"filter":{"under_path":"runs","strictly_under":true},"include":["summary"],"group_figures":"record"}`)
	if summary.Summary == nil || summary.Summary.PathCount != 5 {
		t.Errorf("summary = %+v", summary.Summary)
	}
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"strictly_under":true}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.strictly_under"})
}

// TestQueryStrictlyUnderABucketPrefix leaves out a Bucket's location whether
// under_path names it with its trailing / or without, as under_path itself
// names runs/ by runs, and leaves out only the root under "".
func TestQueryStrictlyUnderABucketPrefix(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	for _, key := range []string{"runs", "runs/", "runs/42", "runs/a/", "runs/a/b", "rx"} {
		record.register(t, "archive", key, ``)
	}
	scope := fmt.Sprintf(`"storage_ids":[%q]`, bucket.String())

	for ancestor, want := range map[string]string{
		"runs":  "runs/42,runs/a/,runs/a/b",
		"runs/": "runs/42,runs/a/,runs/a/b",
		"":      "runs,runs/,runs/42,runs/a/,runs/a/b,rx",
	} {
		for _, extra := range []string{``, `,"sort":"@task.status"`, `,"include":["summary"],"group_figures":"record"`} {
			got := record.query(t, `{"filter":{`+scope+`,"under_path":"`+ancestor+`","strictly_under":true}`+extra+`}`)
			count := int64(len(strings.Split(want, ",")))
			if got.Summary != nil {
				if got.Summary.PathCount != count {
					t.Errorf("ancestor %q summary = %d paths, want %d", ancestor, got.Summary.PathCount, count)
				}
			} else if paths(got) != want || got.Total != count {
				t.Errorf("ancestor %q%s = %s (total %d), want %s", ancestor, extra, paths(got), got.Total, want)
			}
		}
	}
	// The form across every storage takes the path without its slash.
	if got := record.query(t, `{"filter":{"under_path":"runs","strictly_under":true}}`); paths(got) != "runs/42,runs/a/,runs/a/b" {
		t.Errorf("across storage = %s", paths(got))
	}
}

// text is a group value as text, <nil> for the null value.
func text(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}
