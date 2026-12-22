// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// openWorkInventoryRecord opens a record and serves its registered work Filesystem.
func openWorkInventoryRecord(t *testing.T, root string) (service.Home, server.Backend, *httptest.Server, extid.StorageID) {
	t.Helper()
	t.Setenv("VARVE_OUTPUT", "")
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	home := service.Home(t.TempDir())
	backend := (&testRecord{home: home}).open(t)
	handler := service.NewAPIHandler(backend)
	listener := httptest.NewServer(handler)
	t.Cleanup(listener.Close)

	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"kind":"filesystem","slug":"work","settings":{"path":%q}}`, root)
	added, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil || added.JSON201 == nil {
		t.Fatalf("add work: %v, %+v", err, added)
	}
	storageID, err := extid.ParseStorageID(added.JSON201.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}

	return home, backend, listener, storageID
}

// TestInventoryResumeClearsOldCancelRequest resumes a listing whose
// interrupted attempt had a stop requested: the receipt is of the second
// attempt, completed, with no cancel_requested_at of the first. It checks
// the server's answer through the local client; the rule belongs to the
// service, whose tests do not cover it yet.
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

// TestInventoryCancelDoesNotCountSettlement cancels a listing that has not
// started: it is settled interrupted at once, the receipt says nothing
// changed and it has no cancel_requested_at. It checks the server's answer
// through the local client; the rule belongs to the service, whose tests
// do not cover it yet.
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
