// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestSizeFilterMatchesPartlyMeasuredPath(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Now().UTC()

	for _, coverage := range []observation.Coverage{observation.CoverageFull, observation.CoverageTruncated} {
		path := string(coverage)
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
		setObservation(t, store, id, path, storage.ObservationRecord{
			Kind: observation.KindDirectory, Coverage: coverage, Stats: filesystemStats(5, 28, nil), ObservedAt: now,
		})
	}

	upper := storage.ByteRange{Given: true, LT: new(int64(100))}
	lower := storage.ByteRange{Given: true, GTE: new(int64(28))}
	for _, test := range []struct {
		name   string
		filter storage.PathFilter
		want   []string
	}{
		{"Size.LT", storage.PathFilter{Size: upper}, []string{"full"}},
		{"SizeBytes.LT", storage.PathFilter{SizeBytes: upper}, []string{"full", "truncated"}},
		{"Size.GTE", storage.PathFilter{Size: lower}, []string{"full", "truncated"}},
		{"SizeBytes.GTE", storage.PathFilter{SizeBytes: lower}, []string{"full", "truncated"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := store.QueryPaths(ctx, storage.PathQuery{Filter: test.filter, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}

			var paths []string
			for _, record := range result.Records {
				paths = append(paths, record.Path)
			}
			if !slices.Equal(paths, test.want) || result.Total != int64(len(test.want)) {
				t.Fatalf("paths = %q, total = %d; want %q, total = %d", paths, result.Total, test.want, len(test.want))
			}
		})
	}
}
