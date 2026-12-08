// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

// queryRecord is a test record served by the real handler, with helpers
// that speak the wire.
type queryRecord struct {
	testRecord
	handler http.Handler
}

func newQueryRecord(t *testing.T) queryRecord {
	t.Helper()
	record := newTestRecord(t)
	return queryRecord{testRecord: record, handler: responsecheck.Handler(t, NewHandler(record.backend))}
}

// call sends one request and returns its status and body.
func (record queryRecord) call(t *testing.T, method, target, body string) (int, []byte) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	if body != "" {
		request = httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)

	return response.Code, response.Body.Bytes()
}

// register registers path in storageParam with body's other members.
func (record queryRecord) register(t *testing.T, storageParam, path, members string) {
	t.Helper()
	body := fmt.Sprintf(`{"path":%q%s}`, path, members)
	status, answer := record.call(t, http.MethodPost, "/api/v1/storage/"+storageParam+"/paths", body)
	if status != http.StatusCreated {
		t.Fatalf("register %s = %d %s", path, status, answer)
	}
}

// query answers a queryPaths body that must succeed.
func (record queryRecord) query(t *testing.T, body string) apiv1.PathQueryResult {
	t.Helper()
	status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", body)
	var result apiv1.PathQueryResult
	if status != http.StatusOK || json.Unmarshal(answer, &result) != nil {
		t.Fatalf("query %s = %d %s", body, status, answer)
	}
	return result
}

// refused checks that a request fails with code and the details named.
func (record queryRecord) refused(t *testing.T, method, target, body string, code apierr.Code, details map[string]any) {
	t.Helper()
	status, answer := record.call(t, method, target, body)
	var envelope apiv1.Error
	if err := json.Unmarshal(answer, &envelope); err != nil || status != apierr.New(code, "", nil).HTTPStatus() || envelope.Error.Code != apiv1.ErrorCode(code) {
		t.Fatalf("%s = %d %s, want %s", body, status, answer, code)
	}
	for key, want := range details {
		if envelope.Error.Details[key] != want {
			t.Fatalf("%s details = %v, want %s=%v", body, envelope.Error.Details, key, want)
		}
	}
}

func paths(result apiv1.PathQueryResult) string {
	listed := []string{}
	for _, item := range result.Items {
		listed = append(listed, item.Path)
	}
	return strings.Join(listed, ",")
}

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

// TestQueryPathsSortsByWhatWasMeasured orders by the sum of lengths, a
// file's entry against a folder's subtree, with what was never measured
// last in either direction.
func TestQueryPathsSortsByWhatWasMeasured(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", ``)
	record.register(t, "work", "atlas/README.md", ``)
	record.register(t, "work", "atlas/runs/42", ``)
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)
	scope := fmt.Sprintf(`"filter":{"storage_ids":[%q],"under_path":"atlas"}`, record.id.String())

	// atlas holds both files, 19 and 12 bytes; README.md is the 19.
	descending := record.query(t, `{`+scope+`,"sort":"file_size","direction":"desc"}`)
	if paths(descending) != "atlas,atlas/README.md,atlas/runs/42,atlas/drafts" {
		t.Fatalf("by size, descending = %s", paths(descending))
	}
	ascending := record.query(t, `{`+scope+`,"sort":"file_size"}`)
	if paths(ascending) != "atlas/runs/42,atlas/README.md,atlas,atlas/drafts" {
		t.Fatalf("by size = %s", paths(ascending))
	}
	files := record.query(t, `{`+scope+`,"sort":"files","direction":"desc"}`)
	if paths(files) != "atlas,atlas/README.md,atlas/runs/42,atlas/drafts" {
		t.Fatalf("by file count = %s", paths(files))
	}
	sized := record.query(t, `{"filter":{"storage_ids":[`+fmt.Sprintf("%q", record.id.String())+`],"query":"file_size:12..30"}}`)
	if paths(sized) != "atlas/README.md,atlas/runs/42" {
		t.Fatalf("12 to 31 bytes = %s", paths(sized))
	}

	paged := record.query(t, `{`+scope+`,"sort":"file_size","direction":"desc","limit":3}`)
	rest := record.query(t, `{`+scope+`,"sort":"file_size","direction":"desc","limit":3,"cursor":"`+*paged.NextCursor+`"}`)
	if paths(rest) != "atlas/drafts" || rest.NextCursor != nil {
		t.Fatalf("after the measured paths = %s", paths(rest))
	}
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

// TestQueryPathsBucketPrefixIsLiteral selects a Bucket's keys by their
// leading characters, where a % or _ is a character like any other, and
// finds a term the same way.
func TestQueryPathsBucketPrefixIsLiteral(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	for _, key := range []string{"run", "run/7", "runs/", "runs/42", "rx", "a_/b", "ax/b", "a%/c"} {
		record.register(t, "archive", key, ``)
	}
	scope := fmt.Sprintf(`"storage_ids":[%q]`, bucket.String())

	for ancestor, want := range map[string]string{
		"run":   "run,run/7",
		"runs/": "runs/,runs/42",
		"a_":    "a_/b",
		"a%":    "a%/c",
		"":      ",a%/c,a_/b,ax/b,run,run/7,runs/,runs/42,rx",
	} {
		got := record.query(t, `{"filter":{`+scope+`,"under_path":"`+ancestor+`"}}`)
		if paths(got) != want {
			t.Fatalf("ancestor %q = %s, want %s", ancestor, paths(got), want)
		}
	}

	literal := record.query(t, `{"filter":{`+scope+`,"query":"A_"}}`)
	if paths(literal) != "a_/b" || literal.Items[0].Match == nil || fmt.Sprint(literal.Items[0].Match.Fields) != "[path]" {
		t.Fatalf("term A_ = %s", paths(literal))
	}
	nul := record.query(t, `{"filter":{`+scope+`,"query":"a\u0000"}}`)
	if nul.Total != 0 || len(nul.Items) != 0 {
		t.Fatalf("a term with U+0000 = %s", paths(nul))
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
	if _, err := record.backend.Store.PatchTags(t.Context(), record.id.Owner(), "home/db", map[string]string{storage.OwnContentsTag: "database"}, time.Now()); err != nil {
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
// continues only the basis that issued it.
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
