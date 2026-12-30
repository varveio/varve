// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryPathsReturnsSamePathAsListPaths(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"description":"Atlas","tags":{"project":"atlas"},"attributes":{"retention.days":30}`)

	readItem := func(method, target, body string) map[string]any {
		t.Helper()
		status, answer := record.call(t, method, target, body)
		var result struct {
			Items []map[string]any `json:"items"`
		}
		if status != http.StatusOK || json.Unmarshal(answer, &result) != nil || len(result.Items) != 1 {
			t.Fatalf("%s %s returned %d %s, want one path", method, target, status, answer)
		}
		return result.Items[0]
	}

	listed := readItem(http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas", "")
	queried := readItem(http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":"direct:project:atlas"}}`)
	delete(queried, "match")
	delete(queried, "storage_slug")

	if !reflect.DeepEqual(queried, listed) {
		t.Fatalf("queryPaths item = %v, want listPaths item %v", queried, listed)
	}
}

// TestQueryPathsFiltersAndPages reads tags that apply and tags set, keeps
// under_path to whole components, and pages with a cursor that only the
// request that issued it accepts.
func TestQueryPathsFiltersAndPages(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas"}`)
	record.register(t, "work", "atlas/runs", `,"tags":{"stage":"raw"},"refresh":false`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false`)
	record.register(t, "work", "atlas-old", `,"tags":{"project":"atlas"},"refresh":false`)
	scope := fmt.Sprintf(`"storage_ids":[%q]`, record.id.String())

	inherited := record.query(t, `{"filter":{"query":"project:atlas"}}`)
	if paths(inherited) != "atlas,atlas-old,atlas/runs,atlas/runs/42" || inherited.Total != 4 || inherited.NextCursor != nil {
		t.Fatalf("effective tags = %s, total %d", paths(inherited), inherited.Total)
	}
	if tag := inherited.Items[2].EffectiveTags["project"]; !tag.Inherited || *tag.InheritedFrom != "atlas" || len(inherited.Items[2].Tags) != 1 {
		t.Fatalf("atlas/runs tags = %+v %+v", inherited.Items[2].Tags, inherited.Items[2].EffectiveTags)
	}
	if inherited.Items[0].Match != nil || len(inherited.Groups) != 0 {
		t.Fatalf("a query without terms or groups = %+v", inherited)
	}

	direct := record.query(t, `{"filter":{"query":"direct:project:atlas"}}`)
	if paths(direct) != "atlas,atlas-old" {
		t.Fatalf("direct tags = %s", paths(direct))
	}
	under := record.query(t, `{"filter":{`+scope+`,"under_path":"atlas"}}`)
	if paths(under) != "atlas,atlas/runs,atlas/runs/42" {
		t.Fatalf("under atlas = %s", paths(under))
	}
	missing := record.query(t, `{"filter":{`+scope+`,"query":"-project:*"}}`)
	if paths(missing) != "" {
		t.Fatalf("missing project = %s", paths(missing))
	}
	never := record.query(t, `{"filter":{`+scope+`,"under_path":"atlas","query":"refresh:never"},"direction":"desc"}`)
	if paths(never) != "atlas/runs/42,atlas/runs" {
		t.Fatalf("never refreshed, descending = %s", paths(never))
	}

	body := `{"filter":{"query":"project:atlas"},"limit":3}`
	first := record.query(t, body)
	if paths(first) != "atlas,atlas-old,atlas/runs" || first.Total != 4 || first.NextCursor == nil {
		t.Fatalf("first page = %s, total %d", paths(first), first.Total)
	}
	cursor := *first.NextCursor
	second := record.query(t, `{"filter":{"query":"project:atlas"},"limit":3,"cursor":"`+cursor+`"}`)
	if paths(second) != "atlas/runs/42" || second.Total != 4 || second.NextCursor != nil {
		t.Fatalf("second page = %s, total %d", paths(second), second.Total)
	}
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":"direct:project:atlas"},"limit":3,"cursor":"`+cursor+`"}`, apierr.CodeInvalidCursor, nil)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"sort":"file_size","filter":{"query":"project:atlas"},"limit":3,"cursor":"`+cursor+`"}`, apierr.CodeInvalidCursor, nil)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"cursor":"not a cursor"}`, apierr.CodeInvalidCursor, nil)
}

// TestQueryPathsEmptyRangeAsksForTheValue matches, for a range given with
// both ends open, only the paths that have the value.
func TestQueryPathsEmptyRangeAsksForTheValue(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", ``)
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)
	scope := fmt.Sprintf(`"storage_ids":[%q],"under_path":"atlas"`, record.id.String())

	if all := record.query(t, `{"filter":{`+scope+`}}`); paths(all) != "atlas,atlas/drafts" {
		t.Fatalf("no range = %s", paths(all))
	}
	for _, field := range []string{"refreshed", "modified", "file_size"} {
		got := record.query(t, `{"filter":{`+scope+`,"query":"`+field+`:*"}}`)
		if paths(got) != "atlas" || got.Total != 1 {
			t.Fatalf("%s:* = %s, total %d", field, paths(got), got.Total)
		}
	}
}

// TestQueryPathsSaysWhereTermsMatched finds every term somewhere and names
// each field one was found in, a tag only the path itself sets.
func TestQueryPathsSaysWhereTermsMatched(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"description":"Atlas // retrieval","tags":{"owner":"ml//dana"},"attributes":{"rng.seed":7,"note":"Dana's"}`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)

	found := record.query(t, `{"filter":{"query":"ATLAS rng. ML//DANA"}}`)
	if paths(found) != "atlas" || found.Total != 1 {
		t.Fatalf("found = %s", paths(found))
	}
	match := found.Items[0].Match
	if fmt.Sprint(match.Fields) != "[path description tags attributes]" || fmt.Sprint(match.Keys) != "[rng.seed]" {
		t.Fatalf("match = %+v", match)
	}

	inherited := record.query(t, `{"filter":{"query":"ml//dana runs"}}`)
	if inherited.Total != 0 {
		t.Fatalf("a tag value only inherited matched: %s", paths(inherited))
	}
	value := record.query(t, `{"filter":{"query":"dana's"}}`)
	if paths(value) != "atlas" || fmt.Sprint(value.Items[0].Match.Fields) != "[attributes]" || fmt.Sprint(value.Items[0].Match.Keys) != "[note]" {
		t.Fatalf("attribute value = %+v", value.Items)
	}
}

// TestVarvesOwnPathsAreLeftOutOfTheWholeRecord leaves the paths at or under
// Varve's home out of a question put to the whole record, and shows them
// when asked for or when the question names the storage.
func TestVarvesOwnPathsAreLeftOutOfTheWholeRecord(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas"},"refresh":false`)
	record.register(t, "work", "home", `,"tags":{"project":"varve"},"refresh":false`)
	record.register(t, "work", "home-other", `,"refresh":false`)
	record.register(t, "work", "home/db", `,"refresh":false`)
	if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{{
		Path:  "home/db",
		Input: storage.RegisterPathInput{Tags: map[string]string{storage.OwnContentsTag: "database"}},
	}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	everything := record.query(t, `{}`)
	if paths(everything) != ",atlas,home-other" || everything.Total != 3 {
		t.Fatalf("the whole record = %s, total %d", paths(everything), everything.Total)
	}
	grouped := record.query(t, `{"include":["groups"],"group_by":["project"]}`)
	if grouped.Total != 3 || grouped.Groups["project"].TotalValues != 2 {
		t.Fatalf("groups of the whole record = %+v", grouped)
	}
	asked := record.query(t, `{"filter":{"include_varve":true}}`)
	if paths(asked) != ",atlas,home,home-other,home/db" {
		t.Fatalf("with include_varve = %s", paths(asked))
	}
	named := record.query(t, fmt.Sprintf(`{"filter":{"storage_ids":[%q]}}`, record.id.String()))
	if named.Total != 5 {
		t.Fatalf("naming the storage = %s", paths(named))
	}

	status, body := record.call(t, http.MethodGet, "/api/v1/tag-keys", "")
	if status != http.StatusOK || !strings.Contains(string(body), `"items":[{"key":"project","path_count":1,"value_count":1}],"next_cursor":null,"total":1`) {
		t.Fatalf("tag keys = %d %s", status, body)
	}
	status, body = record.call(t, http.MethodGet, "/api/v1/tag-keys?include_varve=true", "")
	if status != http.StatusOK || !strings.Contains(string(body), `{"key":"project","path_count":2,"value_count":2},{"key":"varve.contents","path_count":1,"value_count":1}`) {
		t.Fatalf("tag keys with include_varve = %d %s", status, body)
	}
	status, body = record.call(t, http.MethodGet, "/api/v1/tag-keys/project/values", "")
	if status != http.StatusOK || !strings.Contains(string(body), `"items":[{"path_count":1,"value":"atlas"}],"key":"project","next_cursor":null,"total":1`) {
		t.Fatalf("project values = %d %s", status, body)
	}
}

// TestTagValuesPage pages the values of a key in byte order, answers an
// unused key with an empty page, and refuses a key outside the grammar.
func TestTagValuesPage(t *testing.T) {
	record := newQueryRecord(t)
	for path, value := range map[string]string{"atlas": "keep", "atlas/runs": "Scratch", "atlas/runs/42": "archive"} {
		record.register(t, "work", path, `,"tags":{"retention":"`+value+`"},"refresh":false`)
	}

	values := func(target string) apiv1.TagValuePage {
		t.Helper()
		status, body := record.call(t, http.MethodGet, target, "")
		var page apiv1.TagValuePage
		if status != http.StatusOK || json.Unmarshal(body, &page) != nil {
			t.Fatalf("%s = %d %s", target, status, body)
		}
		return page
	}
	first := values("/api/v1/tag-keys/retention/values?limit=2")
	if fmt.Sprint(first.Items) != "[{1 Scratch} {1 archive}]" || first.Total != 3 || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	second := values("/api/v1/tag-keys/retention/values?limit=2&cursor=" + *first.NextCursor)
	if fmt.Sprint(second.Items) != "[{1 keep}]" || second.NextCursor != nil {
		t.Fatalf("second page = %+v", second)
	}
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/owner/values?limit=2&cursor="+*first.NextCursor, "", apierr.CodeInvalidCursor, nil)

	unused := values("/api/v1/tag-keys/owner/values")
	if len(unused.Items) != 0 || unused.Total != 0 || unused.Key != "owner" {
		t.Fatalf("an unused key = %+v", unused)
	}
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/Owner/values", "", apierr.CodeInvalidKey, map[string]any{"key": "Owner", "reason": "grammar"})
	record.refused(t, http.MethodGet, "/api/v1/tag-keys?limit=0", "", apierr.CodeInvalidRequest, map[string]any{"field": "limit"})
}

// TestTagValuesEffectiveBasis counts a key's values by both bases: under
// set a value counts the paths that set it, and under effective also the
// registered paths below them that inherit it, each under the value that
// applies to it. The values and their order are the same, and a cursor
// continues only the basis that issued it. Storage's
// TestEffectiveTagValuePage holds the effective count and its pages; this
// test holds the basis parameter, its default and the cursor bound to it.
func TestTagValuesEffectiveBasis(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"project":"alpha"},"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false`)
	record.register(t, "work", "atlas/scratch", `,"tags":{"project":"beta"},"refresh":false`)
	record.register(t, "work", "atlas/scratch/tmp", `,"refresh":false`)
	record.register(t, "work", "other", `,"refresh":false`)

	values := func(target string) apiv1.TagValuePage {
		t.Helper()
		status, body := record.call(t, http.MethodGet, target, "")
		var page apiv1.TagValuePage
		if status != http.StatusOK || json.Unmarshal(body, &page) != nil {
			t.Fatalf("%s = %d %s", target, status, body)
		}
		return page
	}
	const target = "/api/v1/tag-keys/project/values"
	for _, set := range []string{target, target + "?basis=set"} {
		if page := values(set); fmt.Sprint(page.Items) != "[{1 alpha} {1 beta}]" || page.Total != 2 {
			t.Fatalf("%s = %+v, want each value counted on the path that sets it", set, page)
		}
	}
	if page := values(target + "?basis=effective"); fmt.Sprint(page.Items) != "[{3 alpha} {2 beta}]" || page.Total != 2 || page.NextCursor != nil {
		t.Fatalf("effective = %+v, want alpha on 3 paths (1 sets it, 2 inherit it) and beta on 2", page)
	}

	first := values(target + "?basis=effective&limit=1")
	if fmt.Sprint(first.Items) != "[{3 alpha}]" || first.Total != 2 || first.NextCursor == nil {
		t.Fatalf("first effective page = %+v", first)
	}
	second := values(target + "?basis=effective&limit=1&cursor=" + *first.NextCursor)
	if fmt.Sprint(second.Items) != "[{2 beta}]" || second.Total != 2 || second.NextCursor != nil {
		t.Fatalf("second effective page = %+v", second)
	}
	record.refused(t, http.MethodGet, target+"?limit=1&cursor="+*first.NextCursor, "", apierr.CodeInvalidCursor, nil)
	record.refused(t, http.MethodGet, target+"?basis=inherited", "", apierr.CodeInvalidRequest, map[string]any{"field": "basis"})

	if unused := values("/api/v1/tag-keys/owner/values?basis=effective"); len(unused.Items) != 0 || unused.Total != 0 {
		t.Fatalf("an unused key by its effective basis = %+v", unused)
	}
}

// TestGroupsAddUpBySubtree groups by the value that applies: only the
// outermost path of a value adds, a path below in another value adds its
// own subtree, and the group says the two may overlap.
func TestGroupsAddUpBySubtree(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"retention":"keep"}`)
	record.register(t, "work", "atlas/README.md", ``)
	record.register(t, "work", "atlas/runs/42", `,"tags":{"retention":"scratch"}`)
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)
	scope := fmt.Sprintf(`"filter":{"storage_ids":[%q],"under_path":"atlas"}`, record.id.String())

	result := record.query(t, `{`+scope+`,"include":["items","groups"],"group_by":["retention","stage"]}`)
	if result.Total != 4 || len(result.Items) != 4 {
		t.Fatalf("items = %s, total %d", paths(result), result.Total)
	}
	retention := result.Groups["retention"]
	if retention.Basis != apiv1.PathGroupBasisSubtree || !retention.Overlaps || retention.TotalValues != 2 || len(retention.Storages) != 1 || retention.Storages[0].StorageID != record.id.String() {
		t.Fatalf("retention = %+v", retention)
	}
	keep, scratch := retention.Values[0], retention.Values[1]
	if *keep.Value != "keep" || keep.PathCount != 3 || keep.FileCount == nil || *keep.FileCount != 2 || keep.SizeBytes == nil || *keep.SizeBytes != 31 || keep.UnobservedCount != 1 || keep.AllocatedBytes == nil || keep.OldestObservedAt == nil {
		t.Fatalf("keep = %+v", keep)
	}
	if *scratch.Value != "scratch" || scratch.PathCount != 1 || scratch.FileCount == nil || *scratch.FileCount != 1 || scratch.SizeBytes == nil || *scratch.SizeBytes != 12 {
		t.Fatalf("scratch = %+v", scratch)
	}

	stage := result.Groups["stage"]
	if stage.Overlaps || stage.TotalValues != 1 || stage.Values[0].Value != nil || stage.Values[0].PathCount != 4 || stage.Values[0].SizeBytes == nil || *stage.Values[0].SizeBytes != 31 {
		t.Fatalf("stage, which no path sets = %+v", stage)
	}

	byPaths := record.query(t, `{`+scope+`,"include":["groups"],"group_by":["retention"],"group_sort":"paths","group_limit":1}`)
	if len(byPaths.Items) != 0 || byPaths.Total != 4 || byPaths.Groups["retention"].TotalValues != 2 || len(byPaths.Groups["retention"].Values) != 1 {
		t.Fatalf("groups alone, one value = %+v", byPaths)
	}
	none := record.query(t, `{"filter":{"query":"direct:retention:none"},"include":["groups"],"group_by":["retention"]}`)
	if group := none.Groups["retention"]; group.Basis != apiv1.PathGroupBasisSubtree || len(group.Storages) != 0 || group.Overlaps || group.TotalValues != 0 || len(group.Values) != 0 {
		t.Fatalf("a group of no path = %+v", group)
	}
}

// TestQueryPathsRefusals names what is wrong with a query.
func TestQueryPathsRefusals(t *testing.T) {
	record := newQueryRecord(t)
	id := record.id.String()
	for _, test := range []struct {
		name, body string
		code       apierr.Code
		details    map[string]any
	}{
		{"under_path with multiple storages", `{"filter":{"storage_ids":["` + id + `","bk_d6jc2u0fctc5g3p2m7hg"],"under_path":"atlas"}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.under_path"}},
		{"an under_path a Filesystem cannot hold", `{"filter":{"storage_ids":["` + id + `"],"under_path":"atlas/"}}`, apierr.CodeInvalidPath, map[string]any{"path": "atlas/"}},
		{"a machine beside storage_ids", `{"filter":{"storage_ids":["` + id + `"],"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0"}}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.machine"}},
		{"a machine the record does not have", `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0"}}}`, apierr.CodeMachineNotFound, map[string]any{"machine": "mch_d6jc2rofctc5g3p2m7f0"}},
		{"a relative machine path", `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":"mnt"}}}`, apierr.CodeInvalidPath, map[string]any{"path": "mnt"}},
		{"a storage ID that is not one", `{"filter":{"storage_ids":["work"]}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.storage_ids"}},
		{"group_by without groups", `{"group_by":["project"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_by"}},
		{"groups without group_by", `{"include":["groups"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_by"}},
		{"a key named twice", `{"include":["groups"],"group_by":["project","project"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_by"}},
		{"a sort by refresh", `{"sort":"refresh"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort"}},
		{"a sort by a direct tag", `{"sort":"direct:k"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort"}},
		{"a sort that is no field", `{"sort":"nope!"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort"}},
		{"a sort by the response's name", `{"sort":"size_bytes"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort"}},
		{"an empty sort", `{"sort":""}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort"}},
		{"sort_attribute", `{"sort_attribute":"seed"}`, apierr.CodeInvalidRequest, map[string]any{"field": "sort_attribute"}},
		{"group_attributes without group_by", `{"group_attributes":["run.hours"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_attributes"}},
		{"five group_attributes", `{"include":["groups"],"group_by":["team"],"group_attributes":["a","b","c","d","e"]}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_attributes"}},
		{"group_figures that is not one", `{"include":["groups"],"group_by":["team"],"group_figures":"inventory"}`, apierr.CodeInvalidRequest, map[string]any{"field": "group_figures"}},
		{"a limit above the most", `{"limit":1001}`, apierr.CodeInvalidRequest, map[string]any{"field": "limit"}},
		{"a removed condition member", `{"filter":{"effective_tags":{"project":["atlas"]}}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.effective_tags"}},
		{"free text as terms", `{"filter":{"terms":["atlas"]}}`, apierr.CodeInvalidRequest, map[string]any{"field": "filter.terms"}},
		{"an unknown member", `{"filter":{"storage":"work"}}`, apierr.CodeInvalidRequest, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", test.body, test.code, test.details)
		})
	}
}

func TestQueryCursorInsideEqualCountsAndNullTail(t *testing.T) {
	record := newQueryRecord(t)
	for _, path := range []string{"atlas/README.md", "atlas/runs/42"} {
		record.register(t, "work", path, "")
	}
	for _, path := range []string{"atlas/drafts", "atlas/empty"} {
		record.register(t, "work", path, `,"refresh":false`)
	}
	for _, direction := range []string{"asc", "desc"} {
		base := fmt.Sprintf(`{"filter":{"storage_ids":[%q],"under_path":"atlas"},"sort":"files","direction":%q,"limit":1`, record.id.String(), direction)
		body := base + "}"
		for i, want := range []string{"atlas/README.md", "atlas/runs/42", "atlas/drafts", "atlas/empty"} {
			page := record.query(t, body)
			if paths(page) != want || page.Total != 4 || (page.NextCursor == nil) != (i == 3) {
				t.Fatalf("%s page %d = %+v, want %s", direction, i, page, want)
			}
			if page.NextCursor != nil {
				body = base + fmt.Sprintf(`,"cursor":%q}`, *page.NextCursor)
			}
		}
	}
}

func TestObjectRoutesRefuseNullBody(t *testing.T) {
	record := newQueryRecord(t)
	for _, route := range []struct{ method, path, media string }{
		{"POST", "/paths/query", "application/json"},
		{"PATCH", "/storage/work/path?path=atlas", "application/merge-patch+json"},
		{"PATCH", "/machines/-", "application/merge-patch+json"},
		{"PATCH", "/record/machine", "application/merge-patch+json"},
	} {
		req := httptest.NewRequest(route.method, "/api/v1"+route.path, strings.NewReader("null"))
		req.Header.Set("Content-Type", route.media)
		resp := httptest.NewRecorder()
		record.handler.ServeHTTP(resp, req)

		var envelope apiv1.Error
		if err := json.Unmarshal(resp.Body.Bytes(), &envelope); err != nil || resp.Code != http.StatusBadRequest || envelope.Error.Code != "INVALID_REQUEST" || envelope.Error.Message != "the body is not an object" {
			t.Errorf("%s %s with null = %d %s", route.method, route.path, resp.Code, resp.Body)
		}
	}
}

// TestFilteredKeyIncludesSiblingValueCounts groups by two keys under
// group_unfiltered_keys, whose group of a key leaves out the query's
// conditions on that key, and without it. A query whose conditions on
// project cannot all hold matches no path, but project's own group under
// group_unfiltered_keys still counts the paths the rest of the query keeps.
func TestFilteredKeyIncludesSiblingValueCounts(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false,"tags":{"project":"alpha","team":"core"}`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false,"tags":{"project":"beta"}`)
	record.register(t, "work", "atlas/drafts", `,"refresh":false,"tags":{"project":"gamma","team":"other"}`)

	values := func(group apiv1.PathGroup) string {
		var counted []string
		for _, value := range group.Values {
			name := "null"
			if value.Value != nil {
				name = *value.Value
			}
			counted = append(counted, fmt.Sprintf("%s=%d", name, value.PathCount))
		}
		return fmt.Sprintf("%s of %d", strings.Join(counted, ","), group.TotalValues)
	}
	for _, test := range []struct {
		query      string
		unfiltered bool
		items      string
		total      int64
		project    string
		team       string
	}{
		{"project:alpha team:core", true, "atlas", 1, "alpha=1,beta=1 of 2", "core=1 of 1"},
		{"project:alpha project:beta team:core", true, "", 0, "alpha=1,beta=1 of 2", " of 0"},
		{"project:alpha project:beta team:core", false, "", 0, " of 0", " of 0"},
	} {
		for _, include := range []string{`"items","groups"`, `"groups"`} {
			body := fmt.Sprintf(`{"filter":{"query":%q},"include":[%s],"group_by":["project","team"],"group_sort":"paths","group_unfiltered_keys":%t}`, test.query, include, test.unfiltered)
			result := record.query(t, body)
			if result.Total != test.total || len(result.Items) != 0 && paths(result) != test.items {
				t.Errorf("%s: items %q, total %d; want %q, %d", body, paths(result), result.Total, test.items, test.total)
			}
			if project, team := values(result.Groups["project"]), values(result.Groups["team"]); project != test.project || team != test.team {
				t.Errorf("%s: project %s, team %s; want %s, %s", body, project, team, test.project, test.team)
			}
		}
	}
}

// The times of the facts fixture: three registrations, and the refreshes
// and modifications between them.
var (
	factsFirst  = time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	factsSecond = time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
	factsThird  = time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	factsLater  = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
)

// TestQueryPathsLongFilters answers the longest queries filter.query
// takes, with as many values and keys as fit, sorted by path and by a
// value across a Filesystem and a Bucket, and keeps each tag rule and
// each kind of attribute value.
func TestQueryPathsLongFilters(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas","stage":"raw"},"attributes":{"n":7,"s":"id7"},"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"tags":{"project":"other"},"refresh":false`)
	record.register(t, "archive", "runs/", `,"tags":{"project":"atlas","stage":"raw"},"refresh":false`)
	record.register(t, "archive", "runs/42", `,"attributes":{"n":"7","s":"x7"},"refresh":false`)

	// values are as many values of format as fit in length characters.
	values := func(format string, length int) string {
		var list []string
		for index := 0; len(strings.Join(list, ","))+8 < length; index++ {
			list = append(list, fmt.Sprintf(format, index))
		}
		return strings.Join(list, ",")
	}
	terms := func(format string) string {
		list := make([]string, 31)
		for index := range list {
			list[index] = fmt.Sprintf(format, index)
		}
		return strings.Join(list, " ")
	}

	for _, sort := range []string{"path", "file_size"} {
		for query, want := range map[string]string{
			"project:" + values("v%d", 2000) + ",atlas direct:stage:" + values("v%d", 2000) + ",raw": "atlas,runs/",
			"project:" + values("v%d", 4080) + ",atlas":                                              "atlas,runs/,runs/42",
			"@n:" + values("%d", 4090):                                                               "atlas,runs/42",
			"@s:" + values("id%d", 4090):                                                             "atlas",
			"@s:" + values("q%d*", 4080) + ",x*":                                                     "runs/42",
			"@s:" + values("id%d", 4070) + " -path:zz":                                               "atlas",
			terms("-k%d:*") + " -stage:*":                                                            ",",
			terms("direct:k%d:a") + " direct:stage:raw":                                              "",
			terms("k%d:a") + " project:atlas":                                                        "",
		} {
			if len(query) > 4096 {
				t.Fatalf("a query of %d characters", len(query))
			}
			got := record.query(t, `{"filter":{"query":"`+query+`"},"sort":"`+sort+`"}`)
			listed := []string{}
			for _, item := range got.Items {
				listed = append(listed, item.Path)
			}
			slices.Sort(listed)
			if strings.Join(listed, ",") != want {
				t.Fatalf("sort %s, query %.80s = %v", sort, query, listed)
			}
		}
	}
}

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
		// Paths registered in the same microsecond sort by path, in either
		// direction, and the order wanted here is that of the times.
		for registered := storage.Instant(time.Now()); !storage.Instant(time.Now()).After(registered); {
		}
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
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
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
