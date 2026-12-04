// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestListRegistrationsForPathsPreservesSparseState(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	ctx := context.Background()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for _, path := range []string{"observed", "metadata"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SetDescription(ctx, id.Owner(), "observed", "kept", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, id, "metadata", map[string]storage.AttributeValue{"sample": "value", "count": 3}, now); err != nil {
		t.Fatal(err)
	}
	setObservation(t, store, id, "observed", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageFull,
		Stats: filesystemStats(2, 9, &now), ObservedAt: now,
	})

	batched, err := store.ListRegistrationsForPaths(ctx, id, []string{"absent", "metadata", "observed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(batched) != 2 {
		t.Fatalf("got %d retained rows, want 2", len(batched))
	}
	for _, row := range batched {
		individual, err := store.GetRegisteredPath(ctx, id.Owner(), row.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(row, individual) {
			t.Fatalf("batched %q = %#v, individual = %#v", row.Path, row, individual)
		}
	}
}

func TestListRegistrationsForPathsAfterOpenRead(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	id := testFilesystem(t, writer)

	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead() = (%v, %v)", exists, err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	rows, err := reader.ListRegistrationsForPaths(ctx, id, []string{""})
	if err != nil || len(rows) != 1 || rows[0].Path != "" {
		t.Fatalf("reader registration rows = (%#v, %v)", rows, err)
	}
}
