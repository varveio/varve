// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// observation is the observation of a registered path of work.
func (record wiredRecord) observation(t *testing.T, path string) map[string]any {
	t.Helper()
	status, answer := record.Call(t, http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(path), "")
	if status != http.StatusOK {
		t.Fatalf("getPath %q = %d %v", path, status, answer)
	}
	observation, _ := answer["observation"].(map[string]any)
	return observation
}

// inventoryInUseRecord is a Filesystem work with paths registered, and a
// listing of its root made elsewhere imported and not in use.
func inventoryInUseRecord(t *testing.T, paths ...string) (wiredRecord, string, string) {
	t.Helper()
	record := newWiredRecord(t)
	id, root := swathtest.SeedInventoryInUse(t, record.Wired, paths...)
	return record, id, root
}

// updateStorage with inventory_id puts the inventory in use in one
// transaction with the patch's other members, and gives the registered
// paths the listing's figures by refreshPath's rules
// (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes); null takes it out of
// use and keeps every observation.
func TestUpdateStoragePutsAnInventoryInUseAndOutOfUse(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t, "dir", "gone")

	status, answer := record.PatchStorage(t, "work", `{"inventory_id": "`+inventory+`", "description": "with its listing"}`)
	if status != http.StatusOK || answer["inventory_id"] != inventory || answer["description"] != "with its listing" {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	if status, got := record.Call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != true || got["use_error"] != nil {
		t.Fatalf("getInventory = %d %v", status, got)
	}

	root, dir := record.observation(t, ""), record.observation(t, "dir")
	for path, observation := range map[string]map[string]any{"": root, "dir": dir} {
		if observation == nil || observation["source"] != "inventory" || observation["inventory_id"] != inventory {
			t.Fatalf("observation of %q = %v", path, observation)
		}
	}
	// gone was registered after the listing began, and the listing has
	// nothing there: it keeps what it had (registered_later).
	if gone := record.observation(t, "gone"); gone != nil {
		t.Fatalf("observation of gone = %v", gone)
	}

	// The one in use passes, and nothing changes.
	if status, again := record.PatchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK || again["inventory_id"] != inventory {
		t.Fatalf("again = %d %v", status, again)
	}

	status, answer = record.PatchStorage(t, "work", `{"inventory_id": null}`)
	if status != http.StatusOK || answer["inventory_id"] != nil {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}
	if kept := record.observation(t, "dir"); kept["inventory_id"] != inventory || kept["observed_at"] != dir["observed_at"] {
		t.Fatalf("observation after null = %v, want %v", kept, dir)
	}
	if status, got := record.Call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != false {
		t.Fatalf("getInventory after null = %d %v", status, got)
	}
}

func TestUpdateStorageRefusesAnInventoryItCannotUse(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t, "dir", "gone")
	record.AddGCSBucket(t, "fixture-gcs")

	status, answer := record.PatchStorage(t, "work", `{"inventory_id": "inv_d6jd41gfctc5g3p2m7j0"}`)
	swathtest.WantError(t, "an inventory that is not there", status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", nil)
	status, answer = record.PatchStorage(t, "fixture-gcs", `{"inventory_id": "`+inventory+`", "description": "not written"}`)
	swathtest.WantError(t, "another storage's inventory", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{"reason": "other_storage"})

	if status, got := record.Call(t, http.MethodGet, "/api/v1/storage/fixture-gcs", ""); status != http.StatusOK || got["description"] != nil || got["inventory_id"] != nil {
		t.Fatalf("getStorage = %d %v", status, got)
	}
}

// An import puts what it records in use unless use is false; a refusal leaves the import standing, not
// in use, with its use_error, and the storage keeps the one it had. The
// importer is the one the production constructor composes.
func TestImportPutsItInUse(t *testing.T) {
	record := newWiredRecord(t)
	root := t.TempDir()
	if status, body := record.Call(t, "POST", "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "filesystem": {"path": %q}}`, root)); status != 201 {
		t.Fatalf("addStorage = %d %v", status, body)
	}
	listing := swathtest.OneFilesystemListing(t, root)

	status, imported := record.Importing(t, "work", map[string]any{"location": listing})
	inventory, _ := imported["inventory"].(map[string]any)
	if status != http.StatusCreated || inventory["in_use"] != true || inventory["use_error"] != nil {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	id := inventory["id"].(string)
	if observation := record.observation(t, ""); observation["inventory_id"] != id {
		t.Fatalf("root observation = %v", observation)
	}

	// A listing that cannot feed a refresh is imported, not in use.
	status, refused := record.Importing(t, "work", map[string]any{"location": swathtest.LocalAt(t, swathtest.LocalEntries, root)})
	inventory, _ = refused["inventory"].(map[string]any)
	useError, _ := inventory["use_error"].(map[string]any)
	if status != http.StatusCreated || inventory["in_use"] != false || useError["code"] != "INVENTORY_NOT_USABLE" || useError["details"].(map[string]any)["reason"] != "not_one_filesystem" {
		t.Fatalf("refused import = %d %v", status, refused)
	}
	if status, got := record.Call(t, http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || got["inventory_id"] != id {
		t.Fatalf("getStorage = %d %v, want %s still in use", status, got, id)
	}
}

// A path registered after the read was prepared is read inside the write
// transaction from the same listing, by the production observer, and gets
// its observation; the transaction holds the record's only connection, so
// that read asks the record for nothing.
func TestUpdateStorageReadsAPathRegisteredAfterItsReadWasPrepared(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	record, inventory, _ := inventoryInUseRecord(t, "gone")
	id, err := extid.ParseInventoryID(inventory)
	if err != nil {
		t.Fatal(err)
	}

	usable, err := record.backend.Store.UsableInventory(ctx, id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	use, err := record.backend.Refresher.PrepareInventoryUse(ctx, usable, storage.InventoryFolder(record.backend.ListingHome, usable.Record.StorageID, id.Payload))
	if err != nil {
		t.Fatal(err)
	}
	record.Register(t, "dir")

	selection := &storage.InventorySelection{Use: &use}
	if _, err := record.backend.Service.UpdateStorage(ctx, storage.ParseStorageRef("work"), storage.StorageUpdate{Inventory: selection}); err != nil {
		t.Fatalf("updateStorage = %v", err)
	}
	if dir := record.observation(t, "dir"); dir == nil || dir["source"] != "inventory" || dir["inventory_id"] != inventory {
		t.Fatalf("observation of dir = %v", dir)
	}
}

// A refusal recorded after another request put the inventory in use
// leaves that inventory without a use_error, also once it is out of use.
func TestARefusalAfterTheInventoryIsInUseIsNotRecorded(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t, "dir")
	id, err := extid.ParseInventoryID(inventory)
	if err != nil {
		t.Fatal(err)
	}

	if status, answer := record.PatchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	refusal := storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
	if err := record.store.RecordInventoryUseRefusal(t.Context(), id.Payload, refusal); err != nil {
		t.Fatal(err)
	}
	if status, answer := record.PatchStorage(t, "work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}
	if status, got := record.Call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != false || got["use_error"] != nil {
		t.Fatalf("getInventory = %d %v", status, got)
	}
}

// A patch that names the inventory in use, beside other members, checks in
// its transaction that it is still in use: when another request put a
// second inventory in use in between, the patch reads the first again and
// puts it back in use with its members, as asked.
func TestUpdateStorageNamingTheInventoryInUseChecksItAgain(t *testing.T) {
	record, first, root := inventoryInUseRecord(t, "dir")
	status, imported := record.Importing(t, "work", map[string]any{"location": swathtest.OneFilesystemListing(t, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	second := imported["inventory"].(map[string]any)["id"].(string)
	if status, answer := record.PatchStorage(t, "work", `{"inventory_id": "`+first+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}

	// The service's clock is read after the patch found the first in use
	// and before its transaction begins: there, the second is put in use.
	between := false
	clock := func() time.Time {
		if !between {
			between = true
			if status, answer := record.PatchStorage(t, "work", `{"inventory_id": "`+second+`"}`); status != http.StatusOK {
				t.Errorf("updateStorage between = %d %v", status, answer)
			}
		}
		return time.Now()
	}
	interleaved := record
	interleaved.backend.Service = teststorage.New(record.store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, clock, nil)
	interleaved.Handler = NewAPIHandler(interleaved.backend)

	status, answer := interleaved.PatchStorage(t, "work", `{"inventory_id": "`+first+`", "description": "updated"}`)
	if !between || status != http.StatusOK || answer["inventory_id"] != first || answer["description"] != "updated" {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
}

// TestAnInventoryKeptInAFolderStaysReadable reads an inventory that an earlier
// release kept in place in a folder of this machine, and removes its storage.
func TestAnInventoryKeptInAFolderStaysReadable(t *testing.T) {
	record, _, root := inventoryInUseRecord(t, "dir")
	folder := swathtest.OneFilesystemListing(t, root)
	before := folderBytes(t, folder)
	kept := record.KeptInFolder(t, record.store, "work", folder, true)
	if kept["origin"] != "imported" || kept["files_kept"] != "in_place" || kept["location"] != folder || kept["refreshable"] != false || kept["in_use"] != true {
		t.Fatalf("inventory = %v, want it in use in place in %s", kept, folder)
	}
	for _, target := range []string{"entries", "usage"} {
		if status, answer := record.Call(t, http.MethodGet, "/api/v1/storage/work/"+target, ""); status != http.StatusOK {
			t.Errorf("%s = %d %v", target, status, answer)
		}
	}
	status, removed := record.Call(t, http.MethodDelete, "/api/v1/storage/work?force=true", "")
	if status != http.StatusOK || !reflect.DeepEqual(removed["in_place_inventory_locations"], []any{folder}) {
		t.Errorf("removeStorage = %d %v, want %s left in place", status, removed, folder)
	}
	if after := folderBytes(t, folder); !reflect.DeepEqual(after, before) {
		t.Error("the folder's files changed")
	}
}

func TestInventoryUseSpace(t *testing.T) {
	measurement := map[string]any{
		"total_bytes":     float64(4096),
		"free_bytes":      float64(2048),
		"available_bytes": float64(1024),
		"measured_at":     "2026-11-13T13:44:48.000000000Z",
	}

	for _, slug := range []string{"work", "fixture-gcs"} {
		t.Run(slug, func(t *testing.T) {
			record := newWiredRecord(t)
			var directory string
			var want any
			if slug == "work" {
				root := t.TempDir()
				status, answer := record.Call(t, http.MethodPost, "/api/v1/storage", fmt.Sprintf(`{"slug":"work","filesystem": {"path":%q}}`, root))
				if status != http.StatusCreated {
					t.Fatalf("addStorage = %d %v", status, answer)
				}
				directory = swathtest.OneFilesystemListing(t, root)
				want = measurement
			} else {
				record.AddGCSBucket(t, slug)
				directory = swathtest.GCSListing(t)
			}
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				swathtest.Extension(manifest)["filesystem"] = measurement
			})

			status, answer := record.Importing(t, slug, map[string]any{"location": directory, "use": false})
			if status != http.StatusCreated {
				t.Fatalf("commitInventory = %d %v", status, answer)
			}
			id := answer["inventory"].(map[string]any)["id"].(string)
			status, answer = record.PatchStorage(t, slug, fmt.Sprintf(`{"inventory_id":%q}`, id))
			if status != http.StatusOK {
				t.Fatalf("updateStorage = %d %v", status, answer)
			}
			check := func(operation string, answer map[string]any) {
				t.Helper()
				use, ok := answer["inventory_use"].(map[string]any)
				if !ok || answer["inventory_id"] != id {
					t.Fatalf("%s did not report inventory %s in use: %v", operation, id, answer)
				}
				got, present := use["space"]
				if present != (want != nil) || !reflect.DeepEqual(got, want) {
					t.Errorf("%s inventory_use.space = %v (present: %t), want %v", operation, got, present, want)
				}
			}
			check("updateStorage", answer)

			status, answer = record.Call(t, http.MethodGet, "/api/v1/storage/"+slug, "")
			if status != http.StatusOK {
				t.Fatalf("getStorage = %d %v", status, answer)
			}
			check("getStorage", answer)
		})
	}
}
