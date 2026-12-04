// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestQuerySizeAndObservedAtBoundsOnEverySelectionPath(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	dayAgo := now.Add(-24 * time.Hour)
	weekAgo := now.Add(-7 * 24 * time.Hour)

	for _, path := range []string{"never", "absent", "small", "large", "partial", "file.bin"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, weekAgo); err != nil {
			t.Fatal(err)
		}
	}
	setObservation(t, store, id, "absent", storage.ObservationRecord{
		Kind: observation.KindAbsent, Coverage: observation.CoverageFull, ObservedAt: now,
	})
	setObservation(t, store, id, "small", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: filesystemStats(1, 10, nil), ObservedAt: weekAgo,
	})
	setObservation(t, store, id, "large", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: filesystemStats(3, 1000, nil), ObservedAt: now,
	})
	setObservation(t, store, id, "partial", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated, Stats: filesystemStats(2, 500, nil), ObservedAt: dayAgo,
	})
	// A file's size is its exact bytes; it has no inclusive stats.
	setObservation(t, store, id, "file.bin", storage.ObservationRecord{
		Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: fileFacts(200), ObservedAt: dayAgo,
	})

	bytes := func(value int64) *int64 { return &value }
	instant := func(value time.Time) *time.Time { return &value }

	for _, test := range []struct {
		name   string
		filter storage.PathFilter
		want   []string
	}{
		// Never-refreshed rows, including the root, and absent rows have no size.
		{name: "at least 200 bytes", filter: storage.PathFilter{Size: storage.ByteRange{GTE: bytes(200), Given: true}}, want: []string{"file.bin", "large", "partial"}},
		{name: "under 200 bytes", filter: storage.PathFilter{Size: storage.ByteRange{LT: bytes(200), Given: true}}, want: []string{"small"}},
		{name: "size range", filter: storage.PathFilter{Size: storage.ByteRange{GTE: bytes(10), LT: bytes(501), Given: true}}, want: []string{"file.bin", "small"}},
		// Absent rows were refreshed, so they carry a refresh time.
		{name: "refreshed since a day ago", filter: storage.PathFilter{ObservedAt: storage.TimeRange{GTE: instant(dayAgo), Given: true}}, want: []string{"absent", "file.bin", "large", "partial"}},
		{name: "refreshed before a day ago", filter: storage.PathFilter{ObservedAt: storage.TimeRange{LT: instant(dayAgo), Given: true}}, want: []string{"small"}},
		{name: "with registration time", filter: storage.PathFilter{
			Size:         storage.ByteRange{GTE: bytes(1), Given: true},
			ObservedAt:   storage.TimeRange{LT: instant(now), Given: true},
			RegisteredAt: storage.TimeRange{GTE: instant(weekAgo), Given: true},
		}, want: []string{"file.bin", "partial", "small"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := queryRows(t, store, storage.PathQuery{Filter: test.filter}); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("path order = %q, want %q", got, test.want)
			}
			for _, field := range []storage.PathQuerySortField{storage.PathQuerySortSize, storage.PathQuerySortObservedAt, storage.PathQuerySortRegisteredAt} {
				descending := test.filter
				descending.Descending = true
				got := queryRows(t, store, storage.PathQuery{Filter: descending, SortField: field})
				slices.Sort(got)
				if !reflect.DeepEqual(got, test.want) {
					t.Fatalf("%s sort rows = %q, want %q", field, got, test.want)
				}
			}
		})
	}

	// Paging one row at a time walks the same filtered population.
	filter := storage.PathFilter{Size: storage.ByteRange{GTE: bytes(200), Given: true}, Descending: true}
	paged := rowPaths(queryPages(t, store, storage.PathQuery{Filter: filter, SortField: storage.PathQuerySortSize}, 1, 3))
	if want := []string{"large", "partial", "file.bin"}; !reflect.DeepEqual(paged, want) {
		t.Fatalf("paged rows = %q, want %q", paged, want)
	}
}
