// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryResumeClearsOldCancelRequest(t *testing.T) {
	home, backend, listener, storageID := openWorkInventoryRecord(t, testtemp.ResolvedDir(t))

	ctx := t.Context()
	now := time.Now()
	payload := extid.Payload{0xe3, 1}
	id := extid.NewInventoryID(payload).String()
	if err := os.MkdirAll(filepath.Join(home.InventoriesDirectory(), storageID.String(), id), 0o700); err != nil {
		t.Fatal(err)
	}
	pending := storage.PendingInventory{ID: payload, StorageID: storageID, RequestedAt: now}
	if _, inserted, err := recordStore(t, backend).InsertPendingInventory(ctx, pending); err != nil || !inserted {
		t.Fatalf("insert pending = (%t, %v)", inserted, err)
	}
	if ok, err := recordStore(t, backend).StartInventoryAttempt(ctx, payload, 1, now); err != nil || !ok {
		t.Fatalf("start attempt = (%t, %v)", ok, err)
	}
	if _, ok, err := recordStore(t, backend).RequestListingCancel(ctx, payload, now); err != nil || !ok {
		t.Fatalf("request cancel = (%t, %v)", ok, err)
	}

	ended := storage.ListingSettlement{ID: payload, StorageID: storageID, Attempt: 1, CancelSeen: true, Status: storage.InventoryInterrupted, FinishedAt: now}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if ok, _, err := recordStore(t, backend).SettleListing(ctx, ended, "", noFolders); err != nil || !ok {
		t.Fatalf("interrupt attempt = (%t, %v)", ok, err)
	}

	got := runAgainst(t, listener, "inventory", "resume", id, "-o", "json")
	var resumed struct {
		Changed   bool
		Inventory struct {
			Status            string
			Attempt           int
			CancelRequestedAt *string `json:"cancel_requested_at"`
		}
	}
	if err := json.Unmarshal([]byte(got.stdout), &resumed); err != nil {
		t.Fatalf("decode resume receipt: %v (stderr %q)", err, got.stderr)
	}
	if !resumed.Changed {
		t.Fatalf("resume did not report a change: %s", got.stdout)
	}
	if resumed.Inventory.Status != "completed" {
		t.Fatalf("resume status = %q, want completed", resumed.Inventory.Status)
	}
	if resumed.Inventory.CancelRequestedAt != nil {
		t.Fatal("resume receipt retained the previous attempt's cancel_requested_at")
	}
	if got.exit != 0 || resumed.Inventory.Attempt != 2 {
		t.Fatalf("resume exit %d, receipt %s", got.exit, got.stdout)
	}
}

func TestInventoryCancelDoesNotCountSettlement(t *testing.T) {
	home, backend, listener, storageID := openWorkInventoryRecord(t, testtemp.ResolvedDir(t))

	payload := extid.Payload{0xe3, 1}
	id := extid.NewInventoryID(payload).String()
	if err := os.MkdirAll(filepath.Join(home.InventoriesDirectory(), storageID.String(), id), 0o700); err != nil {
		t.Fatal(err)
	}
	pending := storage.PendingInventory{ID: payload, StorageID: storageID, RequestedAt: time.Now()}
	if _, inserted, err := recordStore(t, backend).InsertPendingInventory(t.Context(), pending); err != nil || !inserted {
		t.Fatalf("insert pending = (%t, %v)", inserted, err)
	}

	got := runAgainst(t, listener, "inventory", "cancel", id, "-o", "json")
	var receipt struct {
		Changed   *bool
		Inventory struct {
			Status            string
			CancelRequestedAt *string `json:"cancel_requested_at"`
		}
	}
	if err := json.Unmarshal([]byte(got.stdout), &receipt); err != nil {
		t.Fatalf("decode cancel receipt: %v (stderr %q)", err, got.stderr)
	}
	if got.exit != 0 || receipt.Changed == nil || *receipt.Changed || receipt.Inventory.Status != "interrupted" || receipt.Inventory.CancelRequestedAt != nil {
		t.Fatalf("cancel should report settlement without a stop request: exit %d, stdout %s", got.exit, got.stdout)
	}
}
