// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// setObservation publishes observation as a live refresh of the
// registered path at path.
func setObservation(t *testing.T, store *Store, id extid.StorageID, path string, observation storage.ObservationRecord) {
	t.Helper()
	observation.Source = storage.ObservationSourceLive
	publishObservation(t, store, id, path, observation)
}

// publishObservation publishes observation of the registered path at path
// through the settlement every refresh publisher shares (writePathRefresh),
// as a read of path that found it there and speaks for nothing under it,
// and fails unless it was written. It skips the fence of the inventory in
// use, so that a test can seed an observation of any inventory.
func publishObservation(t *testing.T, store *Store, id extid.StorageID, path string, observation storage.ObservationRecord) {
	t.Helper()
	ctx := context.Background()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := writePathRefresh(ctx, sqlcgen.New(tx), id, observationRead(id, path, observation))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if result.UpdatedCount != 1 {
		t.Fatalf("publication of %q = %+v, want it written", path, result)
	}
}

// observationRead is a read of path that found observation there and
// speaks for nothing under it.
func observationRead(id extid.StorageID, path string, observation storage.ObservationRecord) storage.PathRead {
	return storage.PathRead{
		StorageID:   id,
		Path:        path,
		Source:      observation.Source,
		InventoryID: observation.InventoryID,
		Run:         observation.Run,
		FromReport:  observation.FromReport,
		BeganAt:     observation.ObservedAt,
		EndedAt:     observation.ObservedAt,
		LeftOut:     true,
		Found:       map[string]storage.ObservationRecord{path: observation},
	}
}

func filesystemStats(count, bytes int64, modifiedAt *time.Time) *storage.StatsRecord {
	return &storage.StatsRecord{
		Count:          count,
		Bytes:          bytes,
		SizeBytes:      &bytes,
		AllocatedBytes: &bytes,
		ModifiedAt:     modifiedAt,
	}
}

func fileFacts(bytes int64) *storage.ExactRecord {
	return &storage.ExactRecord{Bytes: bytes, SizeBytes: &bytes, AllocatedBytes: &bytes}
}
