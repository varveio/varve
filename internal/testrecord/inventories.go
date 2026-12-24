// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// inventoryRules are the rules of the record's inventories: a managed
// inventory's first steps, an external one's import, their reads and
// pages, and the deletions refused (storage.InventoryListStore,
// storage.InventoryImportStore, storage.InventoryDeletionStore and the
// server's inventory reads).
var inventoryRules = []rule{
	{"ReadsOfNone", testInventoryReadsOfNone, core},
	{"Pending", testPendingInventory, core},
	{"Attempt", testInventoryAttempt, core},
	{"External", testExternalInventory, core},
	{"Pages", testInventoryPages, core},
	{"ListingSettlement", testListingSettlement, core},
	{"InterruptedListing", testInterruptedListing, core},
}

// testInventoryReadsOfNone reads inventories the record does not hold:
// storage.ErrInventoryNotFound by ID, none active or attached, and
// storage.ErrStorageNotFound for the inventories of a storage it does not
// hold.
func testInventoryReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	unknown := extid.Payload{'i', 99}

	_, err := r.store.GetInventoryRecord(r.ctx(), unknown)
	wantIs(t, "GetInventoryRecord", err, storage.ErrInventoryNotFound)
	_, err = r.store.UsableInventory(r.ctx(), unknown)
	wantIs(t, "UsableInventory", err, storage.ErrInventoryNotFound)
	held := r.everything()
	_, _, err = r.store.DeleteInventory(r.ctx(), unknown, "")
	wantIs(t, "DeleteInventory", err, storage.ErrInventoryNotFound)
	wantHeld(t, "after the refusal", r.everything(), held)
	unknownStorage := storageID(extid.Bucket, extid.Payload{'b', 99})
	_, _, err = r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{Storage: &unknownStorage}, nil, 10)
	wantIs(t, "ListInventoryRecords of an unknown storage", err, storage.ErrStorageNotFound)

	if _, found, err := r.store.ActiveInventory(r.ctx(), lake); found || err != nil {
		t.Errorf("ActiveInventory = (%t, %v), want none", found, err)
	}
	if _, found, err := r.store.GetInventoryHandle(r.ctx(), lake); found || err != nil {
		t.Errorf("GetInventoryHandle = (%t, %v), want none", found, err)
	}
	active, err := r.store.ActiveManagedInventories(r.ctx())
	wantNone(t, "ActiveManagedInventories", active, err)
	listed, total, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{}, nil, 10)
	wantNone(t, "ListInventoryRecords", listed, err)
	if total != 0 {
		t.Errorf("ListInventoryRecords total = %d, want 0", total)
	}
}

// testPendingInventory records a managed inventory beside a completed
// external one: it is pending at its first attempt, neither started nor
// finished, and read so by every read, the only active one, and a second
// request for the same storage while it is active records nothing and
// answers it. An active inventory cannot be deleted (INVENTORY_ACTIVE),
// and the refusal returns no listing files to remove. Settled while still
// pending (SettleListing), it completes; put in use, it cannot be deleted
// either (INVENTORY_IN_USE), and that refusal returns no listing files.
func testPendingInventory(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	// A completed external inventory of the same storage is no active one.
	outside, _ := r.external(lake, "gs://inventories/lake", 1, 0)
	first := r.pending(lake, 1)
	if first.Status != storage.InventoryPending || first.Ownership != storage.InventoryManaged || !same(first.Attempt, new(int64(1))) ||
		first.StorageID != lake || !first.CreatedAt.Equal(at(1)) || first.AttemptStartedAt != nil || first.FinishedAt != nil {
		t.Errorf("InsertPendingInventory = %s, want pending at attempt 1, created at %v, neither started nor finished", format(first), at(1))
	}

	held := r.everything()
	again, created, err := r.store.InsertPendingInventory(r.ctx(), storage.PendingInventory{ID: r.payload('i'), StorageID: lake, RequestedAt: at(2)})
	if err != nil || created || again.ID != first.ID {
		t.Errorf("second InsertPendingInventory = (%s, %t, %v), want the first, not created", format(again), created, err)
	}
	wantHeld(t, "after the second request", r.everything(), held)

	read, err := r.store.GetInventoryRecord(r.ctx(), first.ID)
	if err != nil {
		t.Fatalf("GetInventoryRecord = %v", err)
	}
	wantSame(t, "GetInventoryRecord", read, first)
	active, found, err := r.store.ActiveInventory(r.ctx(), lake)
	if err != nil || !found {
		t.Fatalf("ActiveInventory = (%t, %v)", found, err)
	}
	wantSame(t, "ActiveInventory", active, first)
	managed, err := r.store.ActiveManagedInventories(r.ctx())
	if err != nil {
		t.Fatalf("ActiveManagedInventories = %v", err)
	}
	wantSame(t, "ActiveManagedInventories", managed, []storage.InventoryRecord{first})

	_, listings, err := r.store.DeleteInventory(r.ctx(), first.ID, "")
	wantCode(t, "DeleteInventory of an active inventory", err, apierr.CodeInventoryActive)
	if listings != nil {
		t.Errorf("DeleteInventory of an active inventory returned listing files %s, want none", format(listings))
	}
	if _, err := r.store.GetInventoryRecord(r.ctx(), first.ID); err != nil {
		t.Errorf("GetInventoryRecord after a refused delete = %v", err)
	}
	wantHeld(t, "after the refusal of the active one", r.everything(), held)

	settled, completed, err := r.settle(storage.ListingSettlement{ID: first.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(3), Result: listingResult(2, 3)})
	if err != nil || !settled || completed.Status != storage.InventoryCompleted {
		t.Fatalf("SettleListing of the pending inventory = (%t, %v), reads %s; want completed", settled, err, format(completed))
	}
	r.use(lake, completed, 4)
	// The suite's stores have no home, which a snapshot of a managed one in
	// use needs.
	inUse := r.readInventory(first.ID)
	_, listings, err = r.store.DeleteInventory(r.ctx(), first.ID, "")
	wantCode(t, "DeleteInventory of the managed inventory in use", err, apierr.CodeInventoryInUse)
	if listings != nil {
		t.Errorf("DeleteInventory of the managed inventory in use returned listing files %s, want none", format(listings))
	}
	if _, err := r.store.GetInventoryRecord(r.ctx(), first.ID); err != nil {
		t.Errorf("GetInventoryRecord after the refused delete of the inventory in use = %v", err)
	}
	wantSame(t, "the inventory in use after the refusal", r.readInventory(first.ID), inUse)
	r.wantInventories("after the refusal of the one in use", lake, outside.ID, first.ID)
}

// testInventoryAttempt moves managed inventories through their first
// steps: one is marked starting, which it then reads, and started only at
// its own attempt and only while pending, and a cancel is asked of it
// only while it is pending or running.
func testInventoryAttempt(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	pool := r.addBucket(r.gcsBucket("pool", "pool"))
	inventory := r.pending(lake, 1)
	waiting := r.pending(pool, 1)

	read := func(id extid.Payload) storage.InventoryRecord {
		t.Helper()
		record, err := r.store.GetInventoryRecord(r.ctx(), id)
		if err != nil {
			t.Fatalf("GetInventoryRecord = %v", err)
		}
		return record
	}
	for _, step := range []struct {
		name string
		do   func() (bool, error)
		want bool
		// check is what the inventory reads after the step.
		check func(storage.InventoryRecord) bool
	}{
		{"MarkStartingAnotherAttempt", func() (bool, error) { return r.store.MarkInventoryStarting(r.ctx(), inventory.ID, 2) }, false,
			func(record storage.InventoryRecord) bool { return record.Stage == "" }},
		{"MarkStarting", func() (bool, error) { return r.store.MarkInventoryStarting(r.ctx(), inventory.ID, 1) }, true,
			func(record storage.InventoryRecord) bool {
				return record.Status == storage.InventoryPending && record.Stage == storage.InventoryStageStarting
			}},
		{"StartAnotherAttempt", func() (bool, error) { return r.store.StartInventoryAttempt(r.ctx(), inventory.ID, 2, at(2)) }, false,
			func(record storage.InventoryRecord) bool { return record.Status == storage.InventoryPending }},
		{"Start", func() (bool, error) { return r.store.StartInventoryAttempt(r.ctx(), inventory.ID, 1, at(2)) }, true,
			func(record storage.InventoryRecord) bool {
				return record.Status == storage.InventoryRunning && same(record.AttemptStartedAt, new(at(2)))
			}},
		{"StartAgain", func() (bool, error) { return r.store.StartInventoryAttempt(r.ctx(), inventory.ID, 1, at(3)) }, false,
			func(record storage.InventoryRecord) bool { return same(record.AttemptStartedAt, new(at(2))) }},
		{"MarkStartingWhileRunning", func() (bool, error) { return r.store.MarkInventoryStarting(r.ctx(), inventory.ID, 1) }, false,
			func(record storage.InventoryRecord) bool { return record.Status == storage.InventoryRunning }},
	} {
		held := r.everything()
		got, err := step.do()
		if err != nil || got != step.want {
			t.Errorf("%s = (%t, %v), want %t", step.name, got, err, step.want)
		}
		if record := read(inventory.ID); !step.check(record) {
			t.Errorf("after %s the inventory reads %s", step.name, format(record))
		}
		if !step.want {
			wantHeld(t, "after "+step.name, r.everything(), held)
		}
	}

	for _, cancel := range []struct {
		name   string
		id     extid.Payload
		status storage.InventoryStatus
	}{
		{"Running", inventory.ID, storage.InventoryRunning},
		{"Pending", waiting.ID, storage.InventoryPending},
	} {
		canceling, asked, err := r.store.RequestListingCancel(r.ctx(), cancel.id, at(4))
		if err != nil || !asked || canceling.Status != storage.InventoryCanceling || !same(canceling.CancelRequestedAt, new(at(4))) {
			t.Errorf("RequestListingCancel of a %s inventory = (%s, %t, %v), want canceling, asked at %v", cancel.name, format(canceling), asked, err, at(4))
		}
		wantSame(t, "GetInventoryRecord after the cancel", read(cancel.id), canceling)
		held := r.everything()
		if _, asked, err := r.store.RequestListingCancel(r.ctx(), cancel.id, at(5)); asked || err != nil {
			t.Errorf("second RequestListingCancel of a %s inventory = (%t, %v), want not asked", cancel.name, asked, err)
		}
		wantHeld(t, "after the second cancel", r.everything(), held)
	}
}

// testExternalInventory imports an external inventory: it is completed,
// external and found by its storage, location and manifest; the same
// listing imported again records nothing and answers it; another manifest
// at the same location is another inventory, and one not imported is
// found nowhere. A new one is not in use; put in use, it cannot be deleted
// (INVENTORY_IN_USE), and the refusal returns no listing files. One of a
// key prefix keeps the prefix. One not in use is deleted, with no listing
// files to remove.
func testExternalInventory(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))

	first, created := r.external(lake, "gs://inventories/lake", 1, 1)
	if !created || first.Status != storage.InventoryCompleted || first.Ownership != storage.InventoryExternal || first.InUse ||
		!same(first.Location, new("gs://inventories/lake")) || first.Result == nil || first.Result.ManifestSHA256 != manifest(1) {
		t.Errorf("InsertExternalInventory = %s, want a completed external inventory", format(first))
	}
	held := r.everything()
	again, created := r.external(lake, "gs://inventories/lake", 1, 2)
	if created || again.ID != first.ID {
		t.Errorf("the same listing imported again = (%s, %t), want the first, not created", format(again), created)
	}
	wantHeld(t, "after the same listing again", r.everything(), held)
	other, created := r.external(lake, "gs://inventories/lake", 2, 3)
	if !created || other.ID == first.ID {
		t.Errorf("another manifest = (%s, %t), want another inventory", format(other), created)
	}
	if _, total, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{}, nil, 10); err != nil || total != 2 {
		t.Errorf("ListInventoryRecords = (%d, %v), want the two manifests' inventories alone", total, err)
	}

	found, ok, err := r.store.FindExternalInventory(r.ctx(), lake, "gs://inventories/lake", manifest(1))
	if err != nil || !ok {
		t.Fatalf("FindExternalInventory = (%t, %v)", ok, err)
	}
	wantSame(t, "FindExternalInventory", found, first)
	if _, ok, err := r.store.FindExternalInventory(r.ctx(), lake, "gs://elsewhere", manifest(1)); ok || err != nil {
		t.Errorf("FindExternalInventory elsewhere = (%t, %v), want none", ok, err)
	}
	if _, ok, err := r.store.FindExternalInventory(r.ctx(), lake, "gs://inventories/lake", manifest(3)); ok || err != nil {
		t.Errorf("FindExternalInventory of a manifest not imported = (%t, %v), want none", ok, err)
	}
	read, err := r.store.GetInventoryRecord(r.ctx(), first.ID)
	if err != nil {
		t.Fatalf("GetInventoryRecord = %v", err)
	}
	wantSame(t, "GetInventoryRecord", read, first)

	r.use(lake, first, 4)
	held = r.everything()
	_, listings, err := r.store.DeleteInventory(r.ctx(), first.ID, "")
	wantCode(t, "DeleteInventory of the inventory in use", err, apierr.CodeInventoryInUse)
	if listings != nil {
		t.Errorf("DeleteInventory of the inventory in use returned listing files %s, want none", format(listings))
	}
	if _, err := r.store.GetInventoryRecord(r.ctx(), first.ID); err != nil {
		t.Errorf("GetInventoryRecord after a refused delete = %v", err)
	}
	wantHeld(t, "after the refusal", r.everything(), held)

	deleted, listings, err := r.store.DeleteInventory(r.ctx(), other.ID, "")
	if err != nil || deleted.ID != other.ID || deleted.Ownership != storage.InventoryExternal || len(listings) != 0 {
		t.Errorf("DeleteInventory of an external inventory not in use = (%s, %s, %v), want it, with no listing files", format(deleted), format(listings), err)
	}
	_, err = r.store.GetInventoryRecord(r.ctx(), other.ID)
	wantIs(t, "GetInventoryRecord after the delete", err, storage.ErrInventoryNotFound)

	scoped := storage.ExternalInventory{
		ID:          r.payload('i'),
		StorageID:   lake,
		Location:    "gs://inventories/lake-lab/",
		ImportedAt:  at(5),
		ScopePrefix: "lab/",
		Snapshot:    []byte("{}"),
		Result:      storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), SizeBytes: new(int64(0)), ListingFinishedAt: at(5), ManifestSHA256: manifest(4)},
	}
	if _, created, err := r.store.InsertExternalInventory(r.ctx(), scoped); err != nil || !created {
		t.Fatalf("InsertExternalInventory of a key prefix = (%t, %v)", created, err)
	}
	if got, err := r.store.GetInventoryRecord(r.ctx(), scoped.ID); err != nil || !same(got.ScopePrefix, new("lab/")) || got.InUse {
		t.Errorf("GetInventoryRecord of a key prefix's inventory = (%s, %v), want lab/ kept, not in use", format(got), err)
	}
}

// testInventoryPages pages through the inventories, of every storage or
// one: newest first, a page after the key of the last one of the page
// before, with the count of every page. The inventories are created out of
// the order of their IDs, so that a store that orders by ID alone fails.
//
// Two inventories created at one time come in descending ID order, as
// listInventories in the HTTP contract states.
func testInventoryPages(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	pool := r.addBucket(r.gcsBucket("pool", "pool"))
	var ids []extid.Payload
	for _, write := range []struct {
		id      extid.StorageID
		n, when int
	}{{lake, 1, 5}, {pool, 1, 1}, {lake, 2, 3}, {pool, 2, 3}, {lake, 3, 2}} {
		inventory, _ := r.external(write.id, "gs://inventories/"+write.id.String(), write.n, write.when)
		ids = append(ids, inventory.ID)
	}

	for _, test := range []struct {
		name   string
		filter storage.InventoryFilter
		want   []extid.Payload
	}{
		{"Every", storage.InventoryFilter{}, []extid.Payload{ids[0], ids[3], ids[2], ids[4], ids[1]}},
		{"OneStorage", storage.InventoryFilter{Storage: &lake}, []extid.Payload{ids[0], ids[2], ids[4]}},
	} {
		for _, limit := range []int{1, 2, 10} {
			var after *storage.InventoryKey
			got := readPages(t, len(test.want), func(int) ([]extid.Payload, bool) {
				listed, total, err := r.store.ListInventoryRecords(r.ctx(), test.filter, after, limit)
				if err != nil || total != int64(len(test.want)) || len(listed) > limit {
					t.Fatalf("%s by %d: ListInventoryRecords = (%d rows, %d, %v)", test.name, limit, len(listed), total, err)
				}
				var page []extid.Payload
				for _, inventory := range listed {
					page = append(page, inventory.ID)
				}
				if len(listed) < limit {
					return page, false
				}
				last := listed[len(listed)-1]
				after = &storage.InventoryKey{CreatedAt: last.CreatedAt, ID: last.ID}
				return page, true
			})
			if !same(got, test.want) {
				t.Errorf("%s by %d: pages = %s, want %s", test.name, limit, format(got), format(test.want))
			}
		}
	}
}

// noFolders is a settlement's own-folder rows when it writes none.
func noFolders(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }

// listingResult is what a completed listing of manifest n found.
func listingResult(n, minutes int) *storage.InventoryResult {
	return &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(2)), SizeBytes: new(int64(20)), ListingFinishedAt: at(minutes), ManifestSHA256: manifest(n)}
}

// testListingSettlement settles managed listings (SettleListing): a
// failed one keeps its listing error and no result, and is settled once; a
// failed one without an error code is refused and writes nothing, the
// inventory still read running and listed (ListInventoryRecords); a
// completed one keeps its result, the listed volume's ID among it; one
// whose use was refused, before the settlement or by its own check of
// another storage's use, is completed, not in use, with the refusal as its
// use error; and one asked to cancel after its settlement was decided is
// not written until a settlement that saw the cancel.
func testListingSettlement(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	pool := r.addBucket(r.gcsBucket("pool", "pool"))

	failed := r.running(lake, 1)
	held := r.everything()
	for _, listingError := range []*storage.InventoryError{nil, {Details: map[string]any{"reason": "network"}}} {
		settled, read, err := r.settle(storage.ListingSettlement{ID: failed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryFailed, FinishedAt: at(2), ListingError: listingError})
		if err == nil || settled || read.Status != storage.InventoryRunning || read.ListingError != nil {
			t.Errorf("SettleListing failed with listing error %s = (%t, %v), reads %s; want a refusal and the inventory running", format(listingError), settled, err, format(read))
		}
	}
	if listed, _, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{}, nil, 10); err != nil || len(listed) != 1 ||
		listed[0].ID != failed.ID || listed[0].Status != storage.InventoryRunning {
		t.Errorf("ListInventoryRecords after the refused settlements = (%s, %v), want the running inventory alone", format(listed), err)
	}
	wantHeld(t, "after the refused settlements", r.everything(), held)
	listingError := &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "access_denied"}}
	settled, read, err := r.settle(storage.ListingSettlement{ID: failed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryFailed, FinishedAt: at(2), Result: listingResult(1, 2), ListingError: listingError})
	if err != nil || !settled || read.Status != storage.InventoryFailed || read.Result != nil || !same(read.ListingError, listingError) ||
		!same(read.AttemptStartedAt, new(at(1))) || !same(read.FinishedAt, new(at(2))) {
		t.Errorf("SettleListing failed = (%t, %v), reads %s; want failed at %v with its listing error and no result", settled, err, format(read), at(2))
	}
	held = r.everything()
	settled, read, err = r.settle(storage.ListingSettlement{ID: failed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(3), Result: listingResult(1, 3)})
	if err != nil || settled || read.Status != storage.InventoryFailed {
		t.Errorf("a second SettleListing = (%t, %v), reads %s; want nothing settled", settled, err, format(read))
	}
	wantHeld(t, "after the second settlement", r.everything(), held)

	volume := storage.VolumeID{Kind: "apfs_volume_uuid", Value: "22222222-2222-4222-8222-222222222222"}
	completed := r.running(lake, 4)
	result := listingResult(2, 5)
	result.VolumeID = &volume
	settled, read, err = r.settle(storage.ListingSettlement{ID: completed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(5), Result: result})
	if err != nil || !settled || read.Status != storage.InventoryCompleted || read.Result == nil || !same(read.Result.VolumeID, &volume) {
		t.Errorf("SettleListing completed = (%t, %v), reads %s; want completed with the volume's ID", settled, err, format(read))
	}

	for _, test := range []struct {
		name   string
		refuse func(*storage.ListingSettlement)
		reason string
	}{
		{"Before", func(settlement *storage.ListingSettlement) {
			settlement.UseRefusal = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
		}, storage.UseRefusedUnreadable},
		{"OtherStorage", func(settlement *storage.ListingSettlement) {
			settlement.Use = &storage.InventoryUse{StorageID: pool, InventoryID: settlement.ID}
		}, storage.UseRefusedOtherStorage},
	} {
		refused := r.running(lake, 6)
		settlement := storage.ListingSettlement{ID: refused.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(7), Result: listingResult(3, 7)}
		test.refuse(&settlement)
		settled, read, err := r.settle(settlement)
		if err != nil || !settled || read.Status != storage.InventoryCompleted || read.Result == nil || read.InUse ||
			read.UseError == nil || read.UseError.Code != "INVENTORY_NOT_USABLE" || read.UseError.Details["reason"] != test.reason {
			t.Errorf("%s: SettleListing with its use refused = (%t, %v), reads %s; want completed, not in use, refused for %s", test.name, settled, err, format(read), test.reason)
		}
	}

	canceled := r.running(pool, 8)
	if _, asked, err := r.store.RequestListingCancel(r.ctx(), canceled.ID, at(9)); err != nil || !asked {
		t.Fatalf("RequestListingCancel = (%t, %v)", asked, err)
	}
	missed := storage.ListingSettlement{ID: canceled.ID, StorageID: pool, Attempt: 1, Status: storage.InventoryFailed, FinishedAt: at(10), ListingError: &storage.InventoryError{Code: "LISTING_FAILED"}}
	held = r.everything()
	settled, read, err = r.settle(missed)
	if err != nil || settled || read.Status != storage.InventoryCanceling {
		t.Errorf("a SettleListing that missed the cancel = (%t, %v), reads %s; want nothing written, canceling", settled, err, format(read))
	}
	wantHeld(t, "after the settlement that missed the cancel", r.everything(), held)
	seen := missed
	seen.CancelSeen, seen.Status, seen.ListingError = true, storage.InventoryCanceled, nil
	settled, read, err = r.settle(seen)
	if err != nil || !settled || read.Status != storage.InventoryCanceled {
		t.Errorf("a SettleListing that saw the cancel = (%t, %v), reads %s; want canceled", settled, err, format(read))
	}
}

// testInterruptedListing interrupts a listing twice, each attempt carrying
// on from the checkpoint (ResumeListing): the interruption's reason is read
// until the listing resumes, the third attempt still counts from the
// first attempt's beginning (ListingAttemptState), and an attempt that
// begins anew counts from nothing earlier.
func testInterruptedListing(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	inventory := r.pending(lake, 0)

	interrupt := func(attempt int64, minutes int) {
		t.Helper()
		if started, err := r.store.StartInventoryAttempt(r.ctx(), inventory.ID, attempt, at(minutes)); err != nil || !started {
			t.Fatalf("StartInventoryAttempt(%d) = (%t, %v)", attempt, started, err)
		}
		settled, read, err := r.settle(storage.ListingSettlement{ID: inventory.ID, StorageID: lake, Attempt: attempt, Status: storage.InventoryInterrupted, FinishedAt: at(minutes + 1), InterruptionReason: storage.InterruptionNetwork})
		if err != nil || !settled || read.InterruptionReason != storage.InterruptionNetwork {
			t.Fatalf("SettleListing interrupted at attempt %d = (%t, %v), reads %s", attempt, settled, err, format(read))
		}
	}
	resume := func(attempt int64, carriesOn bool) {
		t.Helper()
		if _, changed, err := r.store.ResumeListing(r.ctx(), storage.ListingResume{ID: inventory.ID, StorageID: lake, Attempt: attempt - 1, CarriesOn: carriesOn}); err != nil || !changed {
			t.Fatalf("ResumeListing to attempt %d = (%t, %v)", attempt, changed, err)
		}
		read, err := r.store.GetInventoryRecord(r.ctx(), inventory.ID)
		if err != nil || read.InterruptionReason != "" {
			t.Errorf("after ResumeListing to attempt %d = (%s, %v), want no interruption reason", attempt, format(read), err)
		}
	}

	interrupt(1, 1)
	resume(2, true)
	interrupt(2, 3)
	resume(3, true)
	if state, err := r.store.ListingAttemptState(r.ctx(), inventory.ID, 3); err != nil || !same(state.RetainedStart, new(at(1))) {
		t.Errorf("ListingAttemptState(3) = (%s, %v), want it to count from %v", format(state), err, at(1))
	}
	interrupt(3, 5)
	resume(4, false)
	if state, err := r.store.ListingAttemptState(r.ctx(), inventory.ID, 4); err != nil || state.RetainedStart != nil {
		t.Errorf("ListingAttemptState(4) = (%s, %v), want it to count from nothing earlier", format(state), err)
	}
}
