// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

func TestInventoryHandleAttachmentLeavesRefreshGenerationAlone(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "fixture", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture", CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	publishObservation(t, store, id, "", storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{SizeBytes: new(int64(0))},
		ObservedAt: now,
	})
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || before.RefreshGeneration <= 0 {
		t.Fatalf("root generation before attachment = %d, %v; want positive", before.RefreshGeneration, err)
	}

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if bucket, ok := binding.Bucket(); !ok || bucket.Name != "fixture" {
		t.Fatalf("binding = %+v", binding)
	}
	inventory := extid.Payload{0xaa}
	handle := storage.InventoryHandleRecord{Location: "s3://fixtures/run/", PublishedAt: now, ManifestSHA256: strings.Repeat("0", 64), Snapshot: []byte(`{"sealed":"pins"}`)}
	if _, _, err := store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: handle.Location, Snapshot: handle.Snapshot, ImportedAt: now,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
	}); err != nil {
		t.Fatal(err)
	}
	useTestInventory(t, store, id, inventory, handle)

	root, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || root.RefreshGeneration != before.RefreshGeneration {
		t.Fatalf("root generation after attachment = %d, %v; want %d", root.RefreshGeneration, err, before.RefreshGeneration)
	}
	stored, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || stored.Location != handle.Location || string(stored.Snapshot) != string(handle.Snapshot) || !stored.AttachedAt.Equal(inventoryTestTime) {
		t.Fatalf("handle round trip = (%+v, %t, %v)", stored, found, err)
	}

	missing := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	if _, err := store.InventoryAttachmentBinding(ctx, missing); !errors.Is(err, storage.ErrStorageNotFound) {
		t.Fatalf("missing Bucket binding = %v", err)
	}
}
