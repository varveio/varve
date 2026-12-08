// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestSortedPageKeepsItsMatches reads the rows a sorted query matches in
// Go once: its page states their total and keeps them for the attribute
// keys, so QueryPaths does not match the candidates again, and a query
// that matches nothing keeps none.
func TestSortedPageKeepsItsMatches(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, path := range []string{"a", "a/b", "c"} {
		if _, err := store.RegisterPath(ctx, filesystem, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.PatchTags(ctx, filesystem.Owner(), "a", map[string]string{"project": "atlas"}, now); err != nil {
		t.Fatal(err)
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	resources, err := selectedStorages(ctx, tx, storage.PathFilter{})
	if err != nil {
		t.Fatal(err)
	}

	for _, sort := range []storage.PathQuerySortField{storage.PathQuerySortSize, storage.PathQuerySortTag} {
		for _, test := range []struct {
			value string
			want  []string
		}{
			{"atlas", []string{"a", "a/b"}},
			{"none", []string{}},
		} {
			request := storage.PathQuery{
				Tags:              map[string][]string{"project": {test.value}},
				Limit:             1,
				SortField:         sort,
				SortKey:           "project",
				ListAttributeKeys: true,
			}
			page, err := selectPage(ctx, tx, resources, request, false)
			if err != nil {
				t.Fatal(err)
			}
			if page.Matched == nil {
				t.Fatalf("sort %s, project:%s: the page kept no matches", sort, test.value)
			}
			matched := make([]string, len(page.Matched))
			for index, pair := range page.Matched {
				matched[index] = pair.Path
			}
			if !slices.Equal(matched, test.want) || page.Total != int64(len(test.want)) || len(page.Pairs) != min(1, len(test.want)) || page.HasMore != (len(test.want) > 1) {
				t.Errorf("sort %s, project:%s: matched %q, total %d, page %v, more %v; want %q", sort, test.value, matched, page.Total, page.Pairs, page.HasMore, test.want)
			}
		}
	}
}
