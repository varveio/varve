// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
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

// ListerRecord is a record opened by the caller, its handler, and the folder
// of its Filesystem work. Store is the record's SQLite store, which Backend
// reads, for writes the API does not make.
type ListerRecord struct {
	Lister
	Backend     server.Backend
	Store       *sqlite.Store
	CloseRecord func() error
	ServeFunc   func(method, target, body string) (int, map[string]any)
	Home        string
	Work        string
}

// Serve answers method on target with body through the record's handler
// (Served).
func (record *ListerRecord) Serve(method, target, body string) (int, map[string]any) {
	return record.ServeFunc(method, target, body)
}

// DatabasePath is the record database, db/varve.db in Home.
func (record *ListerRecord) DatabasePath() string {
	return filepath.Join(record.Home, "db", "varve.db")
}

// InventoriesDirectory is the folder of Home's inventories.
func (record *ListerRecord) InventoriesDirectory() string {
	return filepath.Join(record.Home, "inventories")
}

// CloseLister stops the record's lister and waits until every listing it
// carried has settled and what that settlement left to do after its commit is
// done.
func (record *ListerRecord) CloseLister(t *testing.T) {
	t.Helper()
	if err := record.Backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// InventoryFiles is every entry but a folder under Home's inventories folder,
// relative to it.
func (record *ListerRecord) InventoryFiles(t *testing.T) []string {
	t.Helper()
	return FilesUnder(t, record.InventoriesDirectory())
}

// OpenListerRecord opens the record of home through open, adding the
// Filesystem work at work when it is not recorded yet.
func OpenListerRecord(t *testing.T, home, work string, open OpenBackend) *ListerRecord {
	t.Helper()
	backend, closeRecord, err := open(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	record := &ListerRecord{
		Backend:     backend,
		Store:       RecordStore(t, backend),
		CloseRecord: closeRecord,
		ServeFunc:   WiredServer(t, APIHandler(backend)),
		Home:        home,
		Work:        work,
	}
	record.Lister = Lister{Served: record}
	t.Cleanup(func() { _ = closeRecord() })

	if status, _ := record.Serve(http.MethodGet, "/api/v1/storage/work", ""); status == http.StatusOK {
		return record
	}
	if status, added := record.Serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+JSONFilesystemPath(work)+`}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}
	return record
}

// NewListerRecord opens a new record whose home is the folder home inside the
// Filesystem work, which holds two files of 6 and 5000 bytes.
func NewListerRecord(t *testing.T, open OpenBackend) *ListerRecord {
	t.Helper()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000} {
		if err := os.WriteFile(filepath.Join(work, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return OpenListerRecord(t, filepath.Join(work, "home"), work, open)
}
