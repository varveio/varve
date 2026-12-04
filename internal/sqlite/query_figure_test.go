// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestShownAndAllocatedBytes filters and orders the paths of a Filesystem
// and of a Bucket by shown_bytes, the figure each is shown by: a
// Filesystem's space on disk and a Bucket's length; and by
// allocated_bytes, space on disk alone, which a Bucket's path has none
// of. A path without the figure matches no bound and sorts last.
func TestShownAndAllocatedBytes(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Now().UTC()
	disk := testFilesystem(t, store)
	record := storage.BucketRecord{
		ID:           extid.Payload{2},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "archive",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	addTestBucket(t, store, record)
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}

	for _, path := range []struct {
		id        extid.StorageID
		path      string
		kind      observation.Kind
		size      int64
		allocated *int64
	}{
		{disk, "sparse", observation.KindDirectory, 9000, new(int64(4096))},
		{disk, "unknown", observation.KindDirectory, 7000, nil},
		{bucket, "logs/", observation.KindPrefix, 50, nil},
	} {
		if _, err := store.RegisterPath(ctx, path.id, path.path, nil, now); err != nil {
			t.Fatal(err)
		}
		size := path.size
		setObservation(t, store, path.id, path.path, storage.ObservationRecord{
			Kind:     path.kind,
			Coverage: observation.CoverageFull,
			Stats: &storage.StatsRecord{
				Count:          1,
				Bytes:          size,
				SizeBytes:      &size,
				AllocatedBytes: path.allocated,
			},
			ObservedAt: now,
		})
	}

	// Each storage's root is registered too, and never refreshed.
	notRoot := func(path string) bool { return path == "" }
	for _, tc := range []struct {
		field  storage.PathQuerySortField
		filter storage.PathFilter
		sorted []string
		within []string
	}{
		{
			field:  storage.PathQuerySortShownBytes,
			filter: storage.PathFilter{ShownBytes: storage.ByteRange{Given: true, GTE: new(int64(40))}},
			sorted: []string{"logs/", "sparse", "unknown"},
			within: []string{"logs/", "sparse"},
		},
		{
			field:  storage.PathQuerySortAllocatedBytes,
			filter: storage.PathFilter{AllocatedBytes: storage.ByteRange{Given: true, GTE: new(int64(40))}},
			sorted: []string{"sparse", "logs/", "unknown"},
			within: []string{"sparse"},
		},
	} {
		sorted := slices.DeleteFunc(queryRows(t, store, storage.PathQuery{SortField: tc.field}), notRoot)
		if !slices.Equal(sorted, tc.sorted) {
			t.Errorf("by %s = %q, want %q", tc.field, sorted, tc.sorted)
		}
		bounded := queryRows(t, store, storage.PathQuery{Filter: tc.filter})
		if !slices.Equal(bounded, tc.within) {
			t.Errorf("%s ≥ 40 = %q, want %q", tc.field, bounded, tc.within)
		}
	}
}
