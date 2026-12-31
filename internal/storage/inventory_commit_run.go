// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// PendingCommit is an inventory as commitInventory records it, before its
// listing is read. Location is empty for a listing that Varve copies, which
// alone has a CommitKey and ImportedFrom. ManifestSHA256 is the hex digest of
// the manifest committed, empty while it is not known.
type PendingCommit struct {
	ID             extid.Payload
	StorageID      extid.StorageID
	RequestedAt    time.Time
	Origin         InventoryOrigin
	ManifestSHA256 string
	CommitKey      string
	ImportedFrom   string
	Location       string
}

// Ownership says whose the files of row are, by where they are.
func (row PendingCommit) Ownership() InventoryOwnership {
	if row.Location != "" {
		return InventoryExternal
	}
	return InventoryReceived
}

// isOf reports whether active, the storage's active inventory, is the commit
// that row asks for again.
func (row PendingCommit) isOf(active InventoryRecord) bool {
	if row.Location == "" {
		return active.CommitKey == row.CommitKey
	}
	return active.Location != nil && *active.Location == row.Location && active.CommittedManifestSHA256 == row.ManifestSHA256
}

// CommitSettlement is how the commit of an inventory ended: the status it ended
// in and what that status holds, Listing for completed, ListingError for failed
// and InterruptionReason for interrupted, each empty otherwise.
type CommitSettlement struct {
	ID        extid.Payload
	StorageID extid.StorageID

	// CancelSeen is ListingSettlement.CancelSeen.
	CancelSeen bool

	Status             InventoryStatus
	InterruptionReason InterruptionReason
	FinishedAt         time.Time

	// Listing is what the listing was found to hold. Of its members only those
	// from Snapshot to Result are read.
	Listing      *ExternalInventory
	ListingError *InventoryError

	// Use puts a completed inventory in use in the settling transaction, and
	// UseRefusal is, in its place, why it is not. Both are nil for one that is
	// not to be put in use, and for every other ending.
	Use        *InventoryUse
	UseRefusal *InventoryError

	// KeptUnused is the most received inventories not in use, and the most commits
	// that did not complete, that the storage keeps of each origin
	// (InventoryReceiveStore.SettleCommit). 0 deletes none,
	// as a read that settles a commit does.
	KeptUnused int
}

// commitSource is the listing that one commit reads, and what the commit holds
// for it.
type commitSource interface {
	// read reads and checks the listing, and copies it first when Varve keeps a
	// copy.
	read(ctx context.Context) (ImportedListing, error)

	// keep moves a copy to where the files of the inventory id are, and marks the
	// place it came from as about to be recorded.
	keep(ctx context.Context, id extid.Payload) error

	// location is where the files of the inventory id are once kept.
	location(id extid.Payload) string

	// recorded gives up the place the listing came from, once the inventory is
	// completed. abandon takes back what keep did, for one that is not.
	recorded(ctx context.Context) error
	abandon(ctx context.Context, id extid.Payload) error

	// close gives back what the commit holds, a copy not kept included.
	close() error
}

// start records row running, under a new ID, and starts its work, which reads
// source and closes it. What shows that this process carries the commit is taken
// before the row is written, so no reader ever settles one that is only
// starting. When row is not recorded, source is closed, and the commit it
// repeats is answered instead.
func (receiver *InventoryReceiver) start(ctx context.Context, row PendingCommit, use bool, source commitSource) (Received, error) {
	started := false
	defer func() {
		if !started {
			receiver.lister.logError(ctx, "files not all removed after a commit", InventoryRecord{StorageID: row.StorageID}, source.close())
		}
	}()

	// A losing insert answers the inventory that another request recorded first,
	// which is checked again as any active one.
	for range 2 {
		active, found, err := receiver.lister.activeInventory(ctx, row.StorageID)
		if err != nil {
			return Received{}, err
		}
		if found {
			return joinCommit(row, active)
		}

		record, created, err := receiver.insert(ctx, row, use, source)
		started = created
		if err != nil || created || !record.Status.Active() {
			return Received{Inventory: record, Created: created}, err
		}
	}
	active, found, err := receiver.lister.activeInventory(ctx, row.StorageID)
	if err != nil {
		return Received{}, err
	}
	if !found {
		return Received{}, errListingsKeepEnding
	}
	return joinCommit(row, active)
}

// joinCommit answers row with active, the commit that it repeats, and refuses
// it for any other active inventory.
func joinCommit(row PendingCommit, active InventoryRecord) (Received, error) {
	if row.isOf(active) {
		return Received{Inventory: active}, nil
	}
	return Received{}, InventoryInProgress(active)
}

// insert records row and starts its work, or returns the inventory that kept it
// from being recorded, with false.
func (receiver *InventoryReceiver) insert(ctx context.Context, row PendingCommit, use bool, source commitSource) (InventoryRecord, bool, error) {
	lister := receiver.lister
	row.RequestedAt = Instant(receiver.importer.now())
	id, err := extid.NewPayload(row.RequestedAt, receiver.importer.random)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	row.ID = id
	work, err := lister.carry(carriedWork{inventory: id})
	if err != nil {
		return InventoryRecord{}, false, err
	}
	release, err := receiver.inbox.HoldCommit(ctx, row.StorageID, id, row.RequestedAt)
	if err != nil {
		lister.drop(carriedWork{inventory: id})
		return InventoryRecord{}, false, err
	}
	record, created, err := receiver.store.InsertCommit(ctx, row)
	if err != nil && rowUncertain(err) {
		// The record can hold the row whatever its write said. One that it comes
		// to hold later is settled by its next reader.
		if stored, readErr := receiver.store.GetInventoryRecord(context.WithoutCancel(ctx), id); readErr == nil {
			record, created, err = stored, true, nil
		}
	}
	if err != nil || !created {
		lister.drop(carriedWork{inventory: id})
		lister.logError(ctx, "files not all removed after a commit", InventoryRecord{StorageID: row.StorageID}, release())
		return record, false, err
	}

	go receiver.run(work, record, use, source, release)
	return record, true, nil
}

// run does the work of the commit of record and settles it. Ending ctx, or a
// request to cancel, stops it.
func (receiver *InventoryReceiver) run(ctx context.Context, record InventoryRecord, use bool, source commitSource, release func() error) {
	lister := receiver.lister
	defer lister.drop(carriedWork{inventory: record.ID})
	go lister.watchCancel(ctx, record.ID, func(ctx context.Context) bool {
		current, err := receiver.store.GetInventoryRecord(ctx, record.ID)
		return err == nil && current.CancelRequestedAt != nil
	})

	// The record's writes outlive the stop of the work.
	write := context.WithoutCancel(ctx)
	settlement, err := guarded(func() (CommitSettlement, error) { return receiver.read(ctx, record, use, source) })
	// A reader that finds the inventory ended waits until nothing is held or left
	// of the commit (InventoryDeletions).
	lister.deletions.settle(record.ID, func() []extid.Payload {
		defer func() { lister.logError(write, "files not all removed after a commit", record, release()) }()
		uncertain := false
		if err == nil {
			var settled bool
			var deleted []extid.Payload
			if settled, deleted, err = receiver.complete(write, record, settlement, source); settled {
				return deleted
			}
			uncertain = err != nil && writeUncertain(err)
		}

		// A drop-off is free again before a reader sees that its commit has ended,
		// unless the record may still take the inventory as completed: then only
		// once it cannot.
		unfinished := receiver.unfinished(ctx, record, err)
		give := func() error {
			return errors.Join(source.abandon(write, record.ID), source.close())
		}
		if !uncertain {
			lister.logError(write, "files not all removed after a commit", record, give())
			lister.settleCommit(write, record, unfinished, SettledByWrite)
		} else if lister.settleCommit(write, record, unfinished, SettledByWrite) {
			lister.logError(write, "files not all removed after a commit", record, give())
		} else {
			lister.logError(write, "a copy left for a later commit to remove", record, source.close())
		}
		return nil
	})
}

// read reads the listing of source, keeps it, and prepares its use. The error is
// why the commit does not complete.
func (receiver *InventoryReceiver) read(ctx context.Context, record InventoryRecord, use bool, source commitSource) (CommitSettlement, error) {
	id := record.ID
	listing, err := source.read(ctx)
	if err == nil {
		err = ctx.Err() // The read can succeed as its context ends.
	}
	if err != nil {
		return CommitSettlement{}, err
	}
	row := receiver.importer.newRow(record.StorageID, listing)
	if err := source.keep(ctx, id); err != nil {
		return CommitSettlement{}, err
	}

	settlement := CommitSettlement{ID: id, StorageID: record.StorageID, Status: InventoryCompleted, Listing: &row, KeptUnused: keptUnusedReceived}
	if use && record.Origin == OriginImported {
		kept, err := receiver.importer.keepsInUse(ctx, record.StorageID, listing)
		if err != nil {
			return CommitSettlement{}, err
		}
		use = !kept
	}
	if use {
		completed := record
		completed.Status, completed.Result, completed.StorageMatch = InventoryCompleted, &row.Result, row.StorageMatch
		if row.ScopePrefix != "" {
			completed.ScopePrefix = &row.ScopePrefix
		}
		prepared, err := receiver.importer.prepareUse(ctx, UsableInventory{Record: completed, Snapshot: row.Snapshot}, source.location(id))
		refusal, refused := UseRefusal(err)
		switch {
		case err == nil:
			settlement.Use = &prepared
		case refused:
			settlement.UseRefusal = &refusal
		case ctx.Err() == nil:
			// Its listing is whole, and it can be put in use by name.
			receiver.lister.logError(ctx, "a committed inventory was not put in use", record, err)
			settlement.UseRefusal = UseNotFinished()
		}
	}
	return settlement, ctx.Err()
}

// completeTries and completePause bound how often, and how far apart, a commit
// whose listing is whole asks the record to take it.
const (
	completeTries = 5
	completePause = time.Second
)

// complete writes settlement, which completes record, gives up what the commit
// held, and returns the inventories it deleted, nil when it cannot tell. It
// reports false, and nothing given up, when the record does not take it: with an
// error, or without one when the inventory is no longer active or a cancel was
// asked for.
func (receiver *InventoryReceiver) complete(ctx context.Context, record InventoryRecord, settlement CommitSettlement, source commitSource) (settled bool, deleted []extid.Payload, err error) {
	lister := receiver.lister
	var dropped []ListingFiles
	known := true
	for try := 1; ; try++ {
		settlement.FinishedAt = Instant(lister.now())
		settled, dropped, err = receiver.store.SettleCommit(ctx, settlement, receiver.recordHome)
		if err == nil {
			break
		}
		// The write can have been made whatever it said.
		if current, readErr := receiver.store.GetInventoryRecord(ctx, record.ID); readErr == nil && current.Status == InventoryCompleted {
			settled, known, err = true, false, nil
			break
		}
		if try == completeTries || !writeUncertain(err) {
			return false, nil, err
		}
		time.Sleep(completePause)
	}
	if !settled {
		return false, nil, nil
	}
	lister.logCommitEnded(ctx, settlement)
	lister.logError(ctx, "files not all removed after a commit", record,
		errors.Join(receiver.removeListings(ctx, dropped), source.recorded(ctx), source.close()))
	if !known {
		return true, nil, nil
	}
	return true, inventoriesOf(dropped), nil
}

// unfinished is how a commit of record ends that does not complete, because of
// err: interrupted once ctx has ended, and failed otherwise.
func (receiver *InventoryReceiver) unfinished(ctx context.Context, record InventoryRecord, err error) CommitSettlement {
	settlement := CommitSettlement{ID: record.ID, StorageID: record.StorageID, KeptUnused: keptUnusedReceived}
	if ctx.Err() != nil || err == nil {
		settlement.Status, settlement.InterruptionReason = InventoryInterrupted, InterruptionStopped
		return settlement
	}
	failure, known := commitFailure(err)
	if !known {
		receiver.lister.logError(ctx, "a commit failed", record, err)
	}
	settlement.Status, settlement.ListingError = InventoryFailed, &failure
	return settlement
}

// commitFailure is what the inventory of a commit that err failed records, and
// whether it says all there is to say: the refusal of its listing, UNAVAILABLE
// for one that the server could not read or keep then, and any other as
// LISTING_FAILED.
func commitFailure(err error) (InventoryError, bool) {
	var failure *apierr.Error
	if errors.As(err, &failure) {
		switch failure.Code() {
		case codeInvalidInventory:
			return InventoryError{Code: string(codeInvalidInventory), Details: failure.Details()}, true
		case apierr.CodeUnavailable:
			return InventoryError{Code: string(apierr.CodeUnavailable), Details: map[string]any{}}, false
		}
	}
	return InventoryError{Code: listingFailed, Details: map[string]any{"reason": "unknown"}}, false
}

// CommitHolds shows, across processes, which of them carries the commit of an
// inventory.
type CommitHolds interface {
	// HoldCommit shows that this process carries the commit of the inventory id,
	// recorded at at, until release. A process that ends holds nothing.
	HoldCommit(ctx context.Context, storageID extid.StorageID, id extid.Payload, at time.Time) (release func() error, err error)

	// CommitHeld reports whether any process carries it.
	CommitHeld(ctx context.Context, storageID extid.StorageID, id extid.Payload, at time.Time) (bool, error)
}

// SettlingCommits makes lister settle the active inventories of commits that no
// process carries any more, as holds shows them, and returns it. Without holds
// it leaves them as they are.
func (lister *InventoryLister) SettlingCommits(holds CommitHolds) *InventoryLister {
	lister.commits = holds
	return lister
}

// settleUncarriedCommit is settleUncarried of record, an active inventory that a
// client committed: nothing carries its work on, so it ends interrupted. A hold
// that cannot be read shows no process, so that it never keeps the storage from
// being listed.
func (lister *InventoryLister) settleUncarriedCommit(ctx context.Context, record InventoryRecord, by SettledBy) (bool, error) {
	if lister.commits == nil {
		return false, nil
	}
	held, err := lister.commits.CommitHeld(ctx, record.StorageID, record.ID, record.CreatedAt)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if held && err == nil {
		return false, nil
	}
	lister.logError(ctx, "the hold of a commit cannot be read", record, err)
	lost := CommitSettlement{ID: record.ID, StorageID: record.StorageID, Status: InventoryInterrupted, InterruptionReason: InterruptionProcessLost}
	return true, lister.settleCommitOnce(ctx, record, lost, by)
}

// settleCommit writes settlement, which does not complete record, and reports
// whether the inventory has ended. A failure is logged, and leaves the inventory
// to its next reader.
func (lister *InventoryLister) settleCommit(ctx context.Context, record InventoryRecord, settlement CommitSettlement, by SettledBy) bool {
	err := lister.settleCommitOnce(ctx, record, settlement, by)
	lister.logError(ctx, "the end of a commit was not recorded", record, err)
	return err == nil
}

// settleCommitOnce writes settlement, canceled in its place when a cancel was
// asked for, and once more when one was asked for before the write. An inventory
// that has ended already is left as it is.
func (lister *InventoryLister) settleCommitOnce(ctx context.Context, record InventoryRecord, settlement CommitSettlement, by SettledBy) error {
	if by != SettledByWrite {
		settlement.KeptUnused = 0
	}
	for range 2 {
		current, err := lister.store.GetInventoryRecord(ctx, record.ID)
		if errors.Is(err, ErrInventoryNotFound) || err == nil && !current.Status.Active() {
			return nil
		}
		if err != nil {
			return err
		}
		if current.CancelRequestedAt != nil {
			settlement.CancelSeen = true
			settlement.Status, settlement.InterruptionReason, settlement.ListingError = InventoryCanceled, "", nil
		}
		settlement.FinishedAt = Instant(lister.now())
		settled, dropped, err := lister.store.SettleCommit(ctx, settlement, lister.home.Directory)
		if err != nil {
			return err
		}
		if settled {
			lister.logCommitEnded(ctx, settlement)
			lister.removeDropped(ctx, record.ID, dropped)
			return nil
		}
	}
	return nil
}

// logCommitEnded logs how a commit ended, in one line at Info (LoggingTo).
func (lister *InventoryLister) logCommitEnded(ctx context.Context, settlement CommitSettlement) {
	if lister.logger == nil {
		return
	}
	attributes := []any{"storage_id", settlement.StorageID.String(), "inventory_id", extid.NewInventoryID(settlement.ID).String(), "status", string(settlement.Status)}
	if settlement.ListingError != nil {
		attributes = append(attributes, "code", settlement.ListingError.Code)
	}
	lister.logger.InfoContext(ctx, "commit ended", attributes...)
}

// logError logs err, nil for none, met by the work for record, under message
// (LoggingTo).
func (lister *InventoryLister) logError(ctx context.Context, message string, record InventoryRecord, err error) {
	if err == nil || lister.logger == nil {
		return
	}
	attributes := []any{"storage_id", record.StorageID.String()}
	if record.ID != (extid.Payload{}) {
		attributes = append(attributes, "inventory_id", extid.NewInventoryID(record.ID).String())
	}
	lister.logger.ErrorContext(ctx, message, append(attributes, "error", err.Error())...)
}
