// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// listingVolumeStore supplies the held-root ID at the same boundary where
// the adapter normally receives the child's evidence.
type listingVolumeStore struct {
	storage.InventoryListStore
	id *storage.VolumeID
}

func (store listingVolumeStore) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	if settlement.Result != nil {
		result := *settlement.Result
		result.VolumeID = store.id
		settlement.Result = &result
	}

	return store.InventoryListStore.SettleListing(ctx, settlement, home, plan)
}

func TestCommittedPartialInventoryCannotActivateOnADifferentVolume(t *testing.T) {
	record := newListerRecord(t)
	locked := filepath.Join(record.Work, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); !errors.Is(err, os.ErrPermission) {
		t.Skipf("test requires an unreadable directory, got %v", err)
	}

	listed := &storage.VolumeID{Kind: swathlocal.VolumeIDFSUUID, Value: "11111111-1111-4111-8111-111111111111"}
	backend := record.Backend
	backend.Lister = newLister(listingVolumeStore{InventoryListStore: record.Store, id: listed}, backend.Service, backend.Refresher, Home(record.Home), listingread.Reads{})
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.ServeFunc = wiredServer(t, backend)

	inventory := record.CompletedInventory(t)
	result, _ := inventory["result"].(map[string]any)
	if result["coverage"] != "truncated" {
		t.Fatalf("partial inventory coverage = %v, want truncated", result["coverage"])
	}
	inventoryID := inventory["id"].(string)
	if status, answer := record.Serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("clear inventory = %d %v", status, answer)
	}

	store, err := sqlite.Open(t.Context(), record.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	composed := composeRecord(store, Home(record.Home), "test", nil)
	t.Cleanup(func() { _ = composed.close() })
	live := &storage.VolumeID{Kind: listed.Kind, Value: "22222222-2222-4222-8222-222222222222"}
	listingread.SetVolumeProbeForTest(composed.Resolver, live)
	backend.Refresher = composed.Refresher

	serve := wiredServer(t, backend)
	status, answer := serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventoryID+`"}`)
	swathtest.WantError(t, "activate partial inventory on a different volume", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
		"storage_id": inventory["storage_id"], "inventory_id": inventoryID, "reason": "volume_changed",
	})
}

func TestSavedInventoryReadsAfterVolumeSwap(t *testing.T) {
	record := newListerRecord(t)
	listed := &storage.VolumeID{Kind: swathlocal.VolumeIDFSUUID, Value: "11111111-1111-4111-8111-111111111111"}
	backend := record.Backend
	backend.Lister = newLister(listingVolumeStore{InventoryListStore: record.Store, id: listed}, backend.Service, backend.Refresher, Home(record.Home), listingread.Reads{})
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.ServeFunc = wiredServer(t, backend)
	inventory := record.CompletedInventory(t)
	if inventory["in_use"] != true {
		t.Fatalf("completed inventory = %v, want in use", inventory)
	}
	inventoryID := inventory["id"].(string)
	if status, answer := record.Serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register data = %d %v", status, answer)
	}

	store, err := sqlite.Open(t.Context(), record.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	composed := composeRecord(store, Home(record.Home), "test", nil)
	t.Cleanup(func() { _ = composed.close() })
	listingread.SetVolumeProbeForTest(composed.Resolver, &storage.VolumeID{Kind: listed.Kind, Value: "22222222-2222-4222-8222-222222222222"})
	backend.Refresher = composed.Refresher
	backend.Observer = composed.Refresher
	serve := wiredServer(t, backend)

	const refresh = "/api/v1/storage/work/path/refresh?path=data"
	t.Run("named refresh", func(t *testing.T) {
		status, answer := serve(http.MethodPost, refresh, `{"inventory_id": "`+inventoryID+`"}`)
		if status != http.StatusOK || swathtest.At(answer, "registration.observation.inventory_id") != inventoryID {
			t.Fatalf("named refresh after volume swap = %d %v, want 200 with observation from %s", status, answer, inventoryID)
		}
	})
	t.Run("registration", func(t *testing.T) {
		status, answer := serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data/sub", "refresh": true}`)
		if status != http.StatusCreated || swathtest.At(answer, "refresh.source") != "inventory" || swathtest.At(answer, "registration.observation.inventory_id") != inventoryID {
			t.Fatalf("registration after volume swap = %d %v, want 201 with observation from %s", status, answer, inventoryID)
		}
	})
	t.Run("missing inventory in use", func(t *testing.T) {
		if err := os.Remove(filepath.Join(inventory["location"].(string), "manifest.json")); err != nil {
			t.Fatal(err)
		}
		status, answer := serve(http.MethodPost, refresh, `{"source": "inventory"}`)
		swathtest.WantError(t, "refresh after volume swap with missing manifest", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
			"storage_id": inventory["storage_id"], "inventory_id": inventoryID, "reason": "unreadable",
		})
	})
}
