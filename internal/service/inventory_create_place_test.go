// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// heldActiveStore is the record's store whose first read of a storage's
// active inventory waits until release is closed, after saying so on
// held. createInventory makes that read after it has read where the
// Filesystem is, and before it checks that place.
type heldActiveStore struct {
	storage.InventoryListStore
	once    *sync.Once
	held    chan struct{}
	release chan struct{}
}

func (store heldActiveStore) ActiveInventory(ctx context.Context, id extid.StorageID) (storage.InventoryRecord, bool, error) {
	store.once.Do(func() {
		close(store.held)
		<-store.release
	})
	return store.InventoryListStore.ActiveInventory(ctx, id)
}

// TestCreateInventoryListsThePlaceItChecked holds createInventory after it
// has read the Filesystem's place A, moves the Filesystem to B, and puts a
// symbolic link to another tree in A's place before the create goes on.
// The create must check the place it lists: it refuses A's link with
// INVALID_PATH and starts no child, and never has B checked and A listed.
func TestCreateInventoryListsThePlaceItChecked(t *testing.T) {
	arguments := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(recordArgumentsVariable, arguments)

	placeA := filepath.Join(t.TempDir(), "a")
	placeB := t.TempDir()
	if err := os.Mkdir(placeA, 0o755); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), placeA)
	store := heldActiveStore{InventoryListStore: record.backend.Store, once: &sync.Once{}, held: make(chan struct{}), release: make(chan struct{})}
	record.withListerOver(t, store)
	releaseOnce := sync.OnceFunc(func() { close(store.release) })
	t.Cleanup(releaseOnce)

	type answer struct {
		status int
		body   map[string]any
	}
	answered := make(chan answer, 1)
	go func() {
		status, body := record.create(t, "")
		answered <- answer{status, body}
	}()
	select {
	case <-store.held:
	case created := <-answered:
		t.Fatalf("createInventory answered %d %v without reading the active inventory", created.status, created.body)
	case <-time.After(15 * time.Second):
		t.Fatal("createInventory never read the active inventory")
	}

	move, err := json.Marshal(map[string]any{"kind": "filesystem", "settings": map[string]any{"path": placeB}})
	if err != nil {
		t.Fatal(err)
	}
	if status, moved := record.serve(http.MethodPatch, "/api/v1/storage/work", string(move)); status != http.StatusOK {
		t.Fatalf("move work to B: %d %v", status, moved)
	}
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "elsewhere.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(placeA); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, elsewhere, placeA)
	releaseOnce()

	created := <-answered
	if created.status == http.StatusCreated {
		record.waitFor(t, created.body["inventory"].(map[string]any)["id"].(string), "completed", "failed", "interrupted", "cancelled")
	}
	if _, err := os.Stat(arguments); err == nil && recordedListing(t, arguments).Source == placeA {
		t.Fatalf("createInventory = %d %v listed A, the place it read before the move", created.status, created.body)
	}
	if created.status != http.StatusBadRequest || errorCode(created.body) != "INVALID_PATH" {
		t.Fatalf("createInventory = %d %v, want 400 INVALID_PATH for the link at A it read", created.status, created.body)
	}
}
