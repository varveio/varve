// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ReportConversionTarget describes a server-side report conversion attempt.
type ReportConversionTarget struct {
	Format  string
	Source  string
	Options map[string]string
}

// ListingTarget is what one attempt lists: the folder Root of a local
// Filesystem, a RemoteFilesystem, a Bucket (listed without credentials when
// Anonymous), or a Report conversion.
type ListingTarget struct {
	Root             string
	Bucket           *BucketRefreshBinding
	RemoteFilesystem *RemoteFilesystemBinding
	Report           *ReportConversionTarget
	Anonymous        bool
}

// ListingAttemptState is what the process that carries an attempt reads
// of it while it runs: its status, whether a cancel was asked for, and
// RetainedStart, the beginning of the earliest attempt whose listing it
// carries on, nil when it began anew.
type ListingAttemptState struct {
	Status          InventoryStatus
	CancelRequested bool
	RetainedStart   *time.Time
}

// ListingResume is resumeInventory's write: the inventory ID of the
// storage StorageID, interrupted at Attempt, starts its next attempt,
// which carries on from the checkpoint when CarriesOn.
type ListingResume struct {
	ID        extid.Payload
	StorageID extid.StorageID
	Attempt   int64
	CarriesOn bool
}

// ErrListingFilesMissing is an inventory whose folder is no longer there:
// no attempt can be held in it again.
var ErrListingFilesMissing = errors.New("the inventory's folder is no longer there")

// ErrListingHeld is an inventory whose folder another process holds.
var ErrListingHeld = errors.New("another process holds the inventory's folder")

// cancelPoll is how often a carried attempt reads whether another process
// asked it to stop. A cancel asked for in this process stops it at once.
const cancelPoll = time.Second

// InventoryChange is the inventory this operation answered and whether it
// recorded a stop request or started a new attempt.
type InventoryChange struct {
	Inventory InventoryRecord
	Changed   bool
}

// Cancel asks the listing of the inventory id to stop (cancelInventory)
// and answers the inventory as the request left it: canceling when it
// was pending or running, and as it is otherwise, after settling it when
// no process carries its listing any more. The listing ends as the four
// rules say, by the process that carries it: this one at once, another
// one once it reads the request. Of a completed inventory it stops the
// analysis that this process makes, if any.
func (lister *InventoryLister) Cancel(ctx context.Context, id extid.Payload) (InventoryChange, error) {
	record, err := lister.settledRecord(ctx, id)
	if err != nil {
		return InventoryChange{}, err
	}
	if record.Status == InventoryCompleted {
		return InventoryChange{Inventory: record, Changed: lister.cancelAnalysis(record)}, nil
	}
	if record.Status != InventoryPending && record.Status != InventoryRunning {
		return InventoryChange{Inventory: record}, nil
	}

	// The answer is the row the request's own write left, so it is the
	// canceling inventory and never a settlement that follows it.
	canceling, requested, err := lister.store.RequestListingCancel(ctx, id, Instant(lister.now()))
	if err != nil {
		return InventoryChange{}, err
	}
	if !requested {
		record, err := lister.settledRecord(ctx, id)
		return InventoryChange{Inventory: record}, err
	}
	lister.stopCarried(carriedWork{inventory: id})
	return InventoryChange{Inventory: canceling, Changed: true}, nil
}

// Resume starts the next attempt of the interrupted inventory id
// (resumeInventory) and answers it pending, with resumeInventory's checks
// in their order. A resume that another one holds waits, within ctx and
// resumeContention, until that one has started its attempt or given up,
// and then reads the inventory again and checks it in order. One that
// finds the inventory changed since it read it checks it again at once,
// however long it took to get there. The listing goes on after Resume
// returns, as Create's does.
func (lister *InventoryLister) Resume(ctx context.Context, id extid.Payload) (InventoryChange, error) {
	deadline := lister.now().Add(resumeContention)
	for {
		record, err := lister.settledRecord(ctx, id)
		if err != nil {
			return InventoryChange{}, err
		}
		if record.Status != InventoryInterrupted {
			return InventoryChange{}, inventoryNotResumable(record, "status")
		}
		if record.Ownership != InventoryManaged {
			return InventoryChange{}, inventoryNotResumable(record, "committed_listing")
		}
		if record.IsReport() {
			return InventoryChange{}, inventoryNotResumable(record, "report_conversion")
		}

		resumed, err := lister.resumeInterrupted(ctx, record)
		if errors.Is(err, errResumeStale) {
			continue
		}
		if err == nil {
			return InventoryChange{Inventory: resumed, Changed: true}, nil
		}
		if !errors.Is(err, errResumeContended) {
			return InventoryChange{}, err
		}
		if lister.now().After(deadline) {
			return InventoryChange{}, errResumeHeld
		}
		select {
		case <-ctx.Done():
			return InventoryChange{}, ctx.Err()
		case <-time.After(contentionPoll):
		}
	}
}

// resumeContention bounds how long a resume waits for another that holds
// the inventory, reading it again every contentionPoll.
const (
	resumeContention = 10 * time.Second
	contentionPoll   = 20 * time.Millisecond
)

// errResumeContended is a resume that another holds: this process carries
// the inventory's listing already, or another process holds its folder.
// Resume waits and reads the inventory again; it is never an answer.
var errResumeContended = errors.New("another request is resuming the inventory")

// errResumeStale is a resume whose inventory changed after it was read:
// its status or attempt is no longer the one read. Resume reads it again
// and checks it in order at once; it is never an answer.
var errResumeStale = errors.New("the inventory changed while it was being resumed")

// errResumeHeld refuses a resume whose competitor has held the inventory
// for longer than resumeContention.
var errResumeHeld = apierr.New(apierr.CodeUnavailable, "another request is resuming the inventory; ask again", nil)

// resumeInterrupted is Resume of record, read interrupted: what shows that
// this process carries its listing is taken first, then its folder is held
// again (check 2), then checks 3 and 4, the write, and the start of the
// attempt.
func (lister *InventoryLister) resumeInterrupted(ctx context.Context, record InventoryRecord) (InventoryRecord, error) {
	attemptCtx, err := lister.carry(carriedWork{inventory: record.ID})
	if errors.Is(err, errCarried) {
		return InventoryRecord{}, errResumeContended
	}
	if err != nil {
		return InventoryRecord{}, err
	}

	resumed, err := lister.resume(ctx, attemptCtx, record)
	if err != nil {
		lister.drop(carriedWork{inventory: record.ID})
	}
	return resumed, err
}

// resume is resumeInterrupted once this process carries the listing: its
// folder is held again (check 2), the inventory is read again to see that
// it is still as record was read, then checks 3 and 4, then the write and
// the start of the attempt in attemptCtx.
func (lister *InventoryLister) resume(ctx, attemptCtx context.Context, record InventoryRecord) (InventoryRecord, error) {
	process, err := lister.runner.Reopen(record.StorageID, record.ID)
	switch {
	case errors.Is(err, ErrListingFilesMissing):
		return InventoryRecord{}, inventoryNotResumable(record, "workspace_missing")
	case errors.Is(err, ErrListingHeld):
		return InventoryRecord{}, errResumeContended
	case err != nil:
		return InventoryRecord{}, err
	}
	if err := lister.stillAsRead(ctx, record); err != nil {
		return InventoryRecord{}, errors.Join(err, process.Release())
	}

	resumed, target, err := lister.resumeHeld(ctx, record, process)
	if err != nil {
		return InventoryRecord{}, errors.Join(err, process.Release())
	}
	go lister.run(attemptCtx, process, resumed, target)
	return resumed, nil
}

// stillAsRead reads the inventory of record again, once its folder is
// held: one whose status or attempt has changed since record was read,
// as another resume that ran to its end between the read and the hold
// leaves it, is errResumeStale, so that Resume checks it again in order.
func (lister *InventoryLister) stillAsRead(ctx context.Context, record InventoryRecord) error {
	current, err := lister.store.GetInventoryRecord(ctx, record.ID)
	if err != nil {
		return err
	}
	if current.Status != record.Status || *attemptOrFirst(current.Attempt) != *attemptOrFirst(record.Attempt) {
		return errResumeStale
	}
	return nil
}

// resumeHeld is checks 3 and 4 of resumeInventory, in the contract's
// order, and its write, for an inventory whose folder process holds, and
// what the attempt lists.
func (lister *InventoryLister) resumeHeld(ctx context.Context, record InventoryRecord, process ListingProcess) (InventoryRecord, ListingTarget, error) {
	active, found, err := lister.activeInventory(ctx, record.StorageID)
	if err != nil {
		return InventoryRecord{}, ListingTarget{}, err
	}
	if found {
		return InventoryRecord{}, ListingTarget{}, StorageBeingListed(active)
	}
	place, err := lister.readPlace(ctx, record.StorageID, record.Anonymous)
	if err != nil {
		return InventoryRecord{}, ListingTarget{}, err
	}
	// The attempt lists in the mode the inventory records, never in another:
	// a change of the Bucket's anonymous applies to the next new inventory.
	place.target.Anonymous = record.Anonymous
	if err := lister.checkReachable(ctx, place); err != nil {
		return InventoryRecord{}, ListingTarget{}, err
	}
	if err := lister.checkSource(ctx, place); err != nil {
		return InventoryRecord{}, ListingTarget{}, err
	}

	resume := ListingResume{ID: record.ID, StorageID: record.StorageID, Attempt: *attemptOrFirst(record.Attempt), CarriesOn: process.Checkpointed()}
	resumed, changed, err := lister.store.ResumeListing(ctx, resume)
	switch {
	case err != nil:
		return InventoryRecord{}, ListingTarget{}, err
	case !changed && resumed.Status.Active():
		return InventoryRecord{}, ListingTarget{}, StorageBeingListed(resumed)
	case !changed:
		return InventoryRecord{}, ListingTarget{}, errResumeStale
	}
	return resumed, place.target, nil
}

// listingPlace is what one listing of a storage lists, and for a
// Filesystem the record it was read from: the listing's checks read the
// place from that record, so the target and its checks are one read.
type listingPlace struct {
	target     ListingTarget
	filesystem *FilesystemRecord
}

// readPlace reads what a listing of the storage id lists, with
// createInventory's check 4: a Filesystem of another machine is
// ON_OTHER_MACHINE, and a Bucket only the server's clients read is
// INVALID_REQUEST (Placement.CheckServerRead). A Bucket is listed without credentials when it is
// recorded anonymous or anonymous asks for it.
func (lister *InventoryLister) readPlace(ctx context.Context, id extid.StorageID, anonymous bool) (listingPlace, error) {
	if id.Type == extid.Filesystem {
		return lister.filesystemPlace(ctx, id)
	}

	record, err := lister.store.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, ErrBucketNotFound) {
		return listingPlace{}, ErrStorageNotFound
	}
	if err != nil {
		return listingPlace{}, err
	}
	if err := lister.support.Placement().CheckServerRead(record); err != nil {
		return listingPlace{}, err
	}
	binding, err := lister.store.InventoryListingBinding(ctx, id)
	if err != nil {
		return listingPlace{}, err
	}
	listed, _ := binding.Bucket()
	if protocol, _ := ProtocolOf(listed.Provider); anonymous && !protocol.Anonymous {
		return listingPlace{}, NoAnonymousReads(protocol)
	}
	return listingPlace{target: ListingTarget{Bucket: &listed, Anonymous: anonymous || listed.Anonymous}}, nil
}

// filesystemPlace is the folder the Filesystem id is at on this machine
// (check 4), or the remote binding of a listable remote Filesystem, with the
// record it was read from.
func (lister *InventoryLister) filesystemPlace(ctx context.Context, id extid.StorageID) (listingPlace, error) {
	record, err := lister.store.GetFilesystemByID(ctx, id.Payload)
	if err != nil {
		return listingPlace{}, err
	}
	if record.Remote != nil {
		protocol, known := TreeProtocolNamed(record.Remote.Protocol)
		if !known || !protocol.Capabilities.List {
			return listingPlace{}, RemoteFilesystemNotListable(id, *record.Remote)
		}
		if err := lister.support.Placement().CheckServerReadRemote(id, *record.Remote); err != nil {
			return listingPlace{}, err
		}
		remote := *record.Remote
		return listingPlace{target: ListingTarget{RemoteFilesystem: &remote}}, nil
	}
	if !record.OnRecordMachine {
		return listingPlace{}, filesystemOnOtherMachine(record)
	}

	root, err := locatorDirectory(record.CurrentLocator)
	if err != nil {
		return listingPlace{}, err
	}
	return listingPlace{target: ListingTarget{Root: root}, filesystem: &record}, nil
}

// checkReachable is the reachability check of place, made as the listing
// is admitted: a Filesystem whose record expects its marker now holds it
// at the place the record was read with, the place its listing lists. The
// expectation is read again here, so a marker written since place was read
// is required, as an unmount after that write then exposes a folder
// without it; the place is never read again. A Bucket has nothing to
// check.
func (lister *InventoryLister) checkReachable(ctx context.Context, place listingPlace) error {
	if place.filesystem == nil {
		return nil
	}
	current, err := lister.store.GetFilesystemByID(ctx, place.filesystem.ID)
	if err != nil {
		return err
	}

	checked := *place.filesystem
	checked.MarkerExpected = current.MarkerExpected
	_, err = lister.support.CheckReachableRecord(ctx, checked)
	return err
}

// watchCancel asks the work carried for the inventory id to stop once requested
// reports that a cancel was asked for, as cancelInventory in another process
// writes it. It asks every poll until ctx ends.
func (lister *InventoryLister) watchCancel(ctx context.Context, id extid.Payload, requested func(ctx context.Context) bool) {
	ticker := time.NewTicker(lister.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if requested(ctx) {
			lister.stopCarried(carriedWork{inventory: id})
			return
		}
	}
}

// settledRecord reads the inventory id, settled first when no process
// carries its listing any more.
func (lister *InventoryLister) settledRecord(ctx context.Context, id extid.Payload) (InventoryRecord, error) {
	records, err := lister.ReadSettled(ctx, func() ([]InventoryRecord, error) {
		record, err := lister.store.GetInventoryRecord(ctx, id)
		return []InventoryRecord{record}, err
	})
	if err != nil {
		return InventoryRecord{}, err
	}
	return records[0], nil
}

// inventoryNotResumable refuses to resume record for reason: status,
// workspace_missing, report_conversion or committed_listing.
func inventoryNotResumable(record InventoryRecord, reason string) error {
	id := extid.NewInventoryID(record.ID).String()
	message := fmt.Sprintf("%s is %s and cannot be resumed", id, record.Status)
	switch reason {
	case "workspace_missing":
		message = fmt.Sprintf("the folder of %s is no longer there, so it cannot be resumed", id)
	case "report_conversion":
		message = fmt.Sprintf("%s is a report conversion and cannot be resumed", id)
	case "committed_listing":
		message = fmt.Sprintf("the listing of %s was committed by a client and cannot be resumed; commit it again", id)
	}
	return apierr.New(apierr.CodeInventoryNotResumable, message, map[string]any{
		"inventory_id": id,
		"status":       string(record.Status),
		"reason":       reason,
	})
}

// InventoryInProgress is INVENTORY_IN_PROGRESS: it refuses createInventory
// when the storage already has an incompatible active inventory.
func InventoryInProgress(active InventoryRecord) error {
	id := extid.NewInventoryID(active.ID).String()
	message := fmt.Sprintf("%s already has an inventory in progress (%s, %s); wait for it to finish or cancel it first", active.StorageID, id, active.Status)
	return apierr.New(apierr.CodeInventoryInProgress, message, map[string]any{
		"storage_id":   active.StorageID.String(),
		"inventory_id": id,
	})
}

// StorageBeingListed is INVENTORY_ACTIVE: it refuses a request that needs
// the storage of active, its active inventory, not being listed.
func StorageBeingListed(active InventoryRecord) error {
	id := extid.NewInventoryID(active.ID).String()
	message := fmt.Sprintf("%s is being listed by %s, which is %s; cancel it first", active.StorageID, id, active.Status)
	return apierr.New(apierr.CodeInventoryActive, message, map[string]any{
		"storage_id":   active.StorageID.String(),
		"inventory_id": id,
	})
}
