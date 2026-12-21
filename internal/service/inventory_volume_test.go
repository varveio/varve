// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// volumeDisk takes every folder for the top of a mount whose marker names
// id, on device: a device other than the folder's own stands for another
// volume mounted at the Filesystem's root.
type volumeDisk struct {
	storage.MarkerDisk
	id     string
	device *atomic.Uint64
}

func (disk volumeDisk) ReadTop(_ context.Context, directory string) (storage.TopMarker, error) {
	return storage.TopMarker{
		Directory: directory,
		Location:  mounts.Location{Point: directory},
		Device:    disk.device.Load(),
		State:     storage.MarkerNamed,
		ID:        disk.id,
	}, nil
}

// markedListerRecord is record with work expecting its marker, read from
// a volumeDisk on work's own device, which the returned device changes. Its
// lister, and the refresher that puts an inventory in use, check the marker
// on that disk.
func markedListerRecord(t *testing.T, record *listerRecord) (*listerRecord, *atomic.Uint64) {
	t.Helper()
	opened, err := os.Open(record.work)
	if err != nil {
		t.Fatal(err)
	}
	own, known := openedDirectoryDevice(opened)
	_ = opened.Close()
	if !known {
		t.Fatal("could not identify the volume of the test Filesystem")
	}
	id := record.workID(t)

	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE storage_resources SET marker_expected = 1 WHERE storage_id = ?`, id.Payload[:]); err != nil {
		t.Fatal(err)
	}

	store, err := sqlite.Open(t.Context(), record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	device := &atomic.Uint64{}
	device.Store(own)
	machine := thisMachine("test")
	machine.Markers = volumeDisk{id: id.String(), device: device}
	service := teststorage.New(store, machine, storage.Readers{}, nil, nil)
	refresher := storage.NewRefresher(store, compose(store, record.home, "test", nil).resolver, service, nil)

	backend := record.backend
	backend.Refresher = refresher
	backend.Lister = newInventoryLister(store, service, refresher, record.home, Home(backend.ListingHome), nil)
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)
	return record, device
}

// completedInventory lists work and waits for the listing to complete.
func (record *listerRecord) completedInventory(t *testing.T) map[string]any {
	t.Helper()
	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	return record.waitFor(t, answer["inventory"].(map[string]any)["id"].(string), "completed")
}

// A listing of a Filesystem that completes once another volume is at its
// root is not put in use: the refusal is its use_error, and the inventory
// in use stays in use.
func TestAListingOfAnotherVolumeIsNotPutInUse(t *testing.T) {
	record, device := markedListerRecord(t, newListerRecord(t))
	first := record.completedInventory(t)
	if first["in_use"] != true {
		t.Fatalf("first inventory = %v, want in use", first)
	}

	device.Add(1)
	second := record.completedInventory(t)
	useError, _ := second["use_error"].(map[string]any)
	details, _ := useError["details"].(map[string]any)
	if second["in_use"] != false || useError["code"] != "INVENTORY_NOT_USABLE" || details["reason"] != "volume_changed" {
		t.Fatalf("second inventory = %v, want not in use with volume_changed", second)
	}
	if status, work := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || work["inventory_id"] != first["id"] {
		t.Fatalf("getStorage = %d %v, want %v still in use", status, work, first["id"])
	}
}

// updateStorage refuses to put in use an inventory of a Filesystem with
// another volume at its root now, and writes nothing of the patch.
func TestUpdateStorageRefusesAnInventoryOfAnotherVolume(t *testing.T) {
	record, device := markedListerRecord(t, newListerRecord(t))
	inventory := record.completedInventory(t)
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}

	device.Add(1)
	status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventory["id"].(string)+`", "description": "not written"}`)
	wantError(t, "another volume", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
		"storage_id":   inventory["storage_id"],
		"inventory_id": inventory["id"],
		"reason":       "volume_changed",
	})
	if status, work := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || work["inventory_id"] != nil || work["description"] != nil {
		t.Fatalf("getStorage = %d %v", status, work)
	}
}

// updateStorage refuses to put in use an inventory of a Filesystem whose
// root held only files, all on another device than the root is on now.
func TestUpdateStorageRefusesAFlatInventoryOfAnotherVolume(t *testing.T) {
	work := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(work, name), make([]byte, 6), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	record, device := markedListerRecord(t, openListerRecord(t, Home(t.TempDir()), work))
	inventory := record.completedInventory(t)
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}

	device.Add(1)
	status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventory["id"].(string)+`"}`)
	wantError(t, "another volume", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
		"storage_id":   inventory["storage_id"],
		"inventory_id": inventory["id"],
		"reason":       "volume_changed",
	})
}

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
	inventory := record.completedInventory(t)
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
				wantError(t, "same device, different ID", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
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
