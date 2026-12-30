// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryDirectTagsOnBucket(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{
		ID: extid.Payload{93}, Slug: "direct-tags", Provider: storage.BucketProviderS3, Namespace: "aws",
		Name: "direct-tags", Options: map[string]string{"region": "region-1", "path_style": "false"},
		CreatedAt: now, UpdatedAt: now,
	}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	register := func(path string, tags map[string]string) {
		t.Helper()
		registerTestPath(t, store, id, path, storage.RegisterPathInput{Tags: tags}, now)
	}
	register("a/", map[string]string{"project": "alpha", "team": "core"})
	register("a/b", map[string]string{"team": "core"})
	register("a/b/c", map[string]string{"project": "beta", "team": "core"})
	register("shared", map[string]string{"project": "alpha", "team": "other"})
	register("orphan", map[string]string{"team": "core"})

	paths := func(query storage.PathQuery) []string {
		t.Helper()
		got := queryRows(t, store, query)
		sort.Strings(got)
		return got
	}

	directAlpha := map[string][]string{"project": {"alpha"}}
	if got, want := paths(storage.PathQuery{Filter: storage.PathFilter{DirectTags: directAlpha}}), []string{"a/", "shared"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("direct alpha = %q, want %q", got, want)
	}
	empty := map[string][]string{}
	if got, want := paths(storage.PathQuery{Filter: storage.PathFilter{DirectTags: empty}}), paths(storage.PathQuery{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("empty direct filter = %q, want %q", got, want)
	}
	filter := storage.PathFilter{DirectTags: map[string][]string{"project": {"alpha", "beta"}, "team": {"core"}}}
	want := []string{"a/", "a/b/c"}
	for _, order := range []struct {
		field      storage.PathQuerySortField
		descending bool
	}{{storage.PathQuerySortPath, false}, {storage.PathQuerySortSize, true}, {storage.PathQuerySortObservedAt, false}} {
		sorted := filter
		sorted.Descending = order.descending
		if got := paths(storage.PathQuery{Filter: sorted, SortField: order.field}); !reflect.DeepEqual(got, want) {
			t.Fatalf("direct OR/AND sort %v = %q, want %q", order, got, want)
		}
	}
	effectiveAlpha := map[string][]string{"project": {"alpha"}}
	directCore := storage.PathFilter{DirectTags: map[string][]string{"team": {"core"}}}
	if got, want := paths(storage.PathQuery{Filter: directCore, Tags: effectiveAlpha}), []string{"a/", "a/b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("effective AND direct = %q, want %q", got, want)
	}
	projected, err := store.QueryPaths(ctx, storage.PathQuery{Filter: directCore, Tags: effectiveAlpha, IncludeTags: true, Limit: 200, SortField: storage.PathQuerySortPath})
	if err != nil {
		t.Fatal(err)
	}
	inherited := false
	for _, record := range projected.Records {
		if record.Path != "a/b" {
			continue
		}
		for _, tag := range projected.Tags[record.StorageID.String()] {
			inherited = inherited || (tag.Key == "project" && tag.Value == "alpha" && tag.Path == "a/")
		}
	}
	if !inherited {
		t.Fatalf("inherited project projection = %#v", projected.Tags)
	}
	effectiveBeta := map[string][]string{"project": {"beta"}}
	conflicting := storage.PathQuery{Filter: storage.PathFilter{DirectTags: directAlpha}, Tags: effectiveBeta}
	if got := paths(conflicting); len(got) != 0 {
		t.Fatalf("conflicting effective and direct values = %q", got)
	}

	if paged := rowPaths(queryPages(t, store, storage.PathQuery{Filter: filter}, 1, 2)); !reflect.DeepEqual(paged, want) {
		t.Fatalf("direct filtered seek walk = %q, want %q", paged, want)
	}

	// A direct tag read by a condition is the value set on the row, as the
	// member matches it, and never one the row inherits.
	for _, test := range []struct {
		query string
		want  []string
	}{
		{`direct:project:alpha OR zz:x`, []string{"a/", "shared"}},
		{`direct:project:a* OR zz:x`, []string{"a/", "shared"}},
		{`project:* -direct:project:*`, []string{"a/b"}},
		{`-direct:team:core`, []string{"", "shared"}},
	} {
		query, err := pathquery.Parse(test.query, now)
		if err != nil {
			t.Fatal(err)
		}
		if got := paths(storage.PathQuery{Filter: storage.PathFilter{Condition: query.Condition}}); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s = %q, want %q", test.query, got, test.want)
		}
	}
}

// Free text and direct tags each read a set of the storage's paths once:
// no subquery of theirs is correlated with the row it filters, and the
// direct tags' set is found by the index on key and value.
func TestQueryTermAndDirectTagSetsAreNotCorrelated(t *testing.T) {
	store := testStore(t)
	resource := selectedStorage{StoragePK: 1, ID: testFilesystem(t, store)}
	filter := storage.PathFilter{Terms: []string{"alpha"}, DirectTags: map[string][]string{"team": {"core"}, "env": {"prod", "dev"}}}

	var statement strings.Builder
	statement.WriteString("EXPLAIN QUERY PLAN SELECT path FROM paths WHERE storage_pk = ?")
	arguments := []any{resource.StoragePK}
	appendCandidateConditions(&statement, &arguments, resource, filter)
	rows, err := store.db.Query(statement.String(), arguments...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	if strings.Contains(text, "CORRELATED") || strings.Count(text, "LIST SUBQUERY") < 3 || !strings.Contains(text, "path_tags_key_value_idx (key=? AND value=?)") {
		t.Fatalf("plan:\n%s", text)
	}
}

// Many prefix globs on one attribute key stay in a single SELECT via
// json_each (avoiding SQLite's compound SELECT limit) while still driving
// index range scans on path_attributes_key_value_idx.
func TestQueryManyAttributePrefixGlobsUseIndex(t *testing.T) {
	store := testStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	id := testFilesystem(t, store)
	registerTestPath(t, store, id, "match-scalar", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"s": "x-hit"}}, now)
	registerTestPath(t, store, id, "match-set", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"s": []string{"other", "q698-hit"}}}, now)
	registerTestPath(t, store, id, "miss", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"s": "z-miss"}}, now)

	globs := make([]string, 0, 700)
	for i := range 699 {
		globs = append(globs, fmt.Sprintf("q%d*", i))
	}
	globs = append(globs, "x*")
	parsed, err := pathquery.Parse("@s:"+strings.Join(globs, ","), now)
	if err != nil {
		t.Fatal(err)
	}

	got := queryRows(t, store, storage.PathQuery{Filter: storage.PathFilter{Condition: parsed.Condition}})
	sort.Strings(got)
	if want := []string{"match-scalar", "match-set"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("700-glob query = %q, want %q", got, want)
	}

	resource := selectedStorage{StoragePK: 1, ID: id}
	var statement strings.Builder
	statement.WriteString("EXPLAIN QUERY PLAN SELECT path FROM paths WHERE storage_pk = ?")
	arguments := []any{resource.StoragePK}
	appendCandidateConditions(&statement, &arguments, resource, storage.PathFilter{Condition: parsed.Condition})
	rows, err := store.db.Query(statement.String(), arguments...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var rid, parent, unused int
		var detail string
		if err := rows.Scan(&rid, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	if strings.Contains(text, "CORRELATED") || strings.Contains(text, "COMPOUND") || !strings.Contains(text, "path_attributes_key_value_idx (key=? AND value>? AND value<?)") {
		t.Fatalf("plan:\n%s", text)
	}
}
