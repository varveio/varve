// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// keyHeldStore is the record's store where the first ActiveInventory
// waits, once it has begun, until reused names the storage that holds the
// key of the storage it was asked for, and reads that storage's active
// inventory: the store's read of the storage's key, then of the active
// inventory of that key, with the storage removed and its key reused
// between them.
type keyHeldStore struct {
	storage.InventoryListStore
	once   sync.Once
	held   chan struct{}
	reused chan extid.StorageID
}

func (store *keyHeldStore) ActiveInventory(ctx context.Context, id extid.StorageID) (storage.InventoryRecord, bool, error) {
	store.once.Do(func() {
		close(store.held)
		id = <-store.reused
	})
	return store.InventoryListStore.ActiveInventory(ctx, id)
}

// TestAListOfOneStorageSettlesNoInventoryOfAnother holds a list of work
// after its storage key is read, removes work, and adds another storage
// that takes the same key, with a pending inventory that no process
// carries. The list answers that work is not found and leaves the other
// storage's inventory pending.
func TestAListOfOneStorageSettlesNoInventoryOfAnother(t *testing.T) {
	record := newListerRecord(t)
	store := &keyHeldStore{InventoryListStore: record.store, held: make(chan struct{}), reused: make(chan extid.StorageID)}
	record.withListerOver(t, store)
	work := record.WorkID(t)
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workKey := storageKey(t, db, work)

	listed := make(chan reply, 1)
	go func() {
		status, answer := record.serve(http.MethodGet, "/api/v1/inventories?storage="+work.String(), "")
		listed <- reply{status, answer}
	}()
	<-store.held

	if status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusOK {
		t.Fatalf("deleteStorage = %d %v", status, answer)
	}
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "other", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(t.TempDir())+`}}`); status != http.StatusCreated {
		t.Fatalf("add other: %d %v", status, added)
	}
	_, added := record.serve(http.MethodGet, "/api/v1/storage/other", "")
	other, err := extid.ParseStorageID(added["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if key := storageKey(t, db, other); key != workKey {
		t.Fatalf("other's key = %d, want work's %d", key, workKey)
	}
	id := extid.Payload{0xee, 2}
	folder := filepath.Join(record.home.InventoriesDirectory(), other.String(), extid.NewInventoryID(id).String())
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: other, RequestedAt: time.Now()}); err != nil || !created {
		t.Fatalf("record other's inventory: %v, %v", created, err)
	}

	store.reused <- other
	answer := <-listed
	swathtest.WantError(t, "listInventories of the removed work", answer.status, answer.body, http.StatusNotFound, "STORAGE_NOT_FOUND", nil)
	inventory, err := record.backend.Store.GetInventoryRecord(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inventory.Status != storage.InventoryPending {
		t.Fatalf("other's inventory = %s, want pending", inventory.Status)
	}
}

// storageKey is the SQLite key of the storage id.
func storageKey(t *testing.T, db *sql.DB, id extid.StorageID) int64 {
	t.Helper()
	var key int64
	if err := db.QueryRowContext(t.Context(), `SELECT storage_pk FROM storage_resources WHERE storage_id = ?`, id.Payload[:]).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}
