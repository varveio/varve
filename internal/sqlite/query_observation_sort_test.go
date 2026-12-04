// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryObservationSortsFollowKindWithNullsLastAcrossPages(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	registered := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	id := createRegisteredAtFilesystem(t, store, 51, "observed", registered)
	for _, path := range []string{"big-dir", "small-file", "stale-link", "never", "gone", "tie-a", "tie-b"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, registered); err != nil {
			t.Fatal(err)
		}
	}

	observe := func(path, kind string, exactBytes, statsCount, statsBytes any, observedAt time.Time) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET
  kind = ?,
  coverage = 'full',
  observation_source = 'live',
  entry_size_bytes = ?,
  entry_allocated_bytes = ?,
  subtree_file_count = ?,
  subtree_size_bytes = ?,
  subtree_allocated_bytes = ?,
  observed_at = ?,
  permission_denied_count = 0,
  nested_mount_count = 0,
  symlink_count = 0,
  over_budget_count = 0,
  io_error_count = 0
WHERE path = ?`, kind, exactBytes, exactBytes, statsCount, statsBytes, statsBytes, formatTime(observedAt), path); err != nil {
			t.Fatal(err)
		}
	}
	observe("big-dir", "directory", nil, 40, 9000, registered.Add(1*time.Hour))
	observe("small-file", "file", 70, nil, nil, registered.Add(2*time.Hour))
	observe("stale-link", "symlink", nil, nil, nil, registered.Add(3*time.Hour))
	observe("gone", "absent", nil, nil, nil, registered.Add(4*time.Hour))
	observe("tie-a", "directory", nil, 5, 500, registered.Add(5*time.Hour))
	observe("tie-b", "directory", nil, 5, 500, registered.Add(5*time.Hour))
	observe("", "directory", nil, 50, 9570, registered.Add(6*time.Hour))

	tests := []struct {
		field      storage.PathQuerySortField
		descending bool
		want       []string
	}{
		{storage.PathQuerySortSize, true, []string{"", "big-dir", "tie-a", "tie-b", "small-file", "gone", "never", "stale-link"}},
		{storage.PathQuerySortSize, false, []string{"small-file", "tie-a", "tie-b", "big-dir", "", "gone", "never", "stale-link"}},
		{storage.PathQuerySortStatsCount, true, []string{"", "big-dir", "tie-a", "tie-b", "gone", "never", "small-file", "stale-link"}},
		{storage.PathQuerySortObservedAt, true, []string{"", "tie-a", "tie-b", "gone", "stale-link", "small-file", "big-dir", "never"}},
		{storage.PathQuerySortObservedAt, false, []string{"big-dir", "small-file", "stale-link", "gone", "tie-a", "tie-b", "", "never"}},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s-descending-%v", test.field, test.descending), func(t *testing.T) {
			query := storage.PathQuery{Filter: storage.PathFilter{Descending: test.descending}, SortField: test.field}
			if got := rowPaths(queryPages(t, store, query, 1, len(test.want))); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("paged items = %q, want %q", got, test.want)
			}
		})
	}
}

func TestQueryObservedAtOrdersSubsecondTimesChronologically(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	id := createRegisteredAtFilesystem(t, store, 61, "subsecond", base)
	for path, observedAt := range map[string]time.Time{
		"whole":    base,
		"half":     base.Add(500 * time.Millisecond),
		"next":     base.Add(time.Nanosecond),
		"earliest": base.Add(-time.Millisecond),
	} {
		if _, err := store.RegisterPath(ctx, id, path, nil, base); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET
  kind = 'directory',
  coverage = 'full',
  observation_source = 'live',
  subtree_file_count = 0,
  subtree_size_bytes = 0,
  subtree_allocated_bytes = 0,
  observed_at = ?,
  permission_denied_count = 0,
  nested_mount_count = 0,
  symlink_count = 0,
  over_budget_count = 0,
  io_error_count = 0
WHERE path = ?`, formatTime(observedAt), path); err != nil {
			t.Fatal(err)
		}
	}

	query := storage.PathQuery{SortField: storage.PathQuerySortObservedAt}
	got := rowPaths(queryPages(t, store, query, 1, 5))

	want := []string{"earliest", "whole", "next", "half", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("observed_at ascending = %q, want %q", got, want)
	}
}

func TestQueryValueSortTagFilterMatchesPathSortPopulation(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	filesystem := createRegisteredAtFilesystem(t, store, 71, "tagged", now)
	bucketRecord := storage.BucketRecord{ID: extid.Payload{72}, Slug: "tagged-bucket", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "tagged-bucket", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, bucketRecord)
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucketRecord.ID}}

	tag := func(id extid.StorageID, path string, tags map[string]string) {
		t.Helper()
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
		if len(tags) > 0 {
			if _, err := store.PatchTags(ctx, id.Owner(), path, tags, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	tag(filesystem, "", map[string]string{"project": "root"})
	tag(filesystem, "runs", map[string]string{"project": "alpha", "kind": "dataset"})
	tag(filesystem, "runs/one", nil)
	tag(filesystem, "runs/one/override", map[string]string{"project": "beta"})
	tag(filesystem, "runs-sibling", nil)
	tag(bucket, "logs/", map[string]string{"project": "alpha"})
	tag(bucket, "logs/2026/a.json", nil)
	tag(bucket, "logs-not-child", nil)
	tag(bucket, "logs/raw", map[string]string{"kind": "dataset"})
	tag(bucket, "data", map[string]string{"project": "alpha"})
	tag(bucket, "database.csv", nil)

	paths := func(query storage.PathQuery) []string {
		t.Helper()
		got := rowIdentities(queryRecords(t, store, query))
		sort.Strings(got)
		return got
	}
	runs := "runs"
	for _, query := range []storage.PathQuery{
		{Tags: map[string][]string{"project": {"alpha"}}},
		{Tags: map[string][]string{"project": {"alpha", "beta"}, "kind": {"dataset"}}},
		{Tags: map[string][]string{"project": {"root"}}},
		{Tags: map[string][]string{"project": {"alpha"}}, Filter: storage.PathFilter{Path: &runs, StorageIDs: []extid.StorageID{filesystem}}},
	} {
		want := paths(query)
		bySize := query
		bySize.SortField = storage.PathQuerySortSize
		bySize.Filter.Descending = true
		got := paths(bySize)
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("query %+v: value-sort population = %q, path-sort population = %q", query, got, want)
		}
	}
}
