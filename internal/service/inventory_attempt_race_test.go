// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// withListerOver makes record's handler serve through a lister composed by
// newInventoryLister over store, in place of the record's own.
func (record *listerRecord) withListerOver(t *testing.T, store storage.InventoryListStore) {
	t.Helper()
	backend := record.backend
	backend.Lister = newInventoryLister(store, backend.Service, backend.Refresher, record.home, record.home, listingRunner(record.home, store))
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.backend = backend
	record.serve = wiredServer(t, backend)
}

// noFolders plans no folder for a settlement a test writes itself.
func noFolders(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow {
	return nil
}

// settleOnReadStore is the record's store with a carrier that settles a
// canceling inventory before anyone reads it again: the settlement wins
// every race with what reads the inventory after its cancel.
type settleOnReadStore struct {
	storage.InventoryListStore
}

func (store settleOnReadStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	record, err := store.InventoryListStore.GetInventoryRecord(ctx, id)
	if err != nil || record.Status != storage.InventoryCanceling {
		return record, err
	}

	settlement := storage.ListingSettlement{
		ID:         id,
		StorageID:  record.StorageID,
		Attempt:    *record.Attempt,
		CancelSeen: true,
		Status:     storage.InventoryCanceled,
		FinishedAt: time.Now().UTC(),
	}
	if _, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil {
		return record, err
	}
	return store.InventoryListStore.GetInventoryRecord(ctx, id)
}

// TestCancelAnswersCancelingWhenTheSettlementFollowsAtOnce cancels a
// listing whose settlement commits before anything reads the inventory
// again: the cancel still answers it canceling, as its own write left it.
func TestCancelAnswersCancelingWhenTheSettlementFollowsAtOnce(t *testing.T) {
	skipWithoutSIGTERM(t)
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	record.withListerOver(t, settleOnReadStore{record.store})
	id := record.startListing(t)

	status, answer := record.attempt(t, id, "cancel")
	canceling := inventoryFromChange(t, status, answer, true)
	if canceling["status"] != "canceling" || canceling["finished_at"] != nil {
		t.Fatalf("cancelInventory = %d %v", status, canceling)
	}
}

// settledFirstStore is the record's store where every insert of a listing
// loses to another request's, whose listing has ended before the next read:
// no active inventory is ever found to join.
type settledFirstStore struct {
	storage.InventoryListStore
}

func (settledFirstStore) InsertPendingInventory(context.Context, storage.PendingInventory) (storage.InventoryRecord, bool, error) {
	return storage.InventoryRecord{}, false, nil
}

// TestACreateThatFindsNoListingToJoinAsksAgain creates a listing whose
// every insert loses to a listing that has ended before it is read: the
// answer is UNAVAILABLE, to be asked again, and never an empty inventory.
func TestACreateThatFindsNoListingToJoinAsksAgain(t *testing.T) {
	record := newListerRecord(t)
	record.withListerOver(t, settledFirstStore{record.store})

	status, answer := record.Create(t, "")
	swathtest.WantError(t, "createInventory with nothing to join", status, answer, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
}

// heldCheckStore is the record's store where the first resume's check 3
// (whether the storage is being listed) waits, once it has begun, until
// release is closed.
type heldCheckStore struct {
	storage.InventoryListStore
	once     sync.Once
	reads    atomic.Int32
	retried  chan struct{}
	start    chan struct{}
	launches atomic.Int32
	checking chan struct{}
	release  chan struct{}
}

func (store *heldCheckStore) ActiveInventory(ctx context.Context, id extid.StorageID) (storage.InventoryRecord, bool, error) {
	store.once.Do(func() {
		close(store.checking)
		<-store.release
	})
	return store.InventoryListStore.ActiveInventory(ctx, id)
}

// While the first resume is held in ActiveInventory, only the second can
// read the interrupted row. Its next read follows a failed claim.
func (store *heldCheckStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	select {
	case <-store.checking:
		if store.reads.Add(1) == 2 {
			close(store.retried)
		}
	default:
	}
	return store.InventoryListStore.GetInventoryRecord(ctx, id)
}

// Keep the winner pending until the loser has answered for that status.
func (store *heldCheckStore) StartInventoryAttempt(ctx context.Context, id extid.Payload, attempt int64, at time.Time) (bool, error) {
	store.launches.Add(1)
	<-store.start
	return store.InventoryListStore.StartInventoryAttempt(ctx, id, attempt, at)
}

// reply is one request's status and body.
type reply struct {
	status int
	body   map[string]any
}

// TestTheLoserOfTwoResumesIsRefusedForWhatTheWinnerMadeIt resumes an
// interrupted inventory twice at once, the second while the first is at
// its checks: the second waits for the first and is refused for the status
// the first left, never as interrupted.
func TestTheLoserOfTwoResumesIsRefusedForWhatTheWinnerMadeIt(t *testing.T) {
	skipWithoutSIGTERM(t)
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	store := &heldCheckStore{
		InventoryListStore: record.store,
		checking:           make(chan struct{}),
		release:            make(chan struct{}),
		retried:            make(chan struct{}),
		start:              make(chan struct{}),
	}
	// withListerOver joins the listing before this count is checked.
	t.Cleanup(func() {
		if launches := store.launches.Load(); launches != 1 {
			t.Errorf("resume launched %d attempts, want 1", launches)
		}
	})
	record.withListerOver(t, store)
	defer close(store.start)
	var requests sync.WaitGroup
	defer requests.Wait()
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()

	first, second := make(chan reply, 1), make(chan reply, 1)
	requests.Go(func() {
		status, body := record.attempt(t, id, "resume")
		first <- reply{status, body}
	})
	waitClosed(t, store.checking)
	requests.Go(func() {
		status, body := record.attempt(t, id, "resume")
		second <- reply{status, body}
	})
	select {
	case <-store.retried:
	case <-time.After(5 * time.Second):
		t.Fatal("second resume did not retry the held claim")
	}
	release()

	won := receive(t, first)
	pending := inventoryFromChange(t, won.status, won.body, true)
	if pending["status"] != "pending" {
		t.Fatalf("the first resumeInventory = %d %v", won.status, won.body)
	}
	lost := receive(t, second)
	failure, _ := lost.body["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if lost.status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_RESUMABLE" || details["reason"] != "status" || details["status"] != pending["status"] {
		t.Fatalf("the second resumeInventory = %d %v", lost.status, lost.body)
	}
}

// waitClosed waits until done is closed.
func waitClosed(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("not closed within 15s")
	}
}

// receive is the reply from answered, within 15s.
func receive(t *testing.T, answered <-chan reply) reply {
	t.Helper()
	select {
	case got := <-answered:
		return got
	case <-time.After(15 * time.Second):
		t.Fatal("no answer within 15s")
		return reply{}
	}
}

// pausedReadStore is the record's store where the first read of an
// inventory, once made, is answered only when release is closed: the
// request that made it goes on with what it read then.
type pausedReadStore struct {
	storage.InventoryListStore
	made    *atomic.Bool
	read    chan struct{}
	release chan struct{}
}

func (store pausedReadStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	record, err := store.InventoryListStore.GetInventoryRecord(ctx, id)
	if store.made.CompareAndSwap(false, true) {
		close(store.read)
		<-store.release
	}
	return record, err
}

// TestAResumeThatReadTheInventoryBeforeAnotherRanToItsEndIsRefusedForItsStatus
// resumes an interrupted inventory and holds the request once it has read
// it; another resume of it then runs to its end, and a new listing of the
// storage begins. The held resume is refused for the status the other left,
// completed, and not because the storage is being listed.
func TestAResumeThatReadTheInventoryBeforeAnotherRanToItsEndIsRefusedForItsStatus(t *testing.T) {
	skipWithoutSIGTERM(t)
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	store := pausedReadStore{InventoryListStore: record.store, made: &atomic.Bool{}, read: make(chan struct{}), release: make(chan struct{})}
	record.withListerOver(t, store)

	held := make(chan reply, 1)
	go func() {
		status, body := record.attempt(t, id, "resume")
		held <- reply{status, body}
	}()
	waitClosed(t, store.read)

	if status, resumed := record.attempt(t, id, "resume"); status != http.StatusOK {
		t.Fatalf("the other resumeInventory = %d %v", status, resumed)
	}
	if ended := record.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("the other resume's listing reads %v", ended)
	}
	t.Setenv(hangingListerVariable, "1")
	record.startListing(t)
	close(store.release)

	refused := receive(t, held)
	failure, _ := refused.body["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if refused.status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_RESUMABLE" || details["reason"] != "status" || details["status"] != "completed" {
		t.Fatalf("the held resumeInventory = %d %v", refused.status, refused.body)
	}
}
