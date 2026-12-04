// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestExternalInventoryIsRecordedOnceForOneListing(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)

	count := int64(3)
	row := storage.ExternalInventory{
		ID:         extid.Payload{0xe1, 1},
		StorageID:  bucket,
		Location:   "gs://listings/archive/",
		ImportedAt: inventoryTestTime,
		Snapshot:   []byte("pins"),
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &count,
			SizeBytes:         &count,
			ListingStartedAt:  &inventoryTestTime,
			ListingFinishedAt: inventoryTestTime,
			ManifestSHA256:    strings.Repeat("c", 64),
		},
	}
	first, created, err := store.InsertExternalInventory(ctx, row)
	if err != nil || !created || first.Status != storage.InventoryCompleted || first.Ownership != storage.InventoryExternal || first.InUse {
		t.Fatalf("first insert = (%+v, %t, %v)", first, created, err)
	}

	// The same listing again, as a concurrent import would record it,
	// writes nothing and answers the first.
	again := row
	again.ID = extid.Payload{0xe1, 2}
	second, created, err := store.InsertExternalInventory(ctx, again)
	if err != nil || created || second.ID != first.ID {
		t.Fatalf("second insert = (%+v, %t, %v)", second, created, err)
	}
	if _, err := store.GetInventoryRecord(ctx, again.ID); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("the second row: %v", err)
	}

	found, ok, err := store.FindExternalInventory(ctx, bucket, row.Location, row.Result.ManifestSHA256)
	if err != nil || !ok || found.ID != first.ID {
		t.Fatalf("find = (%+v, %t, %v)", found, ok, err)
	}
	if _, ok, err := store.FindExternalInventory(ctx, bucket, row.Location, strings.Repeat("d", 64)); err != nil || ok {
		t.Fatalf("find another manifest = (%t, %v)", ok, err)
	}
}

func TestExternalInventoryKeepsItsPrefixWithoutUse(t *testing.T) {
	store := testStore(t)
	row := storage.ExternalInventory{
		ID:          extid.Payload{0xe1, 1},
		StorageID:   testInventoryBucket(t, store, 1),
		Location:    "gs://listings/archive-lab/",
		ImportedAt:  inventoryTestTime,
		ScopePrefix: "lab/",
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         new(int64(0)),
			SizeBytes:         new(int64(0)),
			ListingStartedAt:  &inventoryTestTime,
			ListingFinishedAt: inventoryTestTime,
			ManifestSHA256:    strings.Repeat("c", 64),
		},
	}
	if _, created, err := store.InsertExternalInventory(t.Context(), row); err != nil || !created {
		t.Fatalf("insert created = %t, error = %v", created, err)
	}
	got, err := store.GetInventoryRecord(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ScopePrefix == nil || *got.ScopePrefix != row.ScopePrefix || got.InUse {
		t.Fatalf("recorded scope = %v, in use = %t; want lab/ and not in use", got.ScopePrefix, got.InUse)
	}
}
