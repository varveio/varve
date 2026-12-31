// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// TestHowLongAnAnalysisIsKept starts an analysis after others that ended some
// time before. It is the last one, and those that ended over ten minutes before
// it, or before the newest sixteen, are forgotten.
func TestHowLongAnAnalysisIsKept(t *testing.T) {
	now := time.Date(2026, 11, 26, 9, 18, 40, 0, time.UTC)
	storage := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	id := func(n int) extid.Payload { return extid.Payload{byte(n)} }
	for _, test := range []struct {
		name string
		// ended is how long before the start each of the others ended.
		ended []time.Duration
		// first is the first of them that is kept.
		first int
	}{
		{"the first of the storage", nil, 0},
		{"one that ended just now", []time.Duration{0}, 0},
		{"one that ended ten minutes ago, and one a moment longer", []time.Duration{10*time.Minute + time.Microsecond, 10 * time.Minute}, 1},
		{"twenty that ended just now", slices.Repeat([]time.Duration{time.Second}, 20), 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			var analyses inventoryAnalyses
			want := []extid.Payload{}
			for n, before := range test.ended {
				ended := &AnalysisState{ID: id(n), Status: InventoryCompleted, StartedAt: now.Add(-time.Hour), endedAt: now.Add(-before)}
				if analyses.kept == nil {
					analyses.kept = map[extid.StorageID][]*AnalysisState{}
				}
				analyses.kept[storage] = append(analyses.kept[storage], ended)
				if n >= test.first {
					want = append(want, ended.ID)
				}
			}
			started := &AnalysisState{ID: id(99), Status: InventoryRunning, StartedAt: now}
			analyses.start(storage, started)
			got := []extid.Payload{}
			for _, state := range analyses.kept[storage] {
				got = append(got, state.ID)
			}
			if want = append(want, started.ID); !slices.Equal(got, want) || analyses.last(storage) != started {
				t.Errorf("the analyses kept are %v, want %v", got, want)
			}
		})
	}
}
