// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/observation"
)

// TestObservationRecordSumsTheKnownAllocation records a directory whose
// root's own blocks are not recorded with the space on disk of its other
// entries and one entry left out, one whose only file is empty with its
// measured 0, and an empty one with none known.
func TestObservationRecordSumsTheKnownAllocation(t *testing.T) {
	partial := observationRecord(observation.Result{Kind: observation.KindDirectory, Stats: &observation.Stats{Count: 2, Bytes: 8192, SizeBytes: new(int64(6)), UnmeasuredEntries: 1}})
	if stats := partial.Stats; stats == nil || stats.Count != 2 || stats.AllocatedBytes == nil || *stats.AllocatedBytes != 8192 || stats.UnmeasuredEntries != 1 {
		t.Fatalf("partial allocation = %+v, want 8192 bytes and 1 entry left out", partial.Stats)
	}

	zero := observationRecord(observation.Result{Kind: observation.KindDirectory, Stats: &observation.Stats{Count: 1, SizeBytes: new(int64(0)), UnmeasuredEntries: 1}})
	if stats := zero.Stats; stats == nil || stats.AllocatedBytes == nil || *stats.AllocatedBytes != 0 || stats.UnmeasuredEntries != 1 {
		t.Fatalf("root of one empty file = %+v, want 0 bytes and 1 entry left out", zero.Stats)
	}

	empty := observationRecord(observation.Result{Kind: observation.KindDirectory, Stats: &observation.Stats{SizeBytes: new(int64(0)), UnmeasuredEntries: 1}})
	if stats := empty.Stats; stats == nil || stats.AllocatedBytes != nil || stats.UnmeasuredEntries != 1 {
		t.Fatalf("empty root = %+v, want no allocation and 1 entry left out", empty.Stats)
	}

	unsized := observationRecord(observation.Result{Kind: observation.KindPrefix, Stats: &observation.Stats{Count: 3, Bytes: 6, UnsizedFiles: 1}})
	if stats := unsized.Stats; stats == nil || stats.SizeBytes == nil || *stats.SizeBytes != 6 || stats.UnsizedFiles != 1 {
		t.Fatalf("prefix = %+v, want 6 bytes and 1 file left out", unsized.Stats)
	}
}
