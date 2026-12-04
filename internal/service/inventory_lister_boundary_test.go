// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// workID is the ID of the record's Filesystem work.
func workID(t *testing.T, record *listerRecord) extid.StorageID {
	t.Helper()
	status, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
	if status != http.StatusOK {
		t.Fatalf("getStorage work = %d %v", status, work)
	}
	id, err := extid.ParseStorageID(work["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestARecoveredListingOfAnotherStorageCompletesNothing puts, in the
// folder of an inventory of work that no process carries, a whole listing
// that reached its end: of work, and of another Filesystem's root. The
// read that settles the inventory completes it from the listing of work,
// and from the other one neither completes it nor puts anything in use.
func TestARecoveredListingOfAnotherStorageCompletesNothing(t *testing.T) {
	for _, ofWork := range []bool{true, false} {
		name := map[bool]string{true: "of this storage", false: "of another storage"}[ofWork]
		t.Run(name, func(t *testing.T) {
			record := newListerRecord(t)
			orphan := record.recordOrphan(t)
			root := t.TempDir()
			if ofWork {
				root = record.work
			}
			folder := filepath.Join(record.home.InventoriesDirectory(), workID(t, record).String(), orphan)
			if err := os.CopyFS(folder, os.DirFS(refreshableDatasetAt(t, localFixture, root))); err != nil {
				t.Fatal(err)
			}

			settled := record.inventory(t, orphan)
			_, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
			if ofWork {
				if settled["status"] != "completed" || settled["result"] == nil {
					t.Fatalf("settled from a listing of work = %v", settled)
				}
				return
			}
			if settled["status"] == "completed" || settled["result"] != nil || settled["in_use"] != false || work["inventory_id"] != nil {
				t.Fatalf("settled from a listing of another storage = %v; work names %v in use", settled, work["inventory_id"])
			}
		})
	}
}

// refusingSource refuses the root of every listing once refuse is set,
// and counts the checks it refused.
type refusingSource struct {
	refuse  *atomic.Bool
	refused *atomic.Int32
}

func (source refusingSource) CheckFilesystemSource(context.Context, string) error {
	if !source.refuse.Load() {
		return nil
	}
	source.refused.Add(1)
	return errors.New("the root is not the Filesystem")
}

// TestCreateJoinsTheLiveListingBeforeItChecksTheSource holds a listing of
// work, then makes every check of work's root fail: a second
// createInventory joins the live listing without checking the root, and
// once the listing has stopped, a create is refused by that check.
func TestCreateJoinsTheLiveListingBeforeItChecksTheSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hanging lister stops on SIGTERM, which Windows does not send")
	}
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	source := refusingSource{refuse: &atomic.Bool{}, refused: &atomic.Int32{}}
	backend := record.backend
	backend.Lister = newInventoryLister(backend.Store, backend.Service, backend.Refresher, record.home, record.home).CheckingSource(source)
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)

	source.refuse.Store(true)
	status, joined := record.create(t, "")
	inventory, _ := joined["inventory"].(map[string]any)
	if status != http.StatusOK || joined["created"] != false || inventory["id"] != id {
		t.Fatalf("a second createInventory with the root refused = %d %v", status, joined)
	}
	if refused := source.refused.Load(); refused != 0 {
		t.Fatalf("the join checked the root %d times", refused)
	}

	_ = backend.Lister.Close(context.Background())
	if status, answer := record.create(t, ""); status == http.StatusCreated || status == http.StatusOK || source.refused.Load() != 1 {
		t.Fatalf("createInventory after the listing stopped = %d %v, root refused %d times", status, answer, source.refused.Load())
	}
}

// heldInsertStore is the record's store whose first InsertPendingInventory
// says so on reached and waits for release before it writes.
type heldInsertStore struct {
	storage.InventoryListStore
	first   *atomic.Bool
	reached chan struct{}
	release chan struct{}
}

func (store heldInsertStore) InsertPendingInventory(ctx context.Context, row storage.PendingInventory) (storage.InventoryRecord, bool, error) {
	if store.first.CompareAndSwap(false, true) {
		store.reached <- struct{}{}
		<-store.release
	}
	return store.InventoryListStore.InsertPendingInventory(ctx, row)
}

// TestCreateThatLosesTheInsertJoinsTheWinnerAndLeavesNothing holds a
// create after it found no active listing and took its folder, until
// another create has started a listing of the storage. The held create
// loses its insert and answers the winner, not created, and leaves no
// inventory and no folder of its own.
func TestCreateThatLosesTheInsertJoinsTheWinnerAndLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hanging lister stops on SIGTERM, which Windows does not send")
	}
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	id := workID(t, record)
	store := heldInsertStore{InventoryListStore: record.backend.Store, first: &atomic.Bool{}, reached: make(chan struct{}, 1), release: make(chan struct{})}
	backend := record.backend
	lister := newInventoryLister(store, backend.Service, backend.Refresher, record.home, record.home)
	t.Cleanup(func() { _ = lister.Close(context.Background()) })
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()

	type answer struct {
		record  storage.InventoryRecord
		created bool
		err     error
	}
	held := make(chan answer, 1)
	go func() {
		inventory, created, err := lister.Create(context.Background(), id, storage.InventoryCreateRequest{})
		held <- answer{inventory, created, err}
	}()
	select {
	case <-store.reached:
	case <-time.After(30 * time.Second):
		t.Fatal("the first create never reached its insert")
	}

	winner, created, err := lister.Create(context.Background(), id, storage.InventoryCreateRequest{})
	if err != nil || !created {
		t.Fatalf("the winning create = (%+v, %t, %v)", winner, created, err)
	}
	release()
	loser := <-held
	if loser.err != nil || loser.created || loser.record.ID != winner.ID {
		t.Fatalf("the losing create = (%s, %t, %v), want %s", extid.NewInventoryID(loser.record.ID), loser.created, loser.err, extid.NewInventoryID(winner.ID))
	}

	if page := record.inventoriesOf(t, "storage=work"); page["total"] != 1.0 {
		t.Fatalf("listInventories of work = %v", page)
	}
	entries, err := os.ReadDir(filepath.Join(record.home.InventoriesDirectory(), id.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), extid.NewInventoryID(winner.ID).String()) {
			t.Errorf("the storage's folder holds %s, not the winner's", entry.Name())
		}
	}
}

// TestAnImportDuringAListingIsReplacedWhenTheListingSettles holds a
// listing of work before it lists, imports a listing of work with use
// meanwhile, then lets the listing run: the import is in use until the
// listing settles, and the listing, committed later, is in use after.
func TestAnImportDuringAListingIsReplacedWhenTheListingSettles(t *testing.T) {
	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	release := filepath.Join(signals, "release")
	t.Setenv(readyFileVariable, ready)
	t.Setenv(releaseFileVariable, release)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	record := newListerRecord(t)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	listed := answer["inventory"].(map[string]any)["id"].(string)
	waitForFile(t, ready)

	dataset := refreshableDatasetAt(t, localFixture, record.work)
	body := inventoryImportForUse(t, dataset)
	status, imported := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", body)
	importedInventory, _ := imported["inventory"].(map[string]any)
	importedID, _ := importedInventory["id"].(string)
	if status != http.StatusCreated || importedInventory["in_use"] != true {
		t.Fatalf("importInventory with use = %d %v", status, imported)
	}
	if held := record.inventory(t, listed); held["status"] != "pending" && held["status"] != "running" {
		t.Fatalf("the listing held before it lists is %v", held)
	}
	if _, work := record.serve(http.MethodGet, "/api/v1/storage/work", ""); work["inventory_id"] != importedID {
		t.Fatalf("while the listing is held, work names %v in use, want the import %s", work["inventory_id"], importedID)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ended := record.waitFor(t, listed, "completed", "failed", "interrupted", "cancelled")
	if ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("the listing ended %v", ended)
	}
	if _, work := record.serve(http.MethodGet, "/api/v1/storage/work", ""); work["inventory_id"] != listed {
		t.Fatalf("after the listing settled, work names %v in use, want %s", work["inventory_id"], listed)
	}
	if replaced := record.inventory(t, importedID); replaced["in_use"] != false {
		t.Fatalf("the import after the listing settled = %v", replaced)
	}
}
