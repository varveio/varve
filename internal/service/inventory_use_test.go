// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// patchStorage sends a merge patch of the storage and decodes the answer.
func (record wiredRecord) patchStorage(t *testing.T, storage, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/storage/"+storage, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/merge-patch+json")
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)
	return response.Code, decoded(t, response.Body.Bytes())
}

// observation is the observation of a registered path of work.
func (record wiredRecord) observation(t *testing.T, path string) map[string]any {
	t.Helper()
	status, answer := record.call(t, http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(path), "")
	if status != http.StatusOK {
		t.Fatalf("getPath %q = %d %v", path, status, answer)
	}
	observation, _ := answer["observation"].(map[string]any)
	return observation
}

// oneFilesystemListing is a listing of root made elsewhere and kept to one
// filesystem, so that it can feed a refresh.
func oneFilesystemListing(t *testing.T, root string) string {
	t.Helper()
	listing := localDatasetAt(t, localFixture, root)
	editManifest(t, listing, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	return listing
}

// inventoryInUseRecord is a Filesystem work with paths registered, and a
// listing of its root made elsewhere imported and not in use.
func inventoryInUseRecord(t *testing.T, paths ...string) (wiredRecord, string, string) {
	t.Helper()
	record := newWiredRecord(t)
	root := t.TempDir()
	if status, body := record.call(t, "POST", "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "kind": "filesystem", "settings": {"path": %q}}`, root)); status != 201 {
		t.Fatalf("addStorage = %d %v", status, body)
	}
	for _, path := range paths {
		record.register(t, path)
	}

	status, imported := record.importing(t, "work", map[string]any{"location": oneFilesystemListing(t, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	return record, imported["inventory"].(map[string]any)["id"].(string), root
}

// register registers path of work without a first read.
func (record wiredRecord) register(t *testing.T, path string) {
	t.Helper()
	if status, answer := record.call(t, http.MethodPost, "/api/v1/storage/work/paths", `{"path": "`+path+`", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("createPath %q = %d %v", path, status, answer)
	}
}

// updateStorage with inventory_id puts the inventory in use in one
// transaction with the patch's other members, and gives the registered
// paths the listing's figures by refreshPath's rules
// (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes); null takes it out of
// use and keeps every observation.
func TestUpdateStoragePutsAnInventoryInUseAndOutOfUse(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t, "dir", "gone")

	status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+inventory+`", "description": "with its listing"}`)
	if status != http.StatusOK || answer["inventory_id"] != inventory || answer["description"] != "with its listing" {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	if status, got := record.call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != true || got["use_error"] != nil {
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
	if status, again := record.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK || again["inventory_id"] != inventory {
		t.Fatalf("again = %d %v", status, again)
	}

	status, answer = record.patchStorage(t, "work", `{"inventory_id": null}`)
	if status != http.StatusOK || answer["inventory_id"] != nil {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}
	if kept := record.observation(t, "dir"); kept["inventory_id"] != inventory || kept["observed_at"] != dir["observed_at"] {
		t.Fatalf("observation after null = %v, want %v", kept, dir)
	}
	if status, got := record.call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != false {
		t.Fatalf("getInventory after null = %d %v", status, got)
	}
}

func TestUpdateStorageRefusesAnInventoryItCannotUse(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t, "dir", "gone")
	record.addGCSBucket(t, "fixture-gcs")

	status, answer := record.patchStorage(t, "work", `{"inventory_id": "inv_d6jd41gfctc5g3p2m7j0"}`)
	wantError(t, "an inventory that is not there", status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", nil)
	status, answer = record.patchStorage(t, "fixture-gcs", `{"inventory_id": "`+inventory+`", "description": "not written"}`)
	wantError(t, "another storage's inventory", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{"reason": "other_storage"})

	if status, got := record.call(t, http.MethodGet, "/api/v1/storage/fixture-gcs", ""); status != http.StatusOK || got["description"] != nil || got["inventory_id"] != nil {
		t.Fatalf("getStorage = %d %v", status, got)
	}
}

// importInventory puts what it imports in use unless use is false, on a
// repeat as on a first import; a refusal leaves the import standing, not
// in use, with its use_error, and the storage keeps the one it had. The
// importer is the one the production constructor composes.
func TestImportInventoryPutsItInUse(t *testing.T) {
	record := newWiredRecord(t)
	root := t.TempDir()
	if status, body := record.call(t, "POST", "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "kind": "filesystem", "settings": {"path": %q}}`, root)); status != 201 {
		t.Fatalf("addStorage = %d %v", status, body)
	}
	listing := oneFilesystemListing(t, root)

	status, imported := record.importing(t, "work", map[string]any{"location": listing})
	inventory, _ := imported["inventory"].(map[string]any)
	if status != http.StatusCreated || inventory["in_use"] != true || inventory["use_error"] != nil {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	id := inventory["id"].(string)
	if observation := record.observation(t, ""); observation["inventory_id"] != id {
		t.Fatalf("root observation = %v", observation)
	}

	// Out of use, then the same listing imported again: in use again.
	if status, answer := record.patchStorage(t, "work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}
	status, again := record.importing(t, "work", map[string]any{"location": listing, "use": true})
	if status != http.StatusOK || again["created"] != false || again["inventory"].(map[string]any)["in_use"] != true {
		t.Fatalf("repeat = %d %v", status, again)
	}

	// A listing that cannot feed a refresh is imported, not in use.
	status, refused := record.importing(t, "work", map[string]any{"location": localDatasetAt(t, localFixture, root)})
	inventory, _ = refused["inventory"].(map[string]any)
	useError, _ := inventory["use_error"].(map[string]any)
	if status != http.StatusCreated || inventory["in_use"] != false || useError["code"] != "INVENTORY_NOT_USABLE" || useError["details"].(map[string]any)["reason"] != "not_one_filesystem" {
		t.Fatalf("refused import = %d %v", status, refused)
	}
	if status, got := record.call(t, http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || got["inventory_id"] != id {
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
	use, err := record.backend.Refresher.PrepareInventoryUse(ctx, usable, *usable.Record.Location)
	if err != nil {
		t.Fatal(err)
	}
	record.register(t, "dir")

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

	if status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	refusal := storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
	if err := record.store.RecordInventoryUseRefusal(t.Context(), id.Payload, refusal); err != nil {
		t.Fatal(err)
	}
	if status, answer := record.patchStorage(t, "work", `{"inventory_id": null}`); status != http.StatusOK {
		t.Fatalf("updateStorage null = %d %v", status, answer)
	}
	if status, got := record.call(t, http.MethodGet, "/api/v1/inventories/"+inventory, ""); status != http.StatusOK || got["in_use"] != false || got["use_error"] != nil {
		t.Fatalf("getInventory = %d %v", status, got)
	}
}

// A patch that names the inventory in use, beside other members, checks in
// its transaction that it is still in use: when another request put a
// second inventory in use in between, the patch reads the first again and
// puts it back in use with its members, as asked.
func TestUpdateStorageNamingTheInventoryInUseChecksItAgain(t *testing.T) {
	record, first, root := inventoryInUseRecord(t, "dir")
	status, imported := record.importing(t, "work", map[string]any{"location": oneFilesystemListing(t, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	second := imported["inventory"].(map[string]any)["id"].(string)
	if status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+first+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}

	// The service's clock is read after the patch found the first in use
	// and before its transaction begins: there, the second is put in use.
	between := false
	clock := func() time.Time {
		if !between {
			between = true
			if status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+second+`"}`); status != http.StatusOK {
				t.Errorf("updateStorage between = %d %v", status, answer)
			}
		}
		return time.Now()
	}
	interleaved := record
	interleaved.backend.Service = teststorage.New(record.store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, clock, nil)
	interleaved.handler = NewAPIHandler(interleaved.backend)

	status, answer := interleaved.patchStorage(t, "work", `{"inventory_id": "`+first+`", "description": "updated"}`)
	if !between || status != http.StatusOK || answer["inventory_id"] != first || answer["description"] != "updated" {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
}
