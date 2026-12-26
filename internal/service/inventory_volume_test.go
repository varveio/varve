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
	"github.com/varveio/varve/internal/swathtest"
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
	own := swathtest.RootDevice(t, record.work)
	if own == nil {
		t.Fatal("could not identify the volume of the test Filesystem")
	}
	id := record.WorkID(t)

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
	device.Store(*own)
	machine := testMachine()
	machine.Markers = volumeDisk{id: id.String(), device: device}
	service := teststorage.New(store, machine, storage.Readers{}, nil, nil)
	refresher := storage.NewRefresher(store, composeRecordWith(store, record.home, "test", newCursorSecret(), nil, testOptions()).Resolver, service, nil)

	backend := record.backend
	backend.Refresher = refresher
	backend.Lister = newInventoryLister(store, service, refresher, record.home, Home(backend.ListingHome), listingRunner(Home(backend.ListingHome), store))
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)
	return record, device
}

// A listing of a Filesystem that completes once another volume is at its
// root is not put in use: the refusal is its use_error, and the inventory
// in use stays in use.
func TestAListingOfAnotherVolumeIsNotPutInUse(t *testing.T) {
	record, device := markedListerRecord(t, newListerRecord(t))
	first := record.CompletedInventory(t)
	if first["in_use"] != true {
		t.Fatalf("first inventory = %v, want in use", first)
	}

	device.Add(1)
	second := record.CompletedInventory(t)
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
	inventory := record.CompletedInventory(t)
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}

	device.Add(1)
	status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventory["id"].(string)+`", "description": "not written"}`)
	swathtest.WantError(t, "another volume", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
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
	inventory := record.CompletedInventory(t)
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}

	device.Add(1)
	status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+inventory["id"].(string)+`"}`)
	swathtest.WantError(t, "another volume", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{
		"storage_id":   inventory["storage_id"],
		"inventory_id": inventory["id"],
		"reason":       "volume_changed",
	})
}
