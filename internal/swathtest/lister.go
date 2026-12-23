// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// Served is a record served over the v1 API: Serve answers method on
// target with body, the answer's status and its decoded JSON.
type Served interface {
	Serve(method, target, body string) (int, map[string]any)
}

// Lister is the lifecycle of the inventories of a record's Filesystem
// "work", asked of the record through the API it serves: each package's
// lister record embeds one over itself.
type Lister struct {
	Served
}

// Create asks for an inventory of work with body.
func (record Lister) Create(t *testing.T, body string) (int, map[string]any) {
	t.Helper()
	return record.Serve(http.MethodPost, "/api/v1/storage/work/inventories", body)
}

// Inventory is the inventory id.
func (record Lister) Inventory(t *testing.T, id string) map[string]any {
	t.Helper()
	status, inventory := record.Serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK {
		t.Fatalf("getInventory %s = %d %v", id, status, inventory)
	}
	return inventory
}

// WaitFor reads the inventory until its status is one of statuses, for at
// most two minutes, as a loaded machine can take long to settle a listing,
// and a little less than the test has left, so that the failure names the
// inventory before go test's own timeout stops the run.
func (record Lister) WaitFor(t *testing.T, id string, statuses ...string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	if end, ok := t.Deadline(); ok {
		if early := end.Add(-5 * time.Second); early.Before(deadline) && time.Now().Before(early) {
			deadline = early
		}
	}
	for {
		inventory := record.Inventory(t, id)
		for _, status := range statuses {
			if inventory["status"] == status {
				return inventory
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("inventory %s is %v, not one of %v", id, inventory["status"], statuses)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ended asks for an inventory of work and waits for it to end. It returns
// the inventory's ID and the inventory.
func (record Lister) ended(t *testing.T) (string, map[string]any) {
	t.Helper()
	status, answer := record.Create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	return id, record.WaitFor(t, id, "completed", "failed", "interrupted", "canceled")
}

// CompletedListing lists work and waits for the listing to complete, which
// puts it in use. It returns the inventory's ID and its folder.
func (record Lister) CompletedListing(t *testing.T) (string, string) {
	t.Helper()
	id, ended := record.ended(t)
	if ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("ended = %v", ended)
	}
	return id, ended["location"].(string)
}

// CompletedInventory lists work and waits for the listing to complete.
func (record Lister) CompletedInventory(t *testing.T) map[string]any {
	t.Helper()
	_, ended := record.ended(t)
	if ended["status"] != "completed" {
		t.Fatalf("ended = %v", ended)
	}
	return ended
}

// ListOnce lists work and returns the inventory once it has settled
// completed with a result.
func (record Lister) ListOnce(t *testing.T) map[string]any {
	t.Helper()
	_, ended := record.ended(t)
	if ended["status"] != "completed" || ended["result"] == nil {
		t.Fatalf("ended = %v", ended)
	}
	return ended
}

// WantDropped checks that the inventory id has no row and no registered
// folder left.
func (record Lister) WantDropped(t *testing.T, storageID, id string) {
	t.Helper()
	if status, answer := record.Serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("getInventory of the dropped %s = %d %v", id, status, answer)
	}
	registered := "home/inventories/" + storageID + "/" + id
	if status, answer := record.Serve(http.MethodGet, "/api/v1/storage/work/path?path="+registered, ""); status != http.StatusNotFound {
		t.Fatalf("the dropped inventory's folder is still registered: %d %v", status, answer)
	}
}

// ManagedIDs is the IDs of work's inventories, newest first.
func (record Lister) ManagedIDs(t *testing.T) []string {
	t.Helper()
	status, answer := record.Serve(http.MethodGet, "/api/v1/inventories?storage=work", "")
	if status != http.StatusOK {
		t.Fatalf("listInventories = %d %v", status, answer)
	}
	var ids []string
	for _, item := range answer["items"].([]any) {
		ids = append(ids, item.(map[string]any)["id"].(string))
	}
	return ids
}

// WorkID is the ID of the Filesystem work.
func (record Lister) WorkID(t *testing.T) extid.StorageID {
	t.Helper()
	status, work := record.Serve(http.MethodGet, "/api/v1/storage/work", "")
	if status != http.StatusOK {
		t.Fatalf("getStorage work = %d %v", status, work)
	}
	id, err := extid.ParseStorageID(work["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return id
}
