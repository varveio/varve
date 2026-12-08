// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// BenchmarkQueryPathsConditions reads a page, and the groups of a key, of
// a record of 50,000 paths by a query SQL matches alone, by one matched
// in Go on a tag, and by one matched in Go on a fact or a tag.
func BenchmarkQueryPathsConditions(b *testing.B) {
	fixture := queryBenchmarkFixture{records: 50_000, tagsPerKey: 500, keys: 1, depth: 3, placement: nearRoot, selectivity: tenPercent}
	store, ids := newQueryBenchmarkStore(b, fixture)
	defer store.Close()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct{ name, query string }{
		{"sql_only", "registered:>=2026-01-01"},
		{"tag_wildcard", "cohort0:sel*"},
		{"fact_or_tag", "registered:<2026-01-01 OR cohort0:selected"},
	} {
		query, err := pathquery.Parse(test.query, now)
		if err != nil {
			b.Fatal(err)
		}
		filter := memberFilter(query)
		filter.StorageIDs = ids
		if query.Condition != nil {
			filter.Condition = query.Condition
		}

		b.Run(test.name+"/page", func(b *testing.B) {
			benchmarkPathQuery(b, store, storage.PathQuery{Filter: filter, Limit: 50})
		})
		b.Run(test.name+"/groups", func(b *testing.B) {
			benchmarkPathQuery(b, store, storage.PathQuery{Filter: filter, GroupKeys: []string{"cohort0"}, GroupRecordOnly: true, SkipItems: true})
		})
	}
}
