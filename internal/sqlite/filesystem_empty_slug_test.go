// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestAnEmptyStoredSlugReadsAsNone reads and updates a Filesystem whose
// row holds an empty slug, as an update that removed a slug once wrote.
func TestAnEmptyStoredSlugReadsAsNone(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	id := testFilesystem(t, store)
	if _, err := store.db.Exec(`UPDATE storage_resources SET slug = '' WHERE storage_id = ?`, id.Payload[:]); err != nil {
		t.Fatal(err)
	}

	record, err := store.GetFilesystemByID(ctx, id.Payload)
	if err != nil || record.Slug != nil {
		t.Fatalf("the Filesystem = (slug %v, %v), want it read with no slug", record.Slug, err)
	}
	described := func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Description = new("scratch")
		return current, nil
	}
	if _, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, time.Now(), described, storage.UpdateStorageOptions{}); err != nil {
		t.Fatalf("an update of it = %v, want it written", err)
	}
}
