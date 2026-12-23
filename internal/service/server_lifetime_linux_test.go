// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// TestServerCloseIsBoundedWhenASettlementHangs closes a server that
// carries a stopped listing it cannot settle: reading its result waits on
// a named pipe in place of its manifest. Close returns within its bound,
// while the record is still open, with an error that names the listing,
// carries the deadline and says the next reader settles it. The record
// closes once, only after the listing's worker has returned.
func TestServerCloseIsBoundedWhenASettlementHangs(t *testing.T) {
	stop, settle := listingStopAllowance, listingSettleAllowance
	listingStopAllowance, listingSettleAllowance = 200*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { listingStopAllowance, listingSettleAllowance = stop, settle })
	t.Setenv(hangingListerVariable, "1")

	work := t.TempDir()
	home := Home(filepath.Join(t.TempDir(), "home"))
	selected, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.backend.Lister.Close(context.Background()) })

	record := &listerRecord{backend: selected.backend, store: selected.store, serve: wiredServer(t, selected.backend), home: home, work: work}
	record.Lister = swathtest.Lister{Served: record}
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "kind": "filesystem", "settings": {"path": "`+work+`"}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}
	id := record.startListing(t)
	storageID := record.Inventory(t, id)["storage_id"].(string)
	manifest := filepath.Join(home.InventoriesDirectory(), storageID, id, "manifest.json")
	if err := syscall.Mkfifo(manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(home.InventoriesDirectory(), storageID, id+".owner")
	workerHeld, closes := recordCloses(t, selected, owner)

	closed := make(chan error, 1)
	go func() { closed <- selected.Close() }()
	select {
	case err = <-closed:
	case <-time.After(5 * time.Second):
		unblockPipe(t, manifest)
		t.Fatal("closing the server did not return within 5s of a 500ms bound")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("closing the server = %v, want context.DeadlineExceeded", err)
	}
	if err == nil || !strings.Contains(err.Error(), id) {
		t.Errorf("closing the server = %v, want an error naming %s", err, id)
	}
	if want := "left for the next reader to settle"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("closing the server = %v, want the diagnostic %q", err, want)
	}

	select {
	case <-workerHeld:
		unblockPipe(t, manifest)
		t.Fatal("the record closed while the listing's worker could still read it")
	default:
	}
	unblockPipe(t, manifest)
	select {
	case held := <-workerHeld:
		if held {
			t.Fatal("the record closed while the listing's worker could still read it")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the record did not close within 5s of the listing's worker being let go")
	}
	if n := closes.Load(); n != 1 {
		t.Fatalf("the record was closed %d times, want once", n)
	}
}

// recordCloses has the server's record close report on workerHeld
// whether the listing's worker still held its owner lock then, and count
// the calls in closes; it closes the record once.
func recordCloses(t *testing.T, selected *Server, owner string) (workerHeld <-chan bool, closes *atomic.Int32) {
	held := make(chan bool, 1)
	closes = new(atomic.Int32)
	closeRecord := selected.closeRecord
	selected.closeRecord = func() error {
		if closes.Add(1) > 1 {
			return nil
		}

		locked, err := swathlist.ProbeLock(owner)
		if err != nil {
			t.Error(err)
		}
		closeErr := closeRecord()
		held <- locked
		return closeErr
	}

	return held, closes
}
