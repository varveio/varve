// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryModifiedAtFollowsKindWithNullsUnknown(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	id := createRegisteredAtFilesystem(t, store, 71, "modified", base)
	for _, path := range []string{"never", "gone", "link", "old-dir", "new-dir", "half-dir", "file.bin", "unknown-dir", "tie-a", "tie-b"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, base); err != nil {
			t.Fatal(err)
		}
	}
	bucket := storage.BucketRecord{
		ID:           extid.Payload{72},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "archive",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		CreatedAt:    base,
		UpdatedAt:    base,
	}
	addTestBucket(t, store, bucket)
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}
	for _, path := range []string{"both/", "obj", "pfx/"} {
		if _, err := store.RegisterPath(ctx, bucketID, path, nil, base); err != nil {
			t.Fatal(err)
		}
	}

	observe := func(path, kind string, exactBytes, exactModified, statsCount, statsBytes, statsModified any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET
  kind = ?1,
  coverage = 'full',
  observation_source = 'live',
  entry_size_bytes = ?2,
  entry_allocated_bytes = CASE WHEN ?1 = 'file' THEN ?2 END,
  entry_last_modified_at = ?3,
  subtree_file_count = ?4,
  subtree_size_bytes = ?5,
  subtree_allocated_bytes = CASE WHEN ?1 = 'directory' THEN ?5 END,
  subtree_last_modified_at = ?6,
  observed_at = ?7,
  permission_denied_count = 0,
  nested_mount_count = 0,
  symlink_count = 0,
  over_budget_count = 0,
  io_error_count = 0
WHERE path = ?8`, kind, exactBytes, exactModified, statsCount, statsBytes, statsModified, formatTime(base), path); err != nil {
			t.Fatal(err)
		}
	}
	at := func(value time.Time) string { return formatTime(value) }
	observe("gone", "absent", nil, nil, nil, nil, nil)
	observe("link", "symlink", nil, nil, nil, nil, nil)
	observe("old-dir", "directory", nil, nil, 4, 400, at(base.Add(-30*day)))
	observe("new-dir", "directory", nil, nil, 1, 100, at(base))
	observe("half-dir", "directory", nil, nil, 1, 100, at(base.Add(500*time.Millisecond)))
	observe("file.bin", "file", 10, at(base.Add(-10*day)), nil, nil, nil)
	// An object-and-prefix row uses its inclusive stats time, not its exact
	// object's newer time.
	observe("both/", "object_and_prefix", 10, at(base.Add(time.Hour)), 2, 20, at(base.Add(-20*day)))
	observe("obj", "object", 10, at(base.Add(-12*day)), nil, nil, nil)
	observe("pfx/", "prefix", nil, nil, 1, 10, at(base.Add(-5*day)))
	// Equal times break ties by path in both directions.
	observe("tie-a", "directory", nil, nil, 1, 100, at(base.Add(-2*day)))
	observe("tie-b", "directory", nil, nil, 1, 100, at(base.Add(-2*day)))
	// A covered object without a source time leaves the aggregate unknown.
	observe("unknown-dir", "directory", nil, nil, 3, 300, nil)

	instant := func(value time.Time) *time.Time { return &value }
	// Null modification times sort last: the never-refreshed Bucket and
	// Filesystem roots, then absent, symlink, never-refreshed, and unknown rows.
	nulls := []string{"", "", "gone", "link", "never", "unknown-dir"}

	for _, test := range []struct {
		name       string
		filter     storage.PathFilter
		descending bool
		want       []string
	}{
		{name: "ascending", want: append([]string{"old-dir", "both/", "obj", "file.bin", "pfx/", "tie-a", "tie-b", "new-dir", "half-dir"}, nulls...)},
		{name: "descending", descending: true, want: append([]string{"half-dir", "new-dir", "tie-a", "tie-b", "pfx/", "file.bin", "obj", "both/", "old-dir"}, nulls...)},
		{name: "modified before 15 days ago", filter: storage.PathFilter{ModifiedAt: storage.TimeRange{LT: instant(base.Add(-15 * day)), Given: true}}, want: []string{"old-dir", "both/"}},
		{name: "modified since base", filter: storage.PathFilter{ModifiedAt: storage.TimeRange{GTE: instant(base), Given: true}}, want: []string{"new-dir", "half-dir"}},
		{name: "modified range", filter: storage.PathFilter{ModifiedAt: storage.TimeRange{GTE: instant(base.Add(-20 * day)), LT: instant(base), Given: true}}, descending: true, want: []string{"tie-a", "tie-b", "pfx/", "file.bin", "obj", "both/"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			filter := test.filter
			filter.Descending = test.descending
			query := storage.PathQuery{Filter: filter, SortField: storage.PathQuerySortModifiedAt}
			got := rowPaths(queryPages(t, store, query, 1, len(test.want)))

			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("paged items = %q, want %q", got, test.want)
			}
		})
	}

	// The bound applies on every other selection path: default order and a
	// tag-filtered query.
	for _, path := range []string{"old-dir", "new-dir"} {
		if _, err := store.PatchTags(ctx, id.Owner(), path, map[string]string{"project": "alpha"}, base); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.PatchTags(ctx, bucketID.Owner(), "both/", map[string]string{"project": "alpha"}, base); err != nil {
		t.Fatal(err)
	}
	old := storage.PathFilter{ModifiedAt: storage.TimeRange{LT: instant(base.Add(-15 * day)), Given: true}}
	for name, query := range map[string]storage.PathQuery{
		"default order": {Filter: old},
		"tag filtered":  {Filter: old, Tags: map[string][]string{"project": {"alpha"}}},
	} {
		if got, want := queryRows(t, store, query), []string{"both/", "old-dir"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s items = %q, want %q", name, got, want)
		}
	}
}
