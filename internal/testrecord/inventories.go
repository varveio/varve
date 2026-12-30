// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// inventoryRules are the rules of the record's inventories
// (storage.InventoryListStore, storage.InventoryImportStore,
// storage.InventoryReceiveStore, storage.InventoryDeletionStore and the
// server's inventory reads).
var inventoryRules = []rule{
	{"ReadsOfNone", testInventoryReadsOfNone, core},
	{"Pending", testPendingInventory, core},
	{"Attempt", testInventoryAttempt, core},
	{"External", testExternalInventory, core},
	{"Received", testReceivedInventory, core},
	{"CommitEnds", testCommitEnds, core},
	{"CommitTakesTheListingSlot", testCommitTakesTheListingSlot, core},
	{"SameCommitKey", testSameCommitKey, core},
	{"ManifestCommittedTwice", testManifestCommittedTwice, core},
	{"CommittedDigest", testCommittedDigest, core},
	{"ReceivedPastItsContext", testReceivedPastItsContext, core},
	{"ExternalPastItsContext", testExternalPastItsContext, core},
	{"ReaderChanged", testReaderChanged, core},
	{"ReceivedUse", testReceivedInventoryUse, core},
	{"ReceivedUseRefused", testReceivedUseRefused, core},
	{"ImportUseSkipped", testImportUseSkipped, core},
	{"ReportFreshness", testReportFreshness, core},
	{"HierarchicalNamespace", testHierarchicalNamespace, core},
	{"SurplusOfEachOrigin", testSurplusOfEachOrigin, core},
	{"RetentionKeepsImported", testRetentionKeepsImported, core},
	{"Retention", testRetention, core},
	{"RetentionNotApplied", testRetentionNotApplied, core},
	{"CopyDeleted", testCopyDeleted, core},
	{"StorageRemoved", testInventoryStorageRemoved, core},
	{"Pages", testInventoryPages, core},
	{"ListingSettlement", testListingSettlement, core},
	{"SettlementWithUse", testSettlementWithUse, core},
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
	active, err := r.store.ActiveInventories(r.ctx())
	wantNone(t, "ActiveInventories", active, err)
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
	if first.Status != storage.InventoryPending || first.Ownership != storage.InventoryManaged || first.Origin != storage.OriginServer || !same(first.Attempt, new(int64(1))) ||
		first.StorageID != lake || !first.CreatedAt.Equal(at(1)) || first.AttemptStartedAt != nil || first.FinishedAt != nil {
		t.Errorf("InsertPendingInventory = %s, want pending of the origin server at attempt 1, created at %v, neither started nor finished", format(first), at(1))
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
	managed, err := r.store.ActiveInventories(r.ctx())
	if err != nil {
		t.Fatalf("ActiveInventories = %v", err)
	}
	wantSame(t, "ActiveInventories", managed, []storage.InventoryRecord{first})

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
	held = r.everything()
	_, listings, err = r.store.DeleteInventory(r.ctx(), first.ID, "")
	wantCode(t, "DeleteInventory of the managed inventory in use", err, apierr.CodeInventoryInUse)
	if listings != nil {
		t.Errorf("DeleteInventory of the managed inventory in use returned listing files %s, want none", format(listings))
	}
	if _, err := r.store.GetInventoryRecord(r.ctx(), first.ID); err != nil {
		t.Errorf("GetInventoryRecord after the refused delete of the inventory in use = %v", err)
	}
	r.wantInventories("after the refusal of the one in use", lake, outside.ID, first.ID)
	wantHeld(t, "after the refusal of the one in use", r.everything(), held)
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
// external, of the origin imported and found by its storage, location and
// manifest. The same listing imported again records nothing and answers it.
// Another manifest at the same location is another inventory, and one not
// imported is found nowhere. A new one is not in use; put in use, it cannot be
// deleted (INVENTORY_IN_USE), and the refusal returns no listing files. One of
// a key prefix keeps the prefix. One not in use is deleted, with no listing
// files to remove.
func testExternalInventory(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))

	first, created := r.external(lake, "gs://inventories/lake", 1, 1)
	if !created || first.Status != storage.InventoryCompleted || first.Ownership != storage.InventoryExternal || first.Origin != storage.OriginImported || first.InUse ||
		!same(first.Location, new("gs://inventories/lake")) || first.Result == nil || first.Result.ManifestSHA256 != manifest(1) {
		t.Errorf("InsertExternalInventory = %s, want a completed external inventory of the origin imported", format(first))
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
		Result:      storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), SizeBytes: new(int64(0)), ListingStartedAt: new(at(5)), ListingFinishedAt: at(5), ManifestSHA256: manifest(4)},
	}
	if _, created, err := r.store.InsertExternalInventory(r.ctx(), scoped); err != nil || !created {
		t.Fatalf("InsertExternalInventory of a key prefix = (%t, %v)", created, err)
	}
	if got, err := r.store.GetInventoryRecord(r.ctx(), scoped.ID); err != nil || !same(got.ScopePrefix, new("lab/")) || got.InUse {
		t.Errorf("GetInventoryRecord of a key prefix's inventory = (%s, %v), want lab/ kept, not in use", format(got), err)
	}
}

// testReceivedInventory records a listing a client sent. It is running from the
// first, with neither location nor attempt, and its settlement completes it with
// the result. Its commit key finds it before and after.
func testReceivedInventory(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)

	row := r.committed(lake, storage.OriginClient, 1, 1)
	begun, created := r.begin(row)
	if !created || begun.Status != storage.InventoryRunning || begun.Ownership != storage.InventoryReceived || begun.Origin != storage.OriginClient ||
		begun.Location != nil || begun.Attempt != nil || begun.FinishedAt != nil || begun.Result != nil || begun.CommittedManifestSHA256 != manifest(1) || begun.CommitKey != commitKey(1) {
		t.Errorf("InsertCommit = %s, want a running received inventory of the origin client with no location, attempt, end or result", format(begun))
	}
	wantCommitted := func(when string, want storage.InventoryRecord) {
		t.Helper()
		found, ok, err := r.store.FindCommittedInventory(r.ctx(), lake, commitKey(1))
		if err != nil || !ok {
			t.Fatalf("FindCommittedInventory %s = (%t, %v)", when, ok, err)
		}
		wantSame(t, "FindCommittedInventory "+when, found, want)
	}
	wantCommitted("while it runs", begun)

	settlement := completing(row)
	settlement.FinishedAt = at(2)
	ended, dropped := r.settleCommit(settlement)
	if ended.Status != storage.InventoryCompleted || !same(ended.FinishedAt, new(at(2))) || ended.InUse || ended.UseError != nil || ended.Result == nil || ended.Result.ManifestSHA256 != manifest(1) {
		t.Errorf("the inventory settled reads %s, want it completed at %v with its result, not in use", format(ended), at(2))
	}
	wantNone(t, "the files deleted", dropped, nil)
	wantCommitted("once it completed", ended)
	if _, ok, err := r.store.FindCommittedInventory(r.ctx(), lake, commitKey(2)); ok || err != nil {
		t.Errorf("FindCommittedInventory of a commit not made = (%t, %v), want none", ok, err)
	}

	held := r.everything()
	if settled, _, err := r.store.SettleCommit(r.ctx(), settlement, ""); settled || err != nil {
		t.Errorf("SettleCommit of one that has ended = (%t, %v), want nothing settled", settled, err)
	}
	wantHeld(t, "after the second settlement", r.everything(), held)
}

// testCommitEnds settles commits that did not complete, kept in the record and
// in place. Each reads its status with the reason that goes with it and no
// result, and no longer has its commit key, so that the same drop-off is
// committed again (commitInventory, How it ends). A cancel asked for meanwhile
// refuses a settlement that has not seen it.
func testCommitEnds(t *testing.T, s *suite) {
	refused := &storage.InventoryError{Code: "INVALID_INVENTORY", Details: map[string]any{"reason": "part_missing", "part": "data/0.parquet"}}
	for _, place := range []string{"", "gs://inventories/lake/"} {
		for _, test := range []struct {
			name   string
			cancel bool
			ended  storage.CommitSettlement
		}{
			{"Failed", false, storage.CommitSettlement{Status: storage.InventoryFailed, ListingError: refused}},
			{"Interrupted", false, storage.CommitSettlement{Status: storage.InventoryInterrupted, InterruptionReason: storage.InterruptionProcessLost}},
			{"Canceled", true, storage.CommitSettlement{Status: storage.InventoryCanceled, CancelSeen: true}},
		} {
			name := test.name + "/InRecord"
			if place != "" {
				name = test.name + "/InPlace"
			}
			t.Run(name, func(t *testing.T) {
				r := newRecord(t, s)
				lake := r.addBucket(r.gcsBucket("lake", "lake"))
				row := r.committed(lake, storage.OriginImported, 1, 1)
				if place != "" {
					row.Location, row.CommitKey = place, ""
				}
				r.begin(row)
				if test.cancel {
					canceling, asked, err := r.store.RequestListingCancel(r.ctx(), row.ID, at(2))
					if err != nil || !asked || canceling.Status != storage.InventoryCanceling {
						t.Fatalf("RequestListingCancel = (%s, %t, %v), want it canceling", format(canceling), asked, err)
					}
					if settled, _, err := r.store.SettleCommit(r.ctx(), completing(row), ""); settled || err != nil {
						t.Errorf("SettleCommit that saw no cancel = (%t, %v), want nothing settled", settled, err)
					}
				}

				settlement := test.ended
				settlement.ID, settlement.StorageID, settlement.FinishedAt = row.ID, lake, at(3)
				ended, _ := r.settleCommit(settlement)
				if ended.Status != settlement.Status || ended.InterruptionReason != settlement.InterruptionReason || !same(ended.FinishedAt, new(at(3))) || ended.Result != nil || ended.CommitKey != "" || ended.CommittedManifestSHA256 != manifest(1) {
					t.Errorf("the inventory settled reads %s, want it %s with no result and no commit key", format(ended), settlement.Status)
				}
				wantSame(t, "the listing error", ended.ListingError, settlement.ListingError)

				again := row
				again.ID, again.ImportedAt = r.payload('i'), at(4)
				if second, created := r.begin(again); !created || second.ID != again.ID {
					t.Errorf("the same commit again = (%s, %t), want another inventory", format(second), created)
				}
			})
		}
	}
}

// testCommitTakesTheListingSlot asks for a listing of the server's and for
// another commit while a commit is on its way, and for a commit while the
// server lists. Each records nothing and answers the active inventory, which is
// among every active one and cannot be deleted (createInventory and
// commitInventory, INVENTORY_IN_PROGRESS).
func testCommitTakesTheListingSlot(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake, pool := r.addBucket(r.gcsBucket("lake", "lake")), r.addBucket(r.gcsBucket("pool", "pool"))
	commit := r.committed(lake, storage.OriginImported, 1, 1)
	active, _ := r.begin(commit)
	listing := r.pending(pool, 1)

	held := r.everything()
	joined, created, err := r.store.InsertPendingInventory(r.ctx(), storage.PendingInventory{ID: r.payload('i'), StorageID: lake, RequestedAt: at(2)})
	if err != nil || created {
		t.Fatalf("InsertPendingInventory = (%t, %v), want none created", created, err)
	}
	wantSame(t, "InsertPendingInventory beside a commit", joined, active)
	other, created := r.begin(r.committed(lake, storage.OriginImported, 2, 2))
	if created {
		t.Error("a second commit was recorded beside one on its way")
	}
	wantSame(t, "InsertCommit beside a commit", other, active)
	listed, created := r.begin(r.committed(pool, storage.OriginImported, 3, 2))
	if created {
		t.Error("a commit was recorded beside a listing on its way")
	}
	wantSame(t, "InsertCommit beside a listing", listed, listing)

	every, err := r.store.ActiveInventories(r.ctx())
	if err != nil {
		t.Fatalf("ActiveInventories = %v", err)
	}
	wantSameSet(t, "ActiveInventories", every, []storage.InventoryRecord{active, listing}, func(inventory storage.InventoryRecord) string { return string(inventory.ID[:]) })
	_, _, err = r.store.DeleteInventory(r.ctx(), active.ID, "")
	wantCode(t, "DeleteInventory of a commit on its way", err, apierr.CodeInventoryActive)
	wantHeld(t, "after the refusals", r.everything(), held)
}

// testSameCommitKey commits again with a commit key the storage has, and a row
// that differs in every other member. The first inventory is answered as it
// was recorded, and nothing is written (commitInventory, A repeat is safe). The
// key of one storage is nothing to another.
func testSameCommitKey(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	pool := r.clientBucket("pool", storage.RetentionTwo)
	row := r.committed(lake, storage.OriginImported, 1, 1)
	row.ImportedFrom = "/archive/lake"
	first, created := r.receive(row)
	if !created || first.Origin != storage.OriginImported || first.Ownership != storage.InventoryReceived ||
		!same(first.ImportedFrom, new("/archive/lake")) || first.CommittedManifestSHA256 != manifest(1) {
		t.Fatalf("the commit = (%s, %t), want one imported from /archive/lake with manifest 1", format(first), created)
	}

	repeat := r.committed(lake, storage.OriginClient, 2, 2)
	repeat.CommitKey = commitKey(1)
	held := r.everything()
	again, created := r.receive(repeat)
	if created {
		t.Error("the same commit key recorded another inventory")
	}
	wantSame(t, "the same commit key again", again, first)
	wantSame(t, "GetInventoryRecord after the repeat", r.readInventory(first.ID), first)
	r.wantInventories("after the repeat", lake, first.ID)
	wantHeld(t, "after the repeat", r.everything(), held)

	elsewhere, created := r.receive(r.committed(pool, storage.OriginClient, 1, 3))
	if !created || elsewhere.ID == first.ID {
		t.Errorf("the commit key in another storage = (%s, %t), want another inventory", format(elsewhere), created)
	}
}

// testManifestCommittedTwice commits one manifest under two commit keys: each
// is an inventory of its own, found by its key (commitInventory, A repeat is
// safe).
func testManifestCommittedTwice(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	first, _ := r.receive(r.committed(lake, storage.OriginClient, 1, 1))
	row := r.committed(lake, storage.OriginClient, 1, 2)
	row.CommitKey = commitKey(2)
	second, created := r.receive(row)
	if !created || second.ID == first.ID {
		t.Errorf("the manifest under another commit key = (%s, %t), want another inventory", format(second), created)
	}
	r.wantInventories("after both commits", lake, first.ID, row.ID)
	for n, want := range map[int]storage.InventoryRecord{1: first, 2: second} {
		found, ok, err := r.store.FindCommittedInventory(r.ctx(), lake, commitKey(n))
		if err != nil || !ok {
			t.Fatalf("FindCommittedInventory of key %d = (%t, %v)", n, ok, err)
		}
		wantSame(t, "FindCommittedInventory", found, want)
	}
}

// testCommittedDigest writes a refresh into a received inventory in use. Its
// commit key still finds it, with the digest it was committed with
// (commitInventory, A repeat is safe).
func testCommittedDigest(t *testing.T, s *suite) {
	v := newVersionRecord(t, s)
	listed, _ := v.receiveInUse(v.committed(v.lake, storage.OriginImported, 5, 4), 5)
	expected := storage.InventoryVersion{InventoryID: listed.ID, ManifestSHA256: manifest(5)}
	if _, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, v.update(expected, manifest(6), 3, 10)); err != nil {
		t.Fatalf("PublishInventoryVersion = %v", err)
	}

	found, ok, err := v.store.FindCommittedInventory(v.ctx(), v.lake, commitKey(5))
	if err != nil || !ok || found.ID != listed.ID || found.Result.ManifestSHA256 != manifest(6) || found.CommittedManifestSHA256 != manifest(5) {
		t.Errorf("FindCommittedInventory after a refresh = (%s, %t, %v), want it at manifest 6, committed with manifest 5", format(found), ok, err)
	}
}

// testReceivedPastItsContext commits a listing at a drop-off past its context
// (storage.InventoryReceiveStore).
func testReceivedPastItsContext(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	earlier, _ := r.receive(r.committed(lake, storage.OriginClient, 1, 1))
	r.pastItsContext(earlier, r.committed(lake, storage.OriginClient, 2, 2))
}

// testExternalPastItsContext commits past its context a listing kept in place
// (storage.InventoryReceiveStore).
func testExternalPastItsContext(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	earlier, _ := r.external(lake, "gs://inventories/lake", 1, 1)
	row := r.committed(lake, storage.OriginImported, 2, 2)
	row.Location, row.CommitKey = "gs://inventories/lake", ""
	r.pastItsContext(earlier, row)
}

// pastItsContext begins the commit of row, of a storage that has earlier alone,
// once the context has ended. The error is the context's own, with no code, and
// nothing is written. The same row is taken after that.
func (r *record) pastItsContext(earlier storage.InventoryRecord, row storage.ExternalInventory) {
	r.t.Helper()
	before := r.everything()

	canceled, cancel := context.WithCancel(r.ctx())
	cancel()
	expired, stop := context.WithDeadline(r.ctx(), time.Unix(0, 0))
	defer stop()
	for _, test := range []struct {
		when string
		ctx  context.Context
		want error
	}{{"canceled", canceled, context.Canceled}, {"past its deadline", expired, context.DeadlineExceeded}} {
		_, created, err := r.store.InsertCommit(test.ctx, pendingCommit(row))
		var coded *apierr.Error
		if created || !errors.Is(err, test.want) || errors.As(err, &coded) {
			r.t.Errorf("InsertCommit %s = (%t, %v), want %v with no code", test.when, created, err, test.want)
		}
		r.wantInventories(test.when, row.StorageID, earlier.ID)
		wantHeld(r.t, "after a write "+test.when, r.everything(), before)
	}

	if recorded, created := r.begin(row); !created || recorded.ID != row.ID {
		r.t.Errorf("InsertCommit of the same row = (%s, %t), want it created", format(recorded), created)
	}
}

// testReaderChanged makes the server the reader of a Bucket a client read, while
// a listing of the client's is committed. That one completes and is not put in
// use, and another is refused, with nothing written. An imported one is taken
// whoever reads the storage (reserveDropOff, Who may send a listing).
func testReaderChanged(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	client := r.committed(lake, storage.OriginClient, 1, 1)
	r.begin(client)
	if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &lake}, at(2), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		bucket := *current.Bucket
		bucket.Reader = storage.ReaderServer
		return storage.Resource{Bucket: &bucket}, nil
	}, storage.UpdateStorageOptions{}); err != nil {
		t.Fatalf("UpdateStorage = %v", err)
	}

	ended, dropped := r.settleCommit(using(client, 3))
	if ended.Status != storage.InventoryCompleted || ended.InUse || !ended.UseError.UseNotFinished() {
		t.Errorf("the client's inventory reads %s, want it completed, and not in use with the reason use_not_finished", format(ended))
	}
	wantNone(t, "the files deleted", dropped, nil)

	held := r.everything()
	_, _, err := r.store.InsertCommit(r.ctx(), pendingCommit(r.committed(lake, storage.OriginClient, 2, 3)))
	wantCode(t, "InsertCommit of a client's", err, apierr.CodeInvalidRequest)
	r.wantInventories("after the refusal", lake, client.ID)
	wantHeld(t, "after the refusal", r.everything(), held)

	row := r.committed(lake, storage.OriginImported, 3, 4)
	row.ScopePrefix = "lab/"
	for _, row := range []storage.ExternalInventory{row, r.committed(lake, storage.OriginImported, 4, 5)} {
		r.receiveInUse(row, 6)
	}
}

// wantInRecordHandle fails the test unless id has inventory in use, with a
// handle pointing inside an absolute listing home at its managed listing
// folder, Managed or Received as managed says, and InventoryInUse matching it.
func (r *record) wantInRecordHandle(id extid.StorageID, inventory storage.InventoryRecord, managed bool, publishedAt time.Time) {
	r.t.Helper()
	handle, found, err := r.store.GetInventoryHandle(r.ctx(), id)
	if err != nil || !found {
		r.t.Fatalf("GetInventoryHandle = (%s, %t, %v), want the inventory's handle", format(handle), found, err)
	}
	suffix := "/" + filepath.ToSlash(storage.ManagedListingLocation(id, inventory.ID))
	if !same(handle.InventoryID, &inventory.ID) ||
		handle.Managed != managed || handle.Received != !managed ||
		handle.ManifestSHA256 != inventory.Result.ManifestSHA256 ||
		handle.ScopePrefix != "" ||
		!handle.PublishedAt.Equal(publishedAt) || !handle.AttachedAt.Equal(publishedAt) ||
		handle.Coverage != storage.InventoryCoverageFull ||
		!filepath.IsAbs(handle.Location) || !strings.HasSuffix(filepath.ToSlash(handle.Location), suffix) {
		r.t.Errorf("GetInventoryHandle = %s, want inventory %s (managed=%t, received=%t) at manifest %s under an absolute listing home ending %q",
			format(handle), format(inventory.ID), managed, !managed, inventory.Result.ManifestSHA256, suffix)
	}

	inUse, found, err := r.store.InventoryInUse(r.ctx(), id)
	if err != nil || !found {
		r.t.Fatalf("InventoryInUse = (%s, %t, %v), want the inventory in use", format(inUse), found, err)
	}
	if inUse.ID != inventory.ID || !inUse.Completed || inUse.Truncated || inUse.Handle == nil {
		r.t.Errorf("InventoryInUse = %s, want completed, full inventory %s with its handle", format(inUse), format(inventory.ID))
	} else {
		wantSame(r.t, "InventoryInUse handle", *inUse.Handle, handle)
	}
}

// testReceivedInventoryUse puts a received inventory of the whole storage in
// use as its commit completes: the handle reads Received with its listing
// folder, InventoryInUse agrees, the one replaced reads not in use,
// observations from the read are written, stored figures counted from the
// previous inventory are cleared, and retention deletes unused client listings.
func testReceivedInventoryUse(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionLatest)
	r.register(lake, "a/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "lab/", storage.RegisterPathInput{}, at(1))

	first, _ := r.external(lake, "gs://inventories/lake", 1, 1)
	r.use(lake, first, 2)
	f := figuresRecord{record: r, lake: lake}
	f.publish()
	if !f.source().Complete || !f.stored("", false).Complete {
		t.Fatal("figures were not complete before the commit")
	}

	unused, _ := r.receive(r.committed(lake, storage.OriginClient, 2, 2))
	row := r.committed(lake, storage.OriginClient, 3, 3)
	r.begin(row)
	settlement := using(row, 4)
	use := settlement.Use
	aSeen := subtree(observation.KindPrefix, 4, 4, 40, nil, 2)
	use.Read.Captured["a/"] = true
	use.Read.Found["a/"] = aSeen

	client, dropped := r.settleCommit(settlement)
	wantSame(t, "files deleted by retention", dropped, []storage.ListingFiles{{StorageID: lake, InventoryID: unused.ID, Attempts: 1, Copied: true}})
	r.wantInventories("after the commit", lake, first.ID, client.ID)
	if !client.InUse || client.UseError != nil {
		t.Errorf("the received inventory reads %s, want it in use", format(client))
	}
	if prev := r.readInventory(first.ID); prev.InUse {
		t.Errorf("the previous inventory reads %s, want it not in use", format(prev))
	}
	r.wantInRecordHandle(lake, client, false, at(4))

	version := storage.InventoryVersion{InventoryID: client.ID, ManifestSHA256: manifest(3)}
	rootWant := fromInventory(use.Read.Found[""], version)
	aWant := fromInventory(aSeen, version)
	for path, want := range map[string]*storage.ObservationRecord{"": &rootWant, "a/": &aWant, "lab/": nil} {
		wantSame(t, "observation of "+strconv.Quote(path), r.observation(lake, path), want)
	}
	if stored := f.stored("", false); stored.Complete || len(stored.Own) != 0 || !same(stored.InventoryID, &client.ID) || stored.ManifestSHA256 != manifest(3) {
		t.Errorf("StoredFigures after the commit = %s, want incomplete with no own totals for %s", format(stored), format(client.ID))
	}
	if source := f.source(); source.Complete || !same(source.Handle.InventoryID, &client.ID) || source.Handle.ManifestSHA256 != manifest(3) {
		t.Errorf("FiguresSource after the commit = %s, want incomplete for %s", format(source), format(client.ID))
	}
}

// testReceivedUseRefused completes the commit of a client's listing whose use is
// refused: before its settlement, or in it, as the use names another storage.
// The refusal is the inventory's use error, which a later use clears. Nothing
// else is written, and retention, which here would delete a client's listing
// that is not in use, is not applied. The settlement of an unknown inventory
// writes nothing.
func testReceivedUseRefused(t *testing.T, s *suite) {
	refusal := func(reason string) *storage.InventoryError {
		return &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": reason}}
	}
	for _, test := range []struct {
		name   string
		refuse func(settlement *storage.CommitSettlement, pool extid.StorageID)
		want   *storage.InventoryError
	}{
		{"BeforeIt", func(settlement *storage.CommitSettlement, _ extid.StorageID) {
			settlement.Use, settlement.UseRefusal = nil, refusal("unreadable")
		}, refusal("unreadable")},
		{"OtherStorage", func(settlement *storage.CommitSettlement, pool extid.StorageID) {
			settlement.Use.StorageID = pool
		}, refusal("other_storage")},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake, pool := r.clientBucket("lake", storage.RetentionLatest), r.clientBucket("pool", storage.RetentionLatest)
			inUse, _ := r.external(lake, "gs://inventories/lake", 1, 1)
			r.use(lake, inUse, 1)
			unused, _ := r.receive(r.committed(lake, storage.OriginClient, 2, 2))
			row := r.committed(lake, storage.OriginClient, 3, 3)
			// What the record holds apart from the inventory committed.
			others := func() map[string]any {
				t.Helper()
				held := r.everything()
				delete(held, "record list lengths")
				maps.DeleteFunc(held, func(name string, _ any) bool { return strings.Contains(name, extid.NewInventoryID(row.ID).String()) })
				return held
			}
			want := others()
			r.begin(row)

			settlement := using(row, 4)
			test.refuse(&settlement, pool)
			refused, dropped := r.settleCommit(settlement)
			if refused.Status != storage.InventoryCompleted || refused.InUse {
				t.Errorf("the inventory reads %s, want it completed and not in use", format(refused))
			}
			wantSame(t, "the use error recorded", refused.UseError, test.want)
			wantNone(t, "the files deleted", dropped, nil)
			r.wantInventories("after the refusal", lake, inUse.ID, unused.ID, refused.ID)
			wantHeld(t, "after the refusal", others(), want)

			unknown := using(row, 5)
			unknown.ID = r.payload('i')
			if settled, _, err := r.store.SettleCommit(r.ctx(), unknown, ""); settled || err != nil {
				t.Errorf("SettleCommit of an unknown inventory = (%t, %v), want nothing settled", settled, err)
			}
			wantHeld(t, "after the unknown one", others(), want)

			r.use(lake, refused, 6)
			if got := r.readInventory(refused.ID); !got.InUse || got.UseError != nil {
				t.Errorf("once put in use the inventory reads %s, want it in use with no use error", format(got))
			}
		})
	}
}

// testImportUseSkipped completes the commit of an imported listing, of one
// prefix or an older one of the whole storage, while a listing of the whole
// storage is in use, which stays in use. The import has no use error, as nothing
// was refused (commitInventory, Its use).
func testImportUseSkipped(t *testing.T, s *suite) {
	for _, place := range []string{"", "gs://inventories/lake-lab/"} {
		for _, test := range []struct {
			name, prefix string
			minutes      int
		}{{"Prefix", "lab/", 3}, {"Older", "", 1}} {
			name := "InRecord/" + test.name
			if place != "" {
				name = "InPlace/" + test.name
			}
			t.Run(name, func(t *testing.T) {
				r := newRecord(t, s)
				lake := r.addBucket(r.gcsBucket("lake", "lake"))
				whole, _ := r.external(lake, "gs://inventories/lake/", 2, 2)
				r.use(lake, whole, 2)
				row := r.committed(lake, storage.OriginImported, 1, test.minutes)
				row.ScopePrefix = test.prefix
				if place != "" {
					row.Location, row.CommitKey = place, ""
				}
				r.begin(row)

				imported, _ := r.settleCommit(using(row, 4))
				if imported.Status != storage.InventoryCompleted || imported.InUse || imported.UseError != nil {
					t.Errorf("the import reads %s, want it completed, not in use and with no use error", format(imported))
				}
				if got := r.readInventory(whole.ID); !got.InUse {
					t.Errorf("the whole listing reads %s, want it still in use", format(got))
				}
			})
		}
	}
}

// testSurplusOfEachOrigin settles commits of both origins in turn that keep two
// of each, one of them in use, beside a listing of the server's and one kept in
// place. The unused copies but the newest two of each origin are deleted, and so
// are the commits that ended otherwise but the newest two of each, in place or
// not, which cost no copy its place. Nothing else is (commitInventory, What is
// kept).
func testSurplusOfEachOrigin(t *testing.T, s *suite) {
	files := func(id extid.StorageID, inventories ...extid.Payload) []storage.ListingFiles {
		var each []storage.ListingFiles
		for _, inventory := range inventories {
			each = append(each, storage.ListingFiles{StorageID: id, InventoryID: inventory, Attempts: 1, Copied: true})
		}
		return each
	}
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	inPlace, _ := r.external(lake, "gs://inventories/lake/", 9, 0)
	used, _ := r.receiveInUse(r.committed(lake, storage.OriginClient, 8, 1), 1)
	var copies, failed []extid.Payload
	for n := range 3 {
		copied, _ := r.receive(r.committed(lake, storage.OriginImported, 20+n, 2+n))
		copies = append(copies, copied.ID)
	}
	client, _ := r.receive(r.committed(lake, storage.OriginClient, 10, 5))
	for n := range 3 {
		row := r.committed(lake, storage.OriginImported, 30+n, 6+n)
		if n != 1 {
			row.Location, row.CommitKey = "gs://inventories/lake/", ""
		}
		r.begin(row)
		r.settleCommit(storage.CommitSettlement{ID: row.ID, StorageID: lake, Status: storage.InventoryInterrupted, InterruptionReason: storage.InterruptionStopped, FinishedAt: at(6 + n)})
		failed = append(failed, row.ID)
	}

	row := r.committed(lake, storage.OriginImported, 40, 10)
	r.begin(row)
	settlement := completing(row)
	settlement.KeptUnused = 2
	_, dropped := r.settleCommit(settlement)
	wantSameSet(t, "the files deleted", dropped, files(lake, copies[0], copies[1], failed[0]), func(files storage.ListingFiles) string { return string(files.InventoryID[:]) })
	r.wantInventories("kept", lake, inPlace.ID, used.ID, client.ID, copies[2], row.ID, failed[1], failed[2])

	all := r.clientBucket("all", storage.RetentionAll)
	first, _ := r.receive(r.committed(all, storage.OriginImported, 1, 1))
	row = r.committed(all, storage.OriginImported, 2, 2)
	r.begin(row)
	settlement = completing(row)
	settlement.KeptUnused = 1
	_, dropped = r.settleCommit(settlement)
	wantNone(t, "the files deleted from a storage that keeps all", dropped, nil)
	r.wantInventories("kept by a storage that keeps all", all, first.ID, row.ID)
}

// testRetentionKeepsImported puts listings in use in a storage that keeps the
// latest alone. No imported one goes, in use before or not, and one put in use
// deletes nothing (Storage.inventory_retention; commitInventory, What is kept).
func testRetentionKeepsImported(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionLatest)
	unused, _ := r.receive(r.committed(lake, storage.OriginImported, 1, 1))
	first, _ := r.receive(r.committed(lake, storage.OriginClient, 3, 1))

	second, dropped := r.receiveInUse(r.committed(lake, storage.OriginClient, 4, 1), 2)
	wantSame(t, "the files a client's listing in use deletes", dropped, []storage.ListingFiles{{StorageID: lake, InventoryID: first.ID, Attempts: 1, Copied: true}})
	r.wantInventories("with a client's in use", lake, unused.ID, second.ID)

	imported, dropped := r.receiveInUse(r.committed(lake, storage.OriginImported, 2, 2), 3)
	wantNone(t, "the files an imported listing in use deletes", dropped, nil)
	r.wantInventories("with an imported one in use", lake, unused.ID, imported.ID, second.ID)

	managed := r.running(lake, 4)
	managed.Result = listingResult(5, 5)
	use := useOf(lake, managed, 5)
	settled, read, err := r.settle(storage.ListingSettlement{ID: managed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(5), Result: managed.Result, Use: &use})
	if err != nil || !settled || !read.InUse {
		t.Fatalf("SettleListing = (%t, %v), reads %s; want it completed and in use", settled, err, format(read))
	}
	r.wantInventories("with the server's in use", lake, unused.ID, imported.ID, managed.ID)
}

// testRetention puts a whole listing in use in place of another, under each
// setting, by the settlement of the server's and by the use of a client's. An
// older listing of its origin, one of the other, an imported one and one of
// another storage are beside them.
//
// What stays is createInventory's (One transaction settles it, step 3). The
// server's settlement deletes listings of both origins. A client's commit
// deletes none the server made, also not the one it took out of use
// (commitInventory, What is kept). The write answers the files of exactly those
// deleted.
func testRetention(t *testing.T, s *suite) {
	for _, test := range []struct {
		name      string
		client    bool
		retention storage.InventoryRetention
		// crossed is whether the one taken out of use is of the other origin.
		crossed bool
		// older, replaced and other are whether the older listing, the one
		// taken out of use and the other origin's are deleted.
		older, replaced, other bool
	}{
		{name: "ServerLatest", retention: storage.RetentionLatest, older: true, replaced: true, other: true},
		{name: "ServerTwo", retention: storage.RetentionTwo, older: true, other: true},
		{name: "ServerAll", retention: storage.RetentionAll},
		{name: "ClientLatest", client: true, retention: storage.RetentionLatest, older: true, replaced: true},
		{name: "ClientTwo", client: true, retention: storage.RetentionTwo, older: true},
		{name: "ClientAll", client: true, retention: storage.RetentionAll},
		{name: "ServerLatestReplacesClient", retention: storage.RetentionLatest, crossed: true, older: true, replaced: true, other: true},
		{name: "ServerTwoReplacesClient", retention: storage.RetentionTwo, crossed: true, older: true, other: true},
		{name: "ClientLatestReplacesServer", client: true, retention: storage.RetentionLatest, crossed: true, older: true},
		{name: "ClientTwoReplacesServer", client: true, retention: storage.RetentionTwo, crossed: true, older: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake, pool := r.clientBucket("lake", test.retention), r.clientBucket("pool", test.retention)
			// listed is a completed listing of id, a client's or the server's.
			listed := func(id extid.StorageID, client bool, n, minutes int) storage.InventoryRecord {
				t.Helper()
				if client {
					inventory, _ := r.receive(r.committed(id, storage.OriginClient, n, minutes))
					return inventory
				}
				running := r.running(id, minutes)
				settled, inventory, err := r.settle(storage.ListingSettlement{ID: running.ID, StorageID: id, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(minutes), Result: listingResult(n, minutes)})
				if err != nil || !settled {
					t.Fatalf("SettleListing = (%t, %v)", settled, err)
				}
				return inventory
			}
			older := listed(lake, test.client, 1, 1)
			other := listed(lake, !test.client, 2, 2)
			imported, _ := r.receive(r.committed(lake, storage.OriginImported, 3, 3))
			failedRun := r.running(lake, 3)
			settledFailed, failed, err := r.settle(storage.ListingSettlement{
				ID: failedRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryFailed,
				FinishedAt: at(3), ListingError: &storage.InventoryError{Code: "LISTING_FAILED"},
			})
			if err != nil || !settledFailed {
				t.Fatalf("SettleListing failed = (%t, %v)", settledFailed, err)
			}
			canceledRun := r.running(lake, 3)
			if _, asked, err := r.store.RequestListingCancel(r.ctx(), canceledRun.ID, at(3)); err != nil || !asked {
				t.Fatalf("RequestListingCancel = (%t, %v)", asked, err)
			}
			settledCanceled, canceled, err := r.settle(storage.ListingSettlement{
				ID: canceledRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCanceled,
				FinishedAt: at(3), CancelSeen: true,
			})
			if err != nil || !settledCanceled {
				t.Fatalf("SettleListing canceled = (%t, %v)", settledCanceled, err)
			}
			replaced := listed(lake, test.client != test.crossed, 4, 4)
			elsewhere := listed(pool, test.client, 5, 1)
			r.use(lake, replaced, 5)
			r.wantInventories("before the use", lake, older.ID, other.ID, imported.ID, failed.ID, canceled.ID, replaced.ID)

			var used storage.InventoryRecord
			var dropped []storage.ListingFiles
			if test.client {
				used, dropped = r.receiveInUse(r.committed(lake, storage.OriginClient, 6, 6), 7)
			} else {
				used = r.running(lake, 6)
				used.Result = listingResult(6, 7)
				use := useOf(lake, used, 7)
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{ID: used.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(7), Result: used.Result, Use: &use}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing = (%t, %v), want it settled", settled, err)
				}
				dropped = folders.Dropped
			}

			kept := []extid.Payload{used.ID, imported.ID}
			var deleted []storage.ListingFiles
			endedServerDeleted := !test.client && test.retention != storage.RetentionAll
			for _, each := range []struct {
				inventory storage.InventoryRecord
				client    bool
				deleted   bool
			}{
				{older, test.client, test.older},
				{replaced, test.client != test.crossed, test.replaced},
				{other, !test.client, test.other},
				{failed, false, endedServerDeleted},
				{canceled, false, endedServerDeleted},
			} {
				if each.deleted {
					deleted = append(deleted, storage.ListingFiles{StorageID: lake, InventoryID: each.inventory.ID, Attempts: 1, Copied: each.client})
				} else {
					kept = append(kept, each.inventory.ID)
				}
			}
			wantSameSet(t, "the files deleted", dropped, deleted, func(files storage.ListingFiles) string { return string(files.InventoryID[:]) })
			r.wantInventories("after the use", lake, kept...)
			r.wantInventories("of the other storage", pool, elsewhere.ID)
			for _, id := range kept {
				if read := r.readInventory(id); read.InUse != (id == used.ID) {
					t.Errorf("the inventory %s reads in use %t, with %s put in use", format(id), read.InUse, format(used.ID))
				}
			}
		})
	}
}

// testRetentionNotApplied checks every write that must not apply retention even
// on a storage configured with RetentionLatest: settling a listing as failed or
// canceled, settling a completed listing whose use is refused before or during
// the settlement, settling a completed listing by a read (SettledByShow), and
// selecting an inventory through UpdateStorage.
func testRetentionNotApplied(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		run  func(t *testing.T, r *record, lake, pool extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload
	}{
		{
			name: "FailedSettlement",
			run: func(t *testing.T, r *record, lake, _ extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				next := r.running(lake, 5)
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
					ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryFailed,
					FinishedAt: at(6), ListingError: &storage.InventoryError{Code: "LISTING_FAILED"},
				}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing failed = (%t, %v)", settled, err)
				}
				wantNone(t, "SettledFolders.Dropped", folders.Dropped, nil)
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID, next.ID}
			},
		},
		{
			name: "CanceledSettlement",
			run: func(t *testing.T, r *record, lake, _ extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				next := r.running(lake, 5)
				if _, asked, err := r.store.RequestListingCancel(r.ctx(), next.ID, at(5)); err != nil || !asked {
					t.Fatalf("RequestListingCancel = (%t, %v)", asked, err)
				}
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
					ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCanceled,
					FinishedAt: at(6), CancelSeen: true,
				}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing canceled = (%t, %v)", settled, err)
				}
				wantNone(t, "SettledFolders.Dropped", folders.Dropped, nil)
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID, next.ID}
			},
		},
		{
			name: "RefusedUseBeforeSettlement",
			run: func(t *testing.T, r *record, lake, _ extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				next := r.running(lake, 5)
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
					ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
					FinishedAt: at(6), Result: listingResult(5, 6),
					UseRefusal: &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}},
				}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing with UseRefusal = (%t, %v)", settled, err)
				}
				wantNone(t, "SettledFolders.Dropped", folders.Dropped, nil)
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID, next.ID}
			},
		},
		{
			name: "RefusedUseOtherStorage",
			run: func(t *testing.T, r *record, lake, pool extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				next := r.running(lake, 5)
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
					ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
					FinishedAt: at(6), Result: listingResult(5, 6),
					Use: &storage.InventoryUse{StorageID: pool, InventoryID: next.ID},
				}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing with other storage use = (%t, %v)", settled, err)
				}
				wantNone(t, "SettledFolders.Dropped", folders.Dropped, nil)
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID, next.ID}
			},
		},
		{
			name: "SettledByRead",
			run: func(t *testing.T, r *record, lake, _ extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				next := r.running(lake, 5)
				next.Result = listingResult(5, 6)
				use := useOf(lake, next, 6)
				settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
					ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
					FinishedAt: at(6), Result: next.Result, Use: &use, By: storage.SettledByShow,
				}, "", noFolders)
				if err != nil || !settled {
					t.Fatalf("SettleListing by read = (%t, %v)", settled, err)
				}
				if got := r.readInventory(next.ID); !got.InUse {
					t.Errorf("inventory settled by read reads %s, want it in use", format(got))
				}
				wantNone(t, "SettledFolders.Dropped", folders.Dropped, nil)
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID, next.ID}
			},
		},
		{
			name: "UpdateStorage",
			run: func(t *testing.T, r *record, lake, _ extid.StorageID, olderServer, olderClient, current storage.InventoryRecord) []extid.Payload {
				use := useOf(lake, olderClient, 6)
				if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &lake}, at(6), func(resource storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
					return resource, nil
				}, storage.UpdateStorageOptions{Selection: &storage.InventorySelection{Use: &use}}); err != nil {
					t.Fatalf("UpdateStorage = %v", err)
				}
				if got := r.readInventory(olderClient.ID); !got.InUse {
					t.Errorf("selected inventory reads %s, want it in use", format(got))
				}
				return []extid.Payload{olderServer.ID, olderClient.ID, current.ID}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake := r.clientBucket("lake", storage.RetentionLatest)
			pool := r.clientBucket("pool", storage.RetentionLatest)
			olderRun := r.running(lake, 1)
			settled, olderServer, err := r.settle(storage.ListingSettlement{
				ID: olderRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
				FinishedAt: at(1), Result: listingResult(1, 1),
			})
			if err != nil || !settled {
				t.Fatalf("SettleListing olderServer = (%t, %v)", settled, err)
			}
			olderClient, _ := r.receive(r.committed(lake, storage.OriginClient, 2, 2))
			currentRun := r.running(lake, 3)
			settled, current, err := r.settle(storage.ListingSettlement{
				ID: currentRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
				FinishedAt: at(3), Result: listingResult(3, 3),
			})
			if err != nil || !settled {
				t.Fatalf("SettleListing current = (%t, %v)", settled, err)
			}
			r.use(lake, current, 4)

			kept := test.run(t, r, lake, pool, olderServer, olderClient, current)
			r.wantInventories("after "+test.name, lake, kept...)
		})
	}
}

// testCopyDeleted deletes a copy of each origin. The files answered are a
// copy's, all of which is Varve's (deleteInventory; commitInventory, What is
// recorded).
func testCopyDeleted(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionAll)
	kept, _ := r.receive(r.committed(lake, storage.OriginImported, 1, 1))
	client, _ := r.receive(r.committed(lake, storage.OriginClient, 2, 2))
	imported, _ := r.receive(r.committed(lake, storage.OriginImported, 3, 3))

	for _, copied := range []storage.InventoryRecord{client, imported} {
		deleted, listings, err := r.store.DeleteInventory(r.ctx(), copied.ID, "")
		if err != nil {
			t.Fatalf("DeleteInventory = %v", err)
		}
		wantSame(t, "the copy deleted", deleted, copied)
		wantSame(t, "its files", listings, []storage.ListingFiles{{StorageID: lake, InventoryID: copied.ID, Attempts: 1, Copied: true}})
	}
	r.wantInventories("kept", lake, kept.ID)
}

// testInventoryStorageRemoved removes a storage with its inventories:
// every read and write of a commit to it is storage.ErrStorageNotFound,
// that of an inventory recorded before too.
func testInventoryStorageRemoved(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.clientBucket("lake", storage.RetentionTwo)
	r.receive(r.committed(lake, storage.OriginClient, 1, 1))
	if _, _, err := r.store.RemoveStorage(r.ctx(), storage.StorageRef{ID: &lake}, "", func(storage.RemovalSnapshot) (storage.RemovalPlan, error) {
		return storage.RemovalPlan{}, nil
	}); err != nil {
		t.Fatalf("RemoveStorage = %v", err)
	}

	resources, err := r.store.ListResources(r.ctx())
	wantNone(t, "ListResources after the removal", resources, err)
	held := r.everything()
	for _, call := range []struct {
		name string
		do   func() error
	}{
		{"FindCommittedInventory", func() error {
			_, _, err := r.store.FindCommittedInventory(r.ctx(), lake, commitKey(1))
			return err
		}},
		{"FindExternalInventory", func() error {
			_, _, err := r.store.FindExternalInventory(r.ctx(), lake, "gs://inventories/lake/", manifest(1))
			return err
		}},
		{"InsertCommit of a client's", func() error {
			_, _, err := r.store.InsertCommit(r.ctx(), pendingCommit(r.committed(lake, storage.OriginClient, 2, 2)))
			return err
		}},
		{"InsertCommit of an imported one", func() error {
			_, _, err := r.store.InsertCommit(r.ctx(), pendingCommit(r.committed(lake, storage.OriginImported, 3, 2)))
			return err
		}},
		{"InsertCommit of one kept in place", func() error {
			row := r.committed(lake, storage.OriginImported, 4, 2)
			row.Location, row.CommitKey = "gs://inventories/lake/", ""
			_, _, err := r.store.InsertCommit(r.ctx(), pendingCommit(row))
			return err
		}},
	} {
		wantIs(t, call.name, call.do(), storage.ErrStorageNotFound)
		wantHeld(t, "after "+call.name, r.everything(), held)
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
	return &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(2)), SizeBytes: new(int64(20)), ListingStartedAt: new(at(minutes)), ListingFinishedAt: at(minutes), ManifestSHA256: manifest(n)}
}

// testReportFreshness puts in use a store's report, which is current through 48
// hours before the time it states (InventoryResult.current_through). An
// observation or a registration is held to that earlier time: an earlier live
// observation gives way to the report's figure, one of the same window stays
// (live beats inventory on an exact tie), and one a minute later stays. What
// the report wrote is in turn older than a live figure of its stated time,
// also once the report is deleted.
func testReportFreshness(t *testing.T, s *suite) {
	const through, stated = 100, 100 + 48*60
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	for _, path := range []string{"live-earlier/", "live-same/", "live-later/"} {
		r.register(lake, path, storage.RegisterPathInput{}, at(1))
	}
	r.observe(lake, "live-earlier/", subtree(observation.KindPrefix, through-1, 5, 50, nil, 0))
	r.observe(lake, "live-same/", subtree(observation.KindPrefix, through, 5, 50, nil, 0))
	r.observe(lake, "live-later/", subtree(observation.KindPrefix, through+1, 5, 50, nil, 0))
	r.register(lake, "gone-before/", storage.RegisterPathInput{}, at(through-1))
	r.register(lake, "gone-since/", storage.RegisterPathInput{}, at(through))

	row := r.committed(lake, storage.OriginImported, 1, stated)
	row.Result.ListingStartedAt, row.Result.ReportFormat = new(at(stated)), "s3-inventory"
	r.begin(row)
	settlement := using(row, stated)
	use := settlement.Use
	use.Read.FromReport = true
	found := subtree(observation.KindPrefix, stated, 1, 10, nil, 0)
	use.Read.Found["live-earlier/"], use.Read.Found["live-same/"], use.Read.Found["live-later/"] = found, found, found
	for _, path := range []string{"live-earlier/", "live-same/", "live-later/", "gone-before/", "gone-since/"} {
		use.Read.Captured[path] = true
	}
	report, _ := r.settleCommit(settlement)
	if got := report.Result; !report.InUse || !got.FromReport() || !got.CurrentThrough().Equal(at(through)) {
		t.Errorf("the report reads %s, want it in use and current through %v", format(report), at(through))
	}

	for path, want := range map[string]int64{"live-earlier/": 1, "live-same/": 5, "live-later/": 5} {
		if got := r.observation(lake, path); got == nil || got.Stats == nil || got.Stats.Count != want {
			t.Errorf("%s = %s, want %d files", path, format(got), want)
		}
	}
	if got := r.observation(lake, "gone-before/"); got == nil || got.Kind != observation.KindAbsent {
		t.Errorf("gone-before/ = %s, want absent", format(got))
	}
	if got := r.observation(lake, "gone-since/"); got != nil {
		t.Errorf("gone-since/ = %s, want none: it was registered when the report no longer speaks", format(got))
	}

	listing, _ := r.external(lake, "gs://inventories/lake/", 2, through+1)
	r.use(lake, listing, through+1)
	if _, _, err := r.store.DeleteInventory(r.ctx(), report.ID, ""); err != nil {
		t.Fatalf("DeleteInventory of the report = %v", err)
	}
	if got := r.observation(lake, "live-earlier/"); got == nil || got.ObservedFrom == nil || !got.ObservedFrom.Equal(at(through)) || !got.ObservedAt.Equal(at(stated)) || !got.CurrentThrough().Equal(at(through)) {
		t.Errorf("live-earlier/ after the report is deleted = %s, want observed from %v, observed at %v and current through %v", format(got), at(through), at(stated), at(through))
	}
	grouped, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{GroupKeys: []string{"team"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(grouped.GroupMembers, func(member storage.GroupMember) bool { return member.Path == "live-earlier/" })
	if index < 0 {
		t.Fatalf("the grouped query answered %s, want live-earlier/ among them", format(grouped.GroupMembers))
	}
	if got := grouped.GroupMembers[index].Observation; got == nil || !got.CurrentThrough().Equal(at(through)) {
		t.Errorf("live-earlier/ in a group = %s, want it current through %v", format(got), at(through))
	}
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

// testSettlementWithUse settles a completed managed listing with its use
// (SettleListing): its handle and InventoryInUse point at the settled listing's
// folder with Managed true, the previous inventory reads not in use,
// observations from the read are written, stored figures counted from the
// previous inventory are cleared, and SettledFolders.Dropped names the retired
// older listing.
func testSettlementWithUse(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(lake, "a/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "lab/", storage.RegisterPathInput{}, at(1))

	olderRun := r.running(lake, 1)
	settled, older, err := r.settle(storage.ListingSettlement{
		ID: olderRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
		FinishedAt: at(1), Result: listingResult(1, 1),
	})
	if err != nil || !settled {
		t.Fatalf("SettleListing older = (%t, %v)", settled, err)
	}
	replacedRun := r.running(lake, 2)
	settled, replaced, err := r.settle(storage.ListingSettlement{
		ID: replacedRun.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
		FinishedAt: at(2), Result: listingResult(2, 2),
	})
	if err != nil || !settled {
		t.Fatalf("SettleListing replaced = (%t, %v)", settled, err)
	}
	r.use(lake, replaced, 3)
	f := figuresRecord{record: r, lake: lake}
	f.publish()
	if !f.source().Complete || !f.stored("", false).Complete {
		t.Fatal("figures were not complete before SettleListing with use")
	}

	next := r.running(lake, 4)
	next.Result = listingResult(3, 5)
	use := useOf(lake, next, 5)
	aSeen := subtree(observation.KindPrefix, 5, 4, 40, nil, 2)
	use.Read.Captured["a/"] = true
	use.Read.Found["a/"] = aSeen

	settled, folders, err := r.store.SettleListing(r.ctx(), storage.ListingSettlement{
		ID: next.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted,
		FinishedAt: at(5), Result: next.Result, Use: &use,
	}, "", noFolders)
	if err != nil || !settled {
		t.Fatalf("SettleListing with use = (%t, %v), want settled", settled, err)
	}
	read := r.readInventory(next.ID)
	if read.Status != storage.InventoryCompleted || !read.InUse || read.UseError != nil {
		t.Errorf("settled inventory reads %s, want completed and in use with no use error", format(read))
	}
	if prev := r.readInventory(replaced.ID); prev.InUse {
		t.Errorf("previous inventory reads %s, want it not in use", format(prev))
	}
	r.wantInRecordHandle(lake, next, true, at(5))

	version := storage.InventoryVersion{InventoryID: next.ID, ManifestSHA256: manifest(3)}
	rootWant := fromInventory(use.Read.Found[""], version)
	aWant := fromInventory(aSeen, version)
	for path, want := range map[string]*storage.ObservationRecord{"": &rootWant, "a/": &aWant, "lab/": nil} {
		wantSame(t, "observation of "+strconv.Quote(path), r.observation(lake, path), want)
	}
	if stored := f.stored("", false); stored.Complete || len(stored.Own) != 0 || !same(stored.InventoryID, &next.ID) || stored.ManifestSHA256 != manifest(3) {
		t.Errorf("StoredFigures after SettleListing with use = %s, want incomplete with no own totals for %s", format(stored), format(next.ID))
	}
	if source := f.source(); source.Complete || !same(source.Handle.InventoryID, &next.ID) || source.Handle.ManifestSHA256 != manifest(3) {
		t.Errorf("FiguresSource after SettleListing with use = %s, want incomplete for %s", format(source), format(next.ID))
	}
	wantSame(t, "SettledFolders.Dropped", folders.Dropped, []storage.ListingFiles{{StorageID: lake, InventoryID: older.ID, Attempts: 1}})
	r.wantInventories("after SettleListing with use", lake, replaced.ID, next.ID)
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

// testHierarchicalNamespace keeps what an inventory says of its Azure storage
// account's namespace, however it is recorded, and gives a Bucket that of its
// inventory in use, nothing when that one does not say.
func testHierarchicalNamespace(t *testing.T, s *suite) {
	r := newRecord(t, s)
	bucket := r.gcsBucket("lake", "lake")
	bucket.Provider, bucket.Namespace = storage.BucketProviderAzure, "mediastore"
	lake := r.addBucket(bucket)

	for n, want := range []*bool{new(true), nil, new(false)} {
		managed := r.running(lake, n+1)
		managed.Result = listingResult(n+1, n+1)
		managed.Result.HierarchicalNamespace = want
		use := useOf(lake, managed, n+1)
		settled, read, err := r.settle(storage.ListingSettlement{ID: managed.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(n + 1), Result: managed.Result, Use: &use})
		if err != nil || !settled || !read.InUse {
			t.Fatalf("SettleListing = (%t, %v), reads %s; want it completed and in use", settled, err, format(read))
		}
		if got := read.Result.HierarchicalNamespace; !same(got, want) {
			t.Errorf("the inventory's hierarchical namespace = %s, want %s", format(got), format(want))
		}

		handle, found, err := r.store.GetInventoryHandle(r.ctx(), lake)
		if err != nil || !found || !same(handle.HierarchicalNamespace, want) {
			t.Errorf("GetInventoryHandle = (%s, %t, %v), want the hierarchical namespace %s", format(handle), found, err, format(want))
		}
		bucket, err := r.store.GetBucketByID(r.ctx(), lake.Payload)
		if err != nil || !same(bucket.HierarchicalNamespace, want) {
			t.Errorf("GetBucketByID = (%s, %v), want the hierarchical namespace %s", format(bucket), err, format(want))
		}
	}

	row := r.committed(lake, storage.OriginImported, 9, 9)
	row.Result.HierarchicalNamespace = new(true)
	received, _ := r.receive(row)
	if got := r.readInventory(received.ID).Result.HierarchicalNamespace; !same(got, new(true)) {
		t.Errorf("a received inventory's hierarchical namespace = %s, want true", format(got))
	}
}
