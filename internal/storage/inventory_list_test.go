// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// TestListingEndTakesTheFirstRuleThatHolds checks createInventory's four
// rules in their order.
func TestListingEndTakesTheFirstRuleThatHolds(t *testing.T) {
	finished := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	size := int64(9)
	whole := &ImportedListing{OfStorage: true, Whole: true, ListingFinishedAt: &finished, FileCount: 3, SizeBytes: &size, ManifestSHA256: "m"}
	full := *whole
	full.Full = true
	partial := &ImportedListing{OfStorage: true, Whole: false, ListingFinishedAt: &finished}
	cancelAsked := InventoryRecord{CancelRequestedAt: &finished}
	failed := &ListingOutcome{Failed: true, Reason: "access_denied"}
	ended := &ListingOutcome{}
	stopped := &ListingOutcome{Interrupted: true}

	for _, test := range []struct {
		name     string
		record   InventoryRecord
		stop     listingStop
		status   InventoryStatus
		coverage InventoryCoverage
		reason   string
	}{
		{"a whole listing that left something out", InventoryRecord{}, listingStop{false, whole, true, ended}, InventoryCompleted, InventoryCoverageTruncated, ""},
		{"a whole listing, after a cancel was asked", cancelAsked, listingStop{false, &full, true, failed}, InventoryCompleted, InventoryCoverageFull, ""},
		{"a cancel asked", cancelAsked, listingStop{false, nil, false, failed}, InventoryCanceled, "", ""},
		{"a listing that does not cover the storage", InventoryRecord{}, listingStop{false, partial, true, ended}, InventoryFailed, "", "incomplete"},
		{"a whole listing short of its end, of a lister that ran to it", InventoryRecord{}, listingStop{false, whole, false, ended}, InventoryFailed, "", "incomplete"},
		{"a whole listing short of its end, of a lister stopped", InventoryRecord{}, listingStop{false, whole, false, stopped}, InventoryInterrupted, "", ""},
		{"a whole listing short of its end, of a process that died", InventoryRecord{}, listingStop{false, whole, false, nil}, InventoryInterrupted, "", ""},
		{"a lister that failed", InventoryRecord{}, listingStop{false, nil, false, failed}, InventoryFailed, "", "access_denied"},
		{"a lister that could not be started", InventoryRecord{}, listingStop{true, nil, false, nil}, InventoryFailed, "", "unknown"},
		{"a lister that can carry on", InventoryRecord{}, listingStop{false, nil, false, stopped}, InventoryInterrupted, "", ""},
		{"a process that ended with no report", InventoryRecord{}, listingStop{false, nil, false, nil}, InventoryInterrupted, "", ""},
	} {
		status, result, failure := listingEnd(test.record, test.stop, finished)
		if status != test.status || (result != nil) != (status == InventoryCompleted) || (failure != nil) != (status == InventoryFailed) {
			t.Errorf("%s: (%s, %+v, %+v)", test.name, status, result, failure)
			continue
		}
		if result != nil && (result.Coverage != test.coverage || *result.FileCount != 3 || result.ListingFinishedAt != finished) {
			t.Errorf("%s: result %+v", test.name, result)
		}
		if failure != nil && (failure.Code != listingFailed || failure.Details["reason"] != test.reason) {
			t.Errorf("%s: error %+v", test.name, failure)
		}
	}
}

// slotStore holds one active managed inventory of a storage until a
// settlement ends it, and keeps that settlement.
type slotStore struct {
	InventoryListStore
	record  InventoryRecord
	settled *ListingSettlement
}

func (store *slotStore) ActiveInventory(context.Context, extid.StorageID) (InventoryRecord, bool, error) {
	return store.record, store.settled == nil, nil
}

func (store *slotStore) InventoryAttachmentBinding(context.Context, extid.StorageID) (RefreshBinding, error) {
	return RefreshBinding{}, nil
}

func (store *slotStore) ListingAttemptState(context.Context, extid.Payload, int64) (ListingAttemptState, error) {
	return ListingAttemptState{Status: store.record.Status}, nil
}

func (store *slotStore) SettleListing(_ context.Context, settlement ListingSettlement, _ string, _ ListingFolderPlan) (bool, SettledFolders, error) {
	store.settled = &settlement
	return true, SettledFolders{}, nil
}

// unreadableRunner is the runner of an inventory whose files cannot be
// read: its Inspect fails with inspectErr, or, when that is nil, the
// Carried of its inspection fails with probeErr.
type unreadableRunner struct {
	ListingRunner
	inspectErr error
	probeErr   error
}

func (runner unreadableRunner) Inspect(context.Context, extid.StorageID, extid.Payload) (ListingInspection, error) {
	if runner.inspectErr != nil {
		return nil, runner.inspectErr
	}
	return unprobedInspection{err: runner.probeErr}, nil
}

// unprobedInspection is an inspection whose owner lock cannot be probed.
type unprobedInspection struct {
	ListingInspection
	err error
}

func (inspection unprobedInspection) Carried() (bool, error) {
	return false, inspection.err
}

func (unprobedInspection) Close() error {
	return nil
}

// TestAnActiveInventoryWhoseFilesCannotBeReadIsSettledFailed checks that
// an active managed inventory that no process of this lister carries, and
// whose folder cannot be opened or whose owner lock cannot be probed, is
// settled failed with the reason unknown, so that its storage is no longer
// being listed.
func TestAnActiveInventoryWhoseFilesCannotBeReadIsSettledFailed(t *testing.T) {
	denied := &fs.PathError{Op: "openat", Path: "fs_one", Err: fs.ErrPermission}
	for _, test := range []struct {
		name   string
		runner unreadableRunner
	}{
		{"a folder that cannot be opened", unreadableRunner{inspectErr: denied}},
		{"an owner lock that cannot be probed", unreadableRunner{probeErr: denied}},
	} {
		store := &slotStore{record: InventoryRecord{
			ID:        extid.Payload{1},
			StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}},
			Status:    InventoryRunning,
			Ownership: InventoryManaged,
		}}
		lister := NewInventoryLister(store, nil, nil, test.runner, OwnHome{}, false)

		_, found, err := lister.activeInventory(context.Background(), store.record.StorageID)
		_ = lister.Close(context.Background())
		if err != nil || found {
			t.Errorf("%s: activeInventory found %t, %v", test.name, found, err)
			continue
		}
		settled := store.settled
		if settled == nil || settled.Status != InventoryFailed || settled.ListingError == nil || settled.ListingError.Details["reason"] != "unknown" {
			t.Errorf("%s: settled %+v", test.name, settled)
		}
	}
}

// finishedEvidence is the evidence of a listing that ran to the end of
// the whole storage, whose ReadListing fails with err when it is set.
type finishedEvidence struct {
	err error
}

func (finishedEvidence) Outcome(int64) *ListingOutcome {
	return &ListingOutcome{}
}

func (finishedEvidence) ReachedEnd() bool {
	return true
}

func (evidence *finishedEvidence) ReadListing(context.Context, RefreshBinding, func()) (ImportedListing, error) {
	if evidence.err != nil {
		return ImportedListing{}, evidence.err
	}
	finished := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	return ImportedListing{OfStorage: true, Whole: true, ListingFinishedAt: &finished, ManifestSHA256: "m"}, nil
}

// TestAListingThatCannotBeReadNowIsLeftForTheNextReader checks that a
// finished listing whose read fails with an error of the record is not
// settled interrupted or failed, and that the next settlement, once the
// read succeeds, completes it.
func TestAListingThatCannotBeReadNowIsLeftForTheNextReader(t *testing.T) {
	store := &slotStore{record: InventoryRecord{
		ID:        extid.Payload{1},
		StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}},
		Status:    InventoryRunning,
		Ownership: InventoryManaged,
	}}
	lister := NewInventoryLister(store, nil, nil, unreadableRunner{}, OwnHome{}, false)
	defer func() { _ = lister.Close(context.Background()) }()
	busy := errors.New("database is locked")
	evidence := &finishedEvidence{err: busy}

	err := lister.settleAttempt(context.Background(), store.record, evidence, false, SettledByWrite)
	if !errors.Is(err, busy) || store.settled != nil {
		t.Fatalf("settleAttempt with the read failing = %v, settled %+v", err, store.settled)
	}

	evidence.err = nil
	err = lister.settleAttempt(context.Background(), store.record, evidence, false, SettledByWrite)
	if err != nil || store.settled == nil || store.settled.Status != InventoryCompleted {
		t.Fatalf("settleAttempt with the read succeeding = %v, settled %+v", err, store.settled)
	}
}

// insertRecorder appends "insert" to events at each insert of a pending
// inventory, and answers it lost to another, so that start abandons what
// it held.
type insertRecorder struct {
	InventoryListStore
	events *[]string
}

func (store insertRecorder) InsertPendingInventory(context.Context, PendingInventory) (InventoryRecord, bool, error) {
	*store.events = append(*store.events, "insert")
	return InventoryRecord{}, false, nil
}

// holdRecorder appends "held" to events once each Hold has made an
// inventory's workspace and locked its owner lock.
type holdRecorder struct {
	ListingRunner
	events *[]string
}

func (runner holdRecorder) Hold(extid.StorageID, extid.Payload) (ListingProcess, error) {
	*runner.events = append(*runner.events, "held")
	return abandonedProcess{}, nil
}

// abandonedProcess is a held listing that gives itself up.
type abandonedProcess struct {
	ListingProcess
}

func (abandonedProcess) Abandon() error {
	return nil
}

// TestAnInventoryIsRecordedOnlyOnceItsFilesAreHeld pins why no reader
// meets an active managed inventory whose workspace is not there yet,
// which it would take for a listing no process carries: start writes the
// row only after Hold has made the workspace and locked the owner lock.
func TestAnInventoryIsRecordedOnlyOnceItsFilesAreHeld(t *testing.T) {
	var events []string
	lister := NewInventoryLister(insertRecorder{events: &events}, nil, nil, holdRecorder{events: &events}, OwnHome{}, false)
	defer func() { _ = lister.Close(context.Background()) }()

	storageID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}}
	_, created, err := lister.start(context.Background(), storageID, ListingTarget{}, nil)
	if err != nil || created {
		t.Fatalf("start = %t, %v", created, err)
	}
	if !slices.Equal(events, []string{"held", "insert"}) {
		t.Fatalf("events = %q, want the hold before the insert", events)
	}
}

// TestTheSettledInventoryFolderClaimsOnlyItsOwnRow plans the folders a
// settlement registers: the inventory's folder is written over a
// registered row only when that row is Varve's for this inventory, so a
// row a person registered there first is left as they wrote it.
func TestTheSettledInventoryFolderClaimsOnlyItsOwnRow(t *testing.T) {
	home := OwnHome{Directory: "/varve", Folder: func(context.Context, string) bool { return true }}
	lister := NewInventoryLister(nil, nil, nil, nil, home, true)
	settlement := ListingSettlement{ID: extid.Payload{1}, StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}, Status: InventoryCanceled}
	place := OwnFolderPlace{Filesystem: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{3}}}, Home: "home"}

	rows := lister.folderPlan(context.Background(), settlement)(place, ListedStorage{})
	if len(rows) == 0 {
		t.Fatal("no folder planned")
	}
	folder := rows[len(rows)-1]
	named := extid.NewInventoryID(settlement.ID).String()
	if !strings.HasSuffix(folder.Path, "/"+named) {
		t.Fatalf("last row = %q, want the inventory's folder", folder.Path)
	}
	if folder.Admits(map[string]AttributeValue{"owner": "me"}) {
		t.Fatal("the inventory's folder admits a person's row")
	}
	if !folder.Admits(map[string]AttributeValue{inventoryIDAttribute: named}) {
		t.Fatal("the inventory's folder does not admit its own row")
	}
}
