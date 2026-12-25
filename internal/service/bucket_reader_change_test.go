// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// TestAReaderChangeIsRefusedForAListingStartedAfterItsCheck makes the
// client the reader of a Bucket and, once that patch has found no active
// inventory and before its transaction begins, starts a listing of the
// Bucket, by createInventory or by resumeInventory. The patch is refused
// with INVENTORY_ACTIVE and writes none of its members
// (api/v1/spec/api/updateStorage.md#a-new-reader).
func TestAReaderChangeIsRefusedForAListingStartedAfterItsCheck(t *testing.T) {
	skipWithoutSIGTERM(t)
	for _, start := range []string{"create", "resume"} {
		t.Run(start, func(t *testing.T) {
			t.Setenv(hangingListerVariable, "1")
			record := newListerRecord(t)
			bucket, orphan := record.addInterruptedBucket(t)

			// The service reads its clock after the patch has checked and
			// before the transaction begins.
			var active string
			clock := func() time.Time {
				if active == "" {
					active = record.startListingOf(t, start, orphan)
				}
				return time.Now()
			}
			patched := record.backend
			patched.Service = teststorage.New(record.store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, clock, nil)
			patched.Explore = teststorage.NewExplore(record.store, explore.Readers{}, nil)
			status, answer := wiredServer(t, patched)(http.MethodPatch, "/api/v1/storage/slow", `{"reader": "client", "description": "read by its client"}`)
			if active == "" {
				t.Fatal("no listing was started between the check and the transaction")
			}
			swathtest.WantError(t, "updateStorage", status, answer, http.StatusConflict, "INVENTORY_ACTIVE", map[string]any{"storage_id": bucket, "inventory_id": active})

			_, after := record.serve(http.MethodGet, "/api/v1/storage/slow", "")
			if after["reader"] != "server" || after["description"] != nil {
				t.Errorf("the Bucket after the refusal has the reader %v and the description %v, want server and none", after["reader"], after["description"])
			}
		})
	}
}

// addInterruptedBucket adds the Bucket slow, read by the server, with one
// interrupted inventory, and answers the IDs of both.
func (record *listerRecord) addInterruptedBucket(t *testing.T) (bucket, inventory string) {
	t.Helper()
	record.addHeldBucket(t, newHeldS3(t))
	inventory = extid.NewInventoryID(record.recordOrphanOf(t, "slow")).String()
	interrupted := record.Inventory(t, inventory)
	if interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	return interrupted["storage_id"].(string), inventory
}

// startListingOf starts a listing of the Bucket slow by createInventory, or
// by resumeInventory of the inventory interrupted, and answers its ID.
func (record *listerRecord) startListingOf(t *testing.T, start, interrupted string) string {
	t.Helper()
	status, answer := record.askForListing(t, start, interrupted)
	inventory, _ := answer["inventory"].(map[string]any)
	if inventory == nil || inventory["status"] != "pending" {
		t.Fatalf("%s = %d %v, want a pending inventory", start, status, answer)
	}
	return inventory["id"].(string)
}

// askForListing is the answer to createInventory of the Bucket slow, or to
// resumeInventory of the inventory interrupted.
func (record *listerRecord) askForListing(t *testing.T, start, interrupted string) (int, map[string]any) {
	t.Helper()
	if start == "resume" {
		return record.attempt(t, interrupted, "resume")
	}
	return record.serve(http.MethodPost, "/api/v1/storage/slow/inventories", "")
}
