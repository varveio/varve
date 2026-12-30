// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestAutomaticScopedUseKeepsWholeListingSelectedBeforePublication(t *testing.T) {
	ctx := t.Context()
	record := newUseRecord(t)
	ended := useBegan.Add(time.Minute)
	whole := record.completed(t, 0xe1, ended)
	scoped := storage.ExternalInventory{
		ID:          extid.Payload{0xe2, 1},
		StorageID:   record.bucket,
		Location:    "gs://listings/lab/",
		ScopePrefix: "lab/",
		ImportedAt:  ended,
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			ListingStartedAt:  &useBegan,
			FileCount:         new(int64(0)),
			ListingFinishedAt: ended,
			ManifestSHA256:    strings.Repeat("a", 64),
		},
	}
	if _, created, err := record.store.InsertExternalInventory(ctx, scoped); err != nil || !created {
		t.Fatalf("record scoped listing: created = %t, error = %v", created, err)
	}
	refusal := storage.InventoryError{
		Code:    "INVENTORY_NOT_USABLE",
		Details: map[string]any{"reason": storage.UseRefusedUnreadable},
	}
	if err := record.store.RecordInventoryUseRefusal(ctx, scoped.ID, refusal); err != nil {
		t.Fatal(err)
	}

	prepared := record.use(t, scoped.ID, ended)
	prepared.Handle.Location = scoped.Location
	if result, err := record.commit(t, record.use(t, whole, ended)); err != nil || !result.Changed {
		t.Fatalf("publish whole listing: changed = %t, error = %v", result.Changed, err)
	}
	if _, err := record.store.PutInventoryInUse(ctx, prepared, ended); err != nil {
		t.Fatal(err)
	}

	newRefusal := storage.InventoryError{
		Code:    "INVENTORY_NOT_USABLE",
		Details: map[string]any{"reason": storage.UseRefusedVolumeChanged},
	}
	if err := record.store.RecordInventoryUseRefusal(ctx, scoped.ID, newRefusal); err != nil {
		t.Fatal(err)
	}

	selected, err := record.store.GetInventoryRecord(ctx, whole)
	if err != nil || !selected.InUse {
		t.Fatalf("whole listing in use = %t, error = %v; want it to remain selected", selected.InUse, err)
	}
	imported, err := record.store.GetInventoryRecord(ctx, scoped.ID)
	if err != nil || imported.InUse || imported.UseError == nil || imported.UseError.Details["reason"] != storage.UseRefusedUnreadable {
		t.Fatalf("imported listing in use = %t, use_error = %+v, error = %v; want original refusal untouched", imported.InUse, imported.UseError, err)
	}
}
