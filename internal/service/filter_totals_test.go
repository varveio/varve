// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"fmt"
	"maps"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// productLake is a Bucket of one-byte objects with registered paths that
// carry attributes and tags, its figures stored for them:
//
//	prod/            kind=product, owner=dana, visibility=public  1 own
//	prod/assets/     kind=asset                                   2 own
//	prod/assets/big/ registered by object count                   4 own
//	prod/lee/        owner=lee                                    3 own
//	prod/private/    visibility=private                           2 own
//	nested/          kind=product                                 1 own
//	nested/inner/    kind=product                                 1 own
//	nested/inner/x/  kind=asset                                   2 own
//	plain/                                                        2 own
//
// and one object at the root.
func productLake(t *testing.T) bucketRecord {
	t.Helper()
	objects := map[string]testobjectstore.Object{"root.txt": {Size: 1}}
	add := func(folder string, count int) {
		for index := range count {
			objects[fmt.Sprintf("%sf%d", folder, index)] = testobjectstore.Object{Size: 1}
		}
	}
	add("prod/", 1)
	add("prod/assets/", 2)
	add("prod/assets/big/", 4)
	add("prod/lee/", 3)
	add("prod/private/", 2)
	add("nested/", 1)
	add("nested/inner/", 1)
	add("nested/inner/x/", 2)
	add("plain/", 2)
	record := largeLake(t, objects)
	for _, registration := range []string{
		`{"path": "prod/", "attributes": {"kind": "product"}, "tags": {"owner": "dana", "visibility": "public"}}`,
		`{"path": "prod/assets/", "attributes": {"kind": "asset"}}`,
		`{"path": "prod/lee/", "tags": {"owner": "lee"}}`,
		`{"path": "prod/private/", "tags": {"visibility": "private"}}`,
		`{"path": "nested/", "attributes": {"kind": "product"}}`,
		`{"path": "nested/inner/", "attributes": {"kind": "product"}}`,
		`{"path": "nested/inner/x/", "attributes": {"kind": "asset"}}`,
		`{"path": "plain/"}`,
	} {
		body := registration[:len(registration)-1] + `, "refresh": false}`
		if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", body, status, answer)
		}
	}
	record.build(t, `{"register_min_objects": 4}`)
	if methods, _ := record.methods(t); methods["prod/assets/big/"] != "object_count" {
		t.Fatalf("registrations %v, want prod/assets/big/ by object count", methods)
	}
	return record
}

// filterTotals is the summary's files of a query of lake, and each value's
// files when it groups by key, -1 for no figure.
func (record bucketRecord) filterTotals(t *testing.T, filter, key string) (float64, map[string]float64) {
	t.Helper()
	body := `{"include": ["summary"], "filter": {` + filter + `}}`
	if key != "" {
		body = `{"include": ["summary", "groups"], "group_by": [` + fmt.Sprintf("%q", key) + `], "filter": {` + filter + `}}`
	}
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/paths/query", body)
	if status != http.StatusOK {
		t.Fatalf("queryPaths %s = %d %v", body, status, answer)
	}
	summary, counted := swathtest.At(answer, "summary.file_count").(float64)
	if !counted {
		summary = -1
	} else if basis := swathtest.At(answer, "summary.basis"); basis != "partition" {
		t.Fatalf("%s: summary basis %v, want partition", body, basis)
	}
	if key == "" {
		return summary, nil
	}
	groups := map[string]float64{}
	for _, value := range swathtest.At(answer, "groups."+key+".values").([]any) {
		fields := value.(map[string]any)
		name := "null"
		if fields["value"] != nil {
			name = fields["value"].(string)
		}
		files, counted := fields["file_count"].(float64)
		if !counted {
			files = -1
		}
		groups[name] = files
	}
	return summary, groups
}

// On stored totals a filter counts every object inside the paths it
// matches, once: a registered path it does not match, manual or
// automatic, adds its objects to the nearest one it does, unless one of
// the filter's tag conditions fails on that path's tags, a value set on
// it or between them overriding the matching path's. Attributes, direct
// tags written above it, and the other conditions are the matching
// path's alone.
func TestFilterCountsEverythingInsideAMatch(t *testing.T) {
	record := productLake(t)
	for _, check := range []struct {
		name, filter string
		want         float64
	}{
		// prod/'s 12 objects, among them prod/assets/big/'s under the
		// unmatched prod/assets/, and nested/'s 4 with nested/inner/,
		// which matches too, counted once.
		{"an attribute", `"query": "@kind:product"`, 16},
		{"an attribute under prod/", `"under_path": "prod/", "query": "@kind:product"`, 12},
		{"nested matches", `"under_path": "nested/", "query": "@kind:product"`, 4},
		// prod/ set owner=dana; prod/lee/ overrides it and stays out.
		{"a tag set on the path", `"query": "direct:owner:dana"`, 9},
		{"an inherited tag", `"query": "owner:dana"`, 9},
		{"an attribute and a tag", `"query": "@kind:product owner:dana"`, 9},
		// prod/private/ is private and stays out; nested/ is not.
		{"a negated tag", `"query": "@kind:product -visibility:private"`, 14},
		// No attribute condition takes an asset folder out.
		{"a negated attribute", `"query": "@kind:product -@kind:asset"`, 16},
		// A scope bounds every path: prod/ is not under prod/assets/.
		{"a scope", `"under_path": "prod/assets/", "query": "@kind:product"`, -1},
	} {
		if got, _ := record.filterTotals(t, check.filter, ""); got != check.want {
			t.Errorf("%s: %v files, want %v", check.name, got, check.want)
		}
	}
}

// The groups divide what the summary counts: each object inside the
// match under the value of its own nearest registered path, as a group
// without a filter puts it, prod/private/'s under private though it
// matches no path of its own.
func TestFilterGroupsEverythingInsideAMatch(t *testing.T) {
	record := productLake(t)
	summary, groups := record.filterTotals(t, `"query": "@kind:product"`, "visibility")
	want := map[string]float64{"public": 10, "private": 2, "null": 4}
	if summary != 16 || !maps.Equal(groups, want) {
		t.Errorf("summary %v, groups %v; want 16 and %v", summary, groups, want)
	}
	if _, groups := record.filterTotals(t, `"query": "owner:dana"`, "visibility"); !maps.Equal(groups, map[string]float64{"public": 7, "private": 2}) {
		t.Errorf("owner:dana by visibility: %v, want public 7 and private 2", groups)
	}
}

// queryAnswer is lake's answer to a queryPaths body.
func (record bucketRecord) queryAnswer(t *testing.T, body string) map[string]any {
	t.Helper()
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/paths/query", body)
	if status != http.StatusOK {
		t.Fatalf("queryPaths %s = %d %v", body, status, answer)
	}
	return answer
}

// groupValues are each value's member of a group, by value, "null" for
// none.
func groupValues(t *testing.T, answer map[string]any, key string) map[string]map[string]any {
	t.Helper()
	values := map[string]map[string]any{}
	for _, value := range swathtest.At(answer, "groups."+key+".values").([]any) {
		fields := value.(map[string]any)
		name := "null"
		if fields["value"] != nil {
			name = fields["value"].(string)
		}
		values[name] = fields
	}
	return values
}

// A group that holds only paths inside a match gives the figures of its
// attribute keys too, of no path, and counts the paths inside a match in
// the group of every key whose condition it leaves out, though no member
// is held by that group alone.
func TestFilterGroupsOfPathsInsideAMatch(t *testing.T) {
	record := productLake(t)
	answer := record.queryAnswer(t, `{"include": ["groups"], "group_by": ["owner"], "group_attributes": ["kind"], "filter": {"query": "@kind:product"}}`)
	lee := groupValues(t, answer, "owner")["lee"]
	if lee["file_count"] != float64(3) || lee["path_count"] != float64(0) || swathtest.At(lee, "attributes.kind.count") != float64(0) {
		t.Errorf("lee: %v, want 3 files of no path and no kind", lee)
	}

	answer = record.queryAnswer(t, `{"include": ["groups", "summary"], "group_by": ["owner"], "group_unfiltered_keys": true, "filter": {"under_path": "prod/", "query": "@kind:product owner:dana"}}`)
	values := groupValues(t, answer, "owner")
	if swathtest.At(answer, "summary.file_count") != float64(9) || values["dana"]["file_count"] != float64(9) || values["lee"]["file_count"] != float64(3) {
		t.Errorf("unfiltered by owner: summary %v, groups %v; want 9, dana 9 and lee 3", swathtest.At(answer, "summary.file_count"), values)
	}
}

// A path inside a match adds what its stored totals count, as a member
// does: one registered after the listing ended that the listing does not
// hold, never refreshed, has no figure, not a 0: it adds nothing and is
// counted never refreshed.
func TestFilterInsideAMatchAddsNoZeroOfAnUnlistedPath(t *testing.T) {
	record := productLake(t)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", `{"path": "prod/ghost/", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register prod/ghost/ = %d %v", status, answer)
	}
	record.build(t, `{"register_min_objects": 4}`)

	summary := swathtest.At(record.queryAnswer(t, `{"include": ["summary"], "filter": {"query": "@kind:product"}}`), "summary").(map[string]any)
	if summary["file_count"] != float64(16) || summary["unobserved_count"] != float64(1) || summary["size_unknown_count"] != float64(1) {
		t.Errorf("summary %v; want 16 files and prod/ghost/ never refreshed", summary)
	}
}
