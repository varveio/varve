// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestQueryPathsSortsByTag orders the matching rows of a Bucket and a
// Filesystem by their effective value of a tag, numbers first by value,
// a row with none last in either direction, ties by storage ID and path,
// and pages through them by cursor. The root of each storage is
// registered, with no value.
func TestQueryPathsSortsByTag(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	bucket := addTestBucket(t, store, storage.BucketRecord{
		ID: extid.Payload{95}, Slug: "sorted", Provider: storage.BucketProviderS3, Namespace: "aws",
		Name: "sorted", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false),
		CreatedAt: now, UpdatedAt: now,
	})
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}
	names := strings.NewReplacer(filesystem.String()+":", "fs:", bucketID.String()+":", "bk:")
	for _, row := range []struct {
		id         extid.StorageID
		path, tags string
	}{
		{filesystem, "a", "16"}, {filesystem, "a/b", ""}, {filesystem, "c", "2"}, {filesystem, "d", "-"},
		{filesystem, "e", "x"}, {filesystem, "f", "2.0"}, {bucketID, "p/", "2"}, {bucketID, "q", "-"},
	} {
		var tags map[string]string
		if row.tags != "" && row.tags != "-" {
			tags = map[string]string{"threads": row.tags}
		}
		if _, err := store.RegisterPath(ctx, row.id, row.path, tags, now); err != nil {
			t.Fatal(err)
		}
	}

	order := func(query storage.PathQuery) string {
		t.Helper()
		query.SortField, query.SortKey = storage.PathQuerySortTag, "threads"
		return names.Replace(strings.Join(rowIdentities(queryRecords(t, store, query)), ","))
	}
	for descending, want := range map[bool]string{
		false: "bk:p/,fs:c,fs:f,fs:a,fs:a/b,fs:e,bk:,bk:q,fs:,fs:d",
		true:  "fs:e,fs:a,fs:a/b,fs:f,bk:p/,fs:c,bk:,bk:q,fs:,fs:d",
	} {
		if got := order(storage.PathQuery{Filter: storage.PathFilter{Descending: descending}}); got != want {
			t.Errorf("descending %t = %s, want %s", descending, got, want)
		}

		var pages []string
		query := storage.PathQuery{Filter: storage.PathFilter{Descending: descending}, SortField: storage.PathQuerySortTag, SortKey: "threads", Limit: 3}
		for range 4 {
			result, err := store.QueryPaths(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			if result.Total != 10 {
				t.Fatalf("total = %d, want 10", result.Total)
			}
			for _, record := range result.Records {
				pages = append(pages, names.Replace(record.StorageID.String()+":"+record.Path))
			}
			if !result.HasMore {
				break
			}
			last := result.Records[len(result.Records)-1]
			after, _ := last.StorageID.Storage()
			query.AfterStorage, query.AfterPath, query.AfterKey = &after, last.Path, result.LastKey
		}
		if got := strings.Join(pages, ","); got != want {
			t.Errorf("descending %t by pages = %s, want %s", descending, got, want)
		}
	}

	if got := order(storage.PathQuery{Filter: storage.PathFilter{Path: new("a")}}); got != "fs:a,fs:a/b" {
		t.Errorf("under a = %s, want the inherited value", got)
	}
	if got := order(storage.PathQuery{Tags: map[string][]string{"threads": {"2"}}}); got != "bk:p/,fs:c" {
		t.Errorf("threads:2 = %s", got)
	}
	if got := order(storage.PathQuery{Filter: storage.PathFilter{TagsMissing: []string{"threads"}}}); !slices.Equal(strings.Split(got, ","), []string{"bk:", "bk:q", "fs:", "fs:d"}) {
		t.Errorf("-threads:* = %s", got)
	}
}
