// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// openOrphanRead records an inventory no process carries, closes the
// record, and opens it again through OpenReadBackend, as `varve inventory
// show` does; it returns the inventory's ID and the server over that
// backend, with the function OpenReadBackend returned.
func openOrphanRead(t *testing.T) (*listerRecord, string, func(method, target, body string) (int, map[string]any), func() error) {
	t.Helper()
	return openOrphanReadWith(t, testOptions())
}

// openOrphanReadWith is openOrphanRead with construction-time options for the
// read backend.
func openOrphanReadWith(t *testing.T, options Options) (*listerRecord, string, func(method, target, body string) (int, map[string]any), func() error) {
	t.Helper()
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	backend, closeRead, err := OpenReadBackendWith(t.Context(), record.home, "test", options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRead() })
	return record, id, wiredServer(t, backend), closeRead
}

// TestClosingTheReadRecordEndsASettlementWaitingToOpenIt closes, through
// the function OpenReadBackend returns, a record whose read is settling an
// inventory and waits, with no deadline of its own, to open the record for
// writing: the close ends that open and returns at once.
func TestClosingTheReadRecordEndsASettlementWaitingToOpenIt(t *testing.T) {
	opening := make(chan struct{})
	options := testOptions()
	options.openSettling = func(ctx context.Context, path string) (*sqlite.Store, error) {
		close(opening)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, id, serve, closeRead := openOrphanReadWith(t, options)

	read := make(chan reply, 1)
	go func() {
		status, body := serve(http.MethodGet, "/api/v1/inventories/"+id, "")
		read <- reply{status, body}
	}()
	waitClosed(t, opening)

	closed := make(chan error, 1)
	go func() { closed <- closeRead() }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the read record did not return within 5s while a settlement waited to open it")
	}
	if answered := receive(t, read); answered.status == http.StatusOK {
		t.Fatalf("the read whose settlement the close ended = %d %v", answered.status, answered.body)
	}
}

// TestASettlementThroughTheReadRecordSetsNothingUp settles, through the
// read record, an inventory no process carries: the record's folder and
// database keep their permissions, and no migration lock is made. A record
// moved away before the settlement is not made again in its place.
func TestASettlementThroughTheReadRecordSetsNothingUp(t *testing.T) {
	record, id, serve, _ := openOrphanRead(t)
	database := record.home.DatabasePath()
	lock := database + ".migrate.lock"
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(database), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(database, 0o640); err != nil {
		t.Fatal(err)
	}

	modes := map[string]os.FileMode{filepath.Dir(database): 0o750 | os.ModeDir, database: 0o640}
	if runtime.GOOS == "windows" {
		for path := range modes {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			modes[path] = info.Mode()
		}
	}

	if status, settled := serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK || settled["status"] != "interrupted" {
		t.Fatalf("getInventory through the read record = %d %v", status, settled)
	}
	for path, want := range modes {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Fatalf("after the settlement %s is %v, want %v", path, info.Mode(), want)
		}
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("the settlement made the migration lock: %v", err)
	}

	var missing string
	var attempted bool
	var openErr error
	var expectedDB string
	otherOptions := testOptions()
	if runtime.GOOS == "windows" {
		// SQLite's open read handle prevents renaming the database on Windows.
		missing = filepath.Join(t.TempDir(), "missing.db")
		otherOptions.openSettling = func(ctx context.Context, path string) (*sqlite.Store, error) {
			if path != expectedDB {
				t.Fatalf("settlement opened %q, want %q", path, expectedDB)
			}
			attempted = true
			store, err := sqlite.OpenExisting(ctx, missing)
			openErr = err
			return store, err
		}
	}
	other, otherID, serveOther, _ := openOrphanReadWith(t, otherOptions)
	expectedDB = other.home.DatabasePath()
	if runtime.GOOS != "windows" {
		missing = expectedDB
		if err := os.Rename(expectedDB, expectedDB+".moved"); err != nil {
			t.Fatal(err)
		}
	}

	serveOther(http.MethodGet, "/api/v1/inventories/"+otherID, "")
	if runtime.GOOS == "windows" && (!attempted || !errors.Is(openErr, fs.ErrNotExist)) {
		t.Fatalf("inventory GET's settlement open = (%v, %v), want an attempt at the absent database", attempted, openErr)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("the settlement made a record at the absent path: %v", err)
	}
}

// settleReply is what a settlement through the settling store answered.
type settleReply struct {
	settled bool
	err     error
}

// TestClosingTheSettlingStoreWaitsForASettlementInProgress holds a
// settlement inside its transaction on the record opened for writing and
// closes the store meanwhile: once every goroutine of the test is blocked
// (synctest.Wait), the close has not returned; it returns once the hold is
// released, and the settlement has then committed.
func TestClosingTheSettlingStoreWaitsForASettlementInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := newListerRecord(t)
		id, err := extid.ParseInventoryID(record.recordOrphan(t))
		if err != nil {
			t.Fatal(err)
		}
		storageID := record.WorkID(t)
		if err := record.closeRecord(); err != nil {
			t.Fatal(err)
		}
		read, exists, err := sqlite.OpenRead(t.Context(), record.home.DatabasePath())
		if err != nil || !exists {
			t.Fatalf("open the record to read it: %t, %v", exists, err)
		}
		t.Cleanup(func() { _ = read.Close() })
		settling := newSettlingStore(read, record.home.DatabasePath())

		holding := make(chan struct{})
		release := make(chan struct{})
		hold := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow {
			close(holding)
			<-release
			return nil
		}
		settlement := storage.ListingSettlement{ID: id.Payload, StorageID: storageID, Attempt: 1, Status: storage.InventoryInterrupted, FinishedAt: time.Now().UTC()}
		answered := make(chan settleReply, 1)
		go func() {
			settled, _, err := settling.SettleListing(context.Background(), settlement, string(record.home), hold)
			answered <- settleReply{settled, err}
		}()
		select {
		case <-holding:
		case got := <-answered:
			t.Fatalf("the settlement was never held: %+v", got)
		}

		closed := make(chan error, 1)
		go func() { closed <- settling.closeWritable() }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("the close returned while the settlement was held: %v", err)
		default:
		}

		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		settled, err := read.GetInventoryRecord(t.Context(), id.Payload)
		if err != nil || settled.Status != storage.InventoryInterrupted {
			t.Fatalf("when the close returned the inventory was %s, %v", settled.Status, err)
		}
		if got := <-answered; !got.settled || got.err != nil {
			t.Fatalf("the settlement held across the close = %+v", got)
		}
	})
}
