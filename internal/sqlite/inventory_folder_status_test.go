// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestStatusChangesMoveTheFolderStatus interrupts a listing, whose folder
// its end registers, then resumes, starts and cancels it: after each
// transition the inventory's status and its folder's
// varve.inventory_status agree. A start before the folder is registered
// registers nothing.
func TestStatusChangesMoveTheFolderStatus(t *testing.T) {
	ctx := context.Background()
	fixture := newSettleFixture(t)
	id := extid.Payload{0xf5, 1}
	fixture.writeFile(t, filepath.Join(storage.InventoryFolder(fixture.home.Directory, fixture.bucket, id), "manifest.json"))
	if _, created, err := fixture.store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: fixture.bucket, RequestedAt: inventoryTestTime}); err != nil || !created {
		t.Fatalf("insert = (%t, %v)", created, err)
	}

	if started, err := fixture.store.StartInventoryAttempt(ctx, id, 1, inventoryTestTime.Add(time.Minute)); err != nil || !started {
		t.Fatalf("start attempt 1 = (%t, %v)", started, err)
	}
	if tags := fixture.tags(t, fixture.inventoryPath(id)); tags != nil {
		t.Fatalf("before its first end the folder has %v, want it unregistered", tags)
	}
	fixture.settle(t, fixture.ended(id, storage.InventoryInterrupted))
	fixture.statusAgrees(t, "interrupted", id, storage.InventoryInterrupted)

	resumeAttempt(t, fixture.store, fixture.bucket, id, 2, true)
	fixture.statusAgrees(t, "resumed", id, storage.InventoryPending)

	if started, err := fixture.store.StartInventoryAttempt(ctx, id, 2, inventoryTestTime.Add(time.Hour)); err != nil || !started {
		t.Fatalf("start attempt 2 = (%t, %v)", started, err)
	}
	fixture.statusAgrees(t, "started", id, storage.InventoryRunning)

	if _, requested, err := fixture.store.RequestListingCancel(ctx, id, inventoryTestTime.Add(2*time.Hour)); err != nil || !requested {
		t.Fatalf("cancel = (%t, %v)", requested, err)
	}
	fixture.statusAgrees(t, "cancelled", id, storage.InventoryCancelling)
}

// statusAgrees fails unless the inventory id and its folder's
// varve.inventory_status are both want after the step named.
func (fixture settleFixture) statusAgrees(t *testing.T, step string, id extid.Payload, want storage.InventoryStatus) {
	t.Helper()
	record, err := fixture.store.GetInventoryRecord(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	tag := fixture.tags(t, fixture.inventoryPath(id))["varve.inventory_status"]
	if record.Status != want || tag != string(want) {
		t.Fatalf("%s: inventory %s, folder varve.inventory_status %q, want both %s", step, record.Status, tag, want)
	}
}
