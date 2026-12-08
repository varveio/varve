// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestQueryMissingTagsMatchesTheSQLCondition matches missing tags in Go as
// the SQL condition appendTagMissingCondition does, over inherited and
// nearer tags in a Filesystem and a Bucket, on every selection path: pages
// and their cursors, totals, a value sort, a summary and groups.
func TestQueryMissingTagsMatchesTheSQLCondition(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	filesystem := testFilesystem(t, store)
	record := storage.BucketRecord{
		ID:           extid.Payload{3},
		Slug:         "missing",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "missing",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	addTestBucket(t, store, record)
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}

	layouts := []struct {
		id    extid.StorageID
		paths []string
		tags  map[string]map[string]string
	}{
		{filesystem, []string{"a", "a/b", "a/b/c", "a/bc", "ab", "d", "d/e", "d/e/f"}, map[string]map[string]string{
			"a":     {"project": "atlas"},
			"a/b/c": {"project": "beta", "team": "ml"},
			"d/e":   {"team": "core"},
			"ab":    {"stage": "raw"},
		}},
		{bucket, []string{"a", "a/", "a/b", "a/b/", "a/b/c", "ab", "d/", "d/e/", "d/e/f"}, map[string]map[string]string{
			"a/":    {"project": "atlas"},
			"a/b/c": {"project": "beta", "team": "ml"},
			"d/e/":  {"team": "core"},
			"a":     {"stage": "raw"},
		}},
	}
	for _, layout := range layouts {
		for _, path := range layout.paths {
			if _, err := store.RegisterPath(ctx, layout.id, path, nil, now); err != nil {
				t.Fatal(err)
			}
		}
		for path, tags := range layout.tags {
			if _, err := store.PatchTags(ctx, layout.id.Owner(), path, tags, now); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, test := range []struct {
		missing []string
		tags    map[string][]string
		under   *string
	}{
		{missing: []string{"project"}},
		{missing: []string{"team"}},
		{missing: []string{"project", "team"}},
		{missing: []string{"stage", "team"}},
		{missing: []string{"team"}, tags: map[string][]string{"project": {"atlas", "beta"}}},
		{missing: []string{"project"}, under: stringPointer("d")},
	} {
		name := fmt.Sprint(test.missing, test.tags, test.under)
		filter := storage.PathFilter{TagsMissing: test.missing, Ancestor: test.under}
		want := missingTagsBySQL(t, store, filter, test.tags)

		got := pagedMissing(t, store, storage.PathQuery{Filter: filter, Tags: test.tags, Limit: 2, SortField: storage.PathQuerySortPath})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s pages = %q, want %q", name, got, want)
		}
		descending := filter
		descending.Descending = true
		if got := pagedMissing(t, store, storage.PathQuery{Filter: descending, Tags: test.tags, Limit: 3, SortField: storage.PathQuerySortPath}); len(got) != len(want) || (len(got) > 0 && got[0] != want[len(want)-1]) {
			t.Errorf("%s descending pages = %q, want %q reversed", name, got, want)
		}
		if got := pagedMissing(t, store, storage.PathQuery{Filter: filter, Tags: test.tags, Limit: 2, SortField: storage.PathQuerySortSize}); len(got) != len(want) {
			t.Errorf("%s size sort = %q, want the %d rows %q", name, got, len(want), want)
		}

		for _, unfiltered := range [][]string{nil, test.missing[:1]} {
			result, err := store.QueryPaths(ctx, storage.PathQuery{Filter: filter, Tags: test.tags, Summary: true, SkipItems: true, GroupKeys: test.missing[:1], GroupUnfilteredKeys: unfiltered, GroupRecordOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			var members []string
			for index, member := range result.GroupMembers {
				if _, only := result.GroupOnly[index]; !only {
					members = append(members, member.StorageID.String()+":"+member.Path)
				}
			}
			if !reflect.DeepEqual(members, want) {
				t.Errorf("%s members with %v unfiltered = %q, want %q", name, unfiltered, members, want)
			}
		}
	}
}

// missingTagsBySQL is every row filter and tags match, the missing tags
// matched by the SQL condition, as storage:path in path order.
func missingTagsBySQL(t *testing.T, store *Store, filter storage.PathFilter, tags map[string][]string) []string {
	t.Helper()
	tx, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	resources, err := selectedStorages(context.Background(), tx, filter)
	if err != nil {
		t.Fatal(err)
	}

	var result []string
	for _, resource := range resources {
		var statement strings.Builder
		statement.WriteString("SELECT path FROM paths WHERE storage_pk = ?")
		arguments := []any{resource.StoragePK}
		appendCandidateConditions(&statement, &arguments, resource, filter)
		appendKindConditions(&statement, &arguments, resource.ID.Type, nil, tags)
		appendPathOrder(&statement, false)
		rows, err := tx.Query(statement.String(), arguments...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				t.Fatal(err)
			}
			result = append(result, resource.ID.String()+":"+path)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}

	return result
}

// pagedMissing follows query's cursor to its last page and checks that
// every page states the same total.
func pagedMissing(t *testing.T, store *Store, query storage.PathQuery) []string {
	t.Helper()
	var result []string
	var total int64 = -1
	for {
		page, err := store.QueryPaths(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		if total >= 0 && page.Total != total {
			t.Fatalf("total %d, then %d", total, page.Total)
		}
		total = page.Total
		for _, record := range page.Records {
			result = append(result, record.StorageID.String()+":"+record.Path)
		}
		if !page.HasMore {
			break
		}
		last := page.Records[len(page.Records)-1]
		id, _ := last.StorageID.Storage()
		query.AfterStorage, query.AfterPath, query.AfterKey = &id, last.Path, page.LastKey
	}
	if total != int64(len(result)) {
		t.Fatalf("total %d for %d rows", total, len(result))
	}

	return result
}
