// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestBucketAncestorMatchesWholeComponents checks that every reader of an
// ancestor in a Bucket keeps the same paths: listPaths in path order and in
// a value order, and queryPaths. runs0, the first key past every key that
// begins with runs/, is not under it. A _ or % in the ancestor is a
// character like any other.
func TestBucketAncestorMatchesWholeComponents(t *testing.T) {
	store, id := childrenFixture(t, extid.Bucket, []string{"run", "run/", "run/42", "runs", "runs/", "runs/42", "runs0", "a_/b", "ax/b", "a%/c"})
	for _, test := range []struct {
		ancestor string
		want     []string
	}{
		{"run", []string{"run", "run/", "run/42"}},
		{"runs/", []string{"runs/", "runs/42"}},
		{"a_", []string{"a_/b"}},
		{"a%", []string{"a%/c"}},
	} {
		for _, sort := range []storage.PathSort{storage.PathSortPath, storage.PathSortSizeBytes} {
			page, err := store.ListPaths(t.Context(), storage.PathList{Storage: id, Ancestor: test.ancestor, Sort: sort, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if got := sortedPaths(page.Records); !slices.Equal(got, test.want) || page.Total != int64(len(test.want)) {
				t.Errorf("listPaths %q by %s = %q, total %d; want %q", test.ancestor, sort, got, page.Total, test.want)
			}
		}

		result, err := store.QueryPaths(t.Context(), storage.PathQuery{
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Ancestor: &test.ancestor},
			Limit:  10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := sortedPaths(result.Records); !slices.Equal(got, test.want) || result.Total != int64(len(test.want)) {
			t.Errorf("queryPaths %q = %q, total %d; want %q", test.ancestor, got, result.Total, test.want)
		}
	}
}

func sortedPaths(records []storage.PathRecord) []string {
	paths := make([]string, 0, len(records))
	for _, record := range records {
		paths = append(paths, record.Path)
	}
	slices.Sort(paths)

	return paths
}
