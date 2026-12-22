// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"testing"

	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// fixedVolumeProbe returns the identity of the test volume currently mounted
// at a root. The test only swaps the ID, leaving the device number unchanged.
type fixedVolumeProbe struct {
	id *storage.VolumeID
}

func (probe fixedVolumeProbe) ReadVolumeID(context.Context, *os.File) (*storage.VolumeID, error) {
	return probe.id, nil
}

func TestInventoryUseChecksVolumeIDWithoutMarker(t *testing.T) {
	record := newListerRecord(t)
	inventory := record.CompletedInventory(t)
	inventoryID := inventory["id"].(string)

	store, err := sqlite.Open(t.Context(), record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	composed := compose(store, record.home, "test", nil)
	backend := record.backend
	backend.Refresher = composed.refresher
	serve := wiredServer(t, backend)

	db, err := sql.Open("sqlite", record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	first := &storage.VolumeID{Kind: "apfs_volume_uuid", Value: "11111111-1111-4111-8111-111111111111"}
	second := &storage.VolumeID{Kind: "apfs_volume_uuid", Value: "22222222-2222-4222-8222-222222222222"}
	for _, test := range []struct {
		name    string
		saved   *storage.VolumeID
		listed  *storage.VolumeID
		current *storage.VolumeID
		refuse  bool
	}{
		{name: "different ID", listed: first, current: second, refuse: true},
		{name: "same ID", saved: first, listed: first, current: first},
		{name: "different saved ID", saved: first, listed: second, current: second, refuse: true},
		{name: "unknown live ID", listed: first},
		{name: "unknown inventory ID", current: second},
	} {
		t.Run(test.name, func(t *testing.T) {
			if status, answer := serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
				t.Fatalf("clear inventory = %d %v", status, answer)
			}

			var kind, value any
			if test.listed != nil {
				kind, value = string(test.listed.Kind), test.listed.Value
			}
			if _, err := db.ExecContext(t.Context(), "UPDATE inventories SET volume_id_kind = ?, volume_id_value = ?", kind, value); err != nil {
				t.Fatal(err)
			}
			kind, value = nil, nil
			if test.saved != nil {
				kind, value = string(test.saved.Kind), test.saved.Value
			}
			if _, err := db.ExecContext(t.Context(), "UPDATE storage_resources SET volume_id_kind = ?, volume_id_value = ? WHERE resource_kind = 'filesystem'", kind, value); err != nil {
				t.Fatal(err)
			}
			composed.resolver.volumeProbe = fixedVolumeProbe{id: test.current}

			status, answer := serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventoryID+`"}`)
			if test.refuse {
				swathtest.WantError(t, "same device, different ID", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
					"storage_id": inventory["storage_id"], "inventory_id": inventoryID, "reason": "volume_changed",
				})
				if status, work := serve(http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || work["inventory_id"] != nil {
					t.Fatalf("getStorage = %d %v, want no inventory in use", status, work)
				}
			} else if status != http.StatusOK || answer["inventory_id"] != inventoryID {
				t.Fatalf("activate inventory = %d %v, want %s in use", status, answer, inventoryID)
			}
		})
	}
}
