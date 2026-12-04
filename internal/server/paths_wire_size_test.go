// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestObservationWithUnknownLength maps an observation whose listing
// recorded space on disk and no length, for a file and for a directory
// holding one such file. The contract keeps the facts with a null
// size_bytes beside the known allocated_bytes; it is not an INTERNAL error.
func TestObservationWithUnknownLength(t *testing.T) {
	allocated := int64(4096)
	observed := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	stats := &storage.StatsRecord{Count: 1, Bytes: allocated, AllocatedBytes: &allocated}

	t.Run("file", func(t *testing.T) {
		record := &storage.ObservationRecord{
			Kind:       observation.KindFile,
			Coverage:   observation.CoverageFull,
			Exact:      &storage.ExactRecord{Bytes: allocated, AllocatedBytes: &allocated},
			Stats:      stats,
			ObservedAt: observed,
			Source:     storage.ObservationSourceLive,
		}

		observation, err := observationFromRecord(record)
		if err != nil {
			t.Fatalf("observationFromRecord: %v", err)
		}
		entry := observation.Entry
		if entry == nil || entry.SizeBytes != nil || entry.AllocatedBytes == nil || *entry.AllocatedBytes != allocated {
			t.Fatalf("entry = %+v, want size_bytes null and allocated_bytes %d", entry, allocated)
		}
		subtree := observation.Subtree
		if subtree == nil || subtree.FileCount != 1 || subtree.SizeBytes != nil || subtree.AllocatedBytes == nil || *subtree.AllocatedBytes != allocated {
			t.Fatalf("subtree = %+v, want one file, size_bytes null and allocated_bytes %d", subtree, allocated)
		}
	})

	t.Run("directory", func(t *testing.T) {
		record := &storage.ObservationRecord{
			Kind:       observation.KindDirectory,
			Coverage:   observation.CoverageFull,
			Stats:      stats,
			ObservedAt: observed,
			Source:     storage.ObservationSourceLive,
		}

		observation, err := observationFromRecord(record)
		if err != nil {
			t.Fatalf("observationFromRecord: %v", err)
		}
		if observation.Entry != nil {
			t.Fatalf("entry = %+v, want none for a directory", observation.Entry)
		}
		subtree := observation.Subtree
		if subtree == nil || subtree.FileCount != 1 || subtree.SizeBytes != nil || subtree.AllocatedBytes == nil || *subtree.AllocatedBytes != allocated {
			t.Fatalf("subtree = %+v, want one file, size_bytes null and allocated_bytes %d", subtree, allocated)
		}
		if observation.Exclusions == nil {
			t.Fatal("exclusions missing beside the subtree")
		}
	})
}
