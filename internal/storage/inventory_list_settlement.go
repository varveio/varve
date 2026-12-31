// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// ListingFolderPlan is Varve's own folders that settling an inventory
// registers, for the place of the home and the storage listed, both read
// in the settling transaction, so that a rename committed meanwhile is
// never written back.
type ListingFolderPlan func(place OwnFolderPlace, listed ListedStorage) []OwnFolderRow

// ListedStorage is the storage an inventory lists, as its folder's tags
// name it: Filesystem for a Filesystem and Bucket for a Bucket, the other
// nil.
type ListedStorage struct {
	Filesystem *FilesystemRecord
	Bucket     *BucketRecord
}

// SettledBy is who settles an inventory, which bounds what the settlement
// changes (createInventory, What a read settles): a write, the listing's
// own process included, puts a completed listing of the whole storage in
// use and applies retention; getInventory (show) puts it in use alone;
// listInventories (list) does neither and records why (use_error).
type SettledBy int

// Who settles an inventory.
const (
	SettledByWrite SettledBy = iota
	SettledByShow
	SettledByList
)

// SettleStopped settles, as SettledByList, every active inventory
// of the storage id, of every storage when id is nil, whose listing no
// process carries any more, by createInventory's four rules. An inventory
// read for id that belongs to another storage, one that took id's key when
// id was removed meanwhile, is left alone.
func (lister *InventoryLister) SettleStopped(ctx context.Context, id *extid.StorageID) error {
	var records []InventoryRecord
	var err error
	if id == nil {
		records, err = lister.store.ActiveInventories(ctx)
	} else {
		var record InventoryRecord
		var found bool
		record, found, err = lister.store.ActiveInventory(ctx, *id)
		if found && record.StorageID == *id {
			records = []InventoryRecord{record}
		}
	}
	if err != nil {
		return err
	}

	_, err = lister.settleStoppedAmong(ctx, records, SettledByList)
	return err
}

// ReadSettled is ReadSettledBy for a write.
func (lister *InventoryLister) ReadSettled(ctx context.Context, read func() ([]InventoryRecord, error)) ([]InventoryRecord, error) {
	return lister.ReadSettledBy(ctx, SettledByWrite, read)
}

// ReadSettledBy reads records with read and answers them once no active
// inventory among them is one that no process carries: each that
// is, a process recorded after SettleStopped's sweep and died with since,
// is settled and the records are read again. A read that still meets one
// after settledReads reads is UNAVAILABLE, and the caller may ask again.
func (lister *InventoryLister) ReadSettledBy(ctx context.Context, by SettledBy, read func() ([]InventoryRecord, error)) ([]InventoryRecord, error) {
	for range settledReads {
		records, err := read()
		if err != nil {
			return nil, err
		}
		settled, err := lister.settleStoppedAmong(ctx, records, by)
		if err != nil || !settled {
			return records, err
		}
	}
	return nil, apierr.New(apierr.CodeUnavailable, "inventories whose listing has ended keep being recorded; ask again", nil)
}

// settledReads bounds ReadSettled's reads.
const settledReads = 4

// settleStoppedAmong settles each active inventory of records
// whose listing no process carries, and reports whether it settled any.
func (lister *InventoryLister) settleStoppedAmong(ctx context.Context, records []InventoryRecord, by SettledBy) (bool, error) {
	settled := false
	for _, record := range records {
		if !record.Status.Active() {
			continue
		}
		done, err := lister.settleUncarried(ctx, record, by)
		if err != nil {
			return settled, err
		}
		settled = settled || done
	}
	return settled, nil
}

// settleUncarried settles record, an active inventory, when no
// process carries its listing, and reports whether it did. It reads the
// lock and the evidence through the same files Inspect opened. Files that
// cannot be read, a folder missing or replaced among them, are settled
// failed (settleUnreadable), so that they never keep the storage being
// listed, even when the listing goes on in the folder it was held in.
func (lister *InventoryLister) settleUncarried(ctx context.Context, record InventoryRecord, by SettledBy) (bool, error) {
	if lister.carries(carriedWork{inventory: record.ID}) {
		return false, nil
	}
	if record.Ownership != InventoryManaged {
		return lister.settleUncarriedCommit(ctx, record, by)
	}
	inspection, err := lister.runner.Inspect(ctx, record.StorageID, record.ID)
	var unreadable *fs.PathError
	switch {
	case errors.As(err, &unreadable):
		return true, lister.settleUnreadable(ctx, record, err, by)
	case err != nil:
		return false, err
	}
	defer inspection.Close()

	carried, err := inspection.Carried()
	if err != nil {
		return true, lister.settleUnreadable(ctx, record, err, by)
	}
	if carried {
		return false, nil
	}
	return true, lister.settleAttempt(ctx, record, inspection, false, by)
}

// settleUnreadable settles record, an active managed inventory whose files
// cannot be read, failed with the reason unknown, or canceled when a
// cancel was asked for: no reader can tell whether a process carries its
// listing, or how the listing ended. The cause is logged (LoggingTo).
func (lister *InventoryLister) settleUnreadable(ctx context.Context, record InventoryRecord, cause error, by SettledBy) error {
	if lister.logger != nil {
		lister.logger.ErrorContext(ctx, "the files of an active inventory cannot be read", "inventory_id", extid.NewInventoryID(record.ID).String(), "error", cause.Error())
	}
	return lister.settleAttempt(ctx, record, unreadableFiles{}, false, by)
}

// unreadableFiles is the evidence of an inventory whose files cannot be
// read: a lister that reported its listing failed, and no listing.
type unreadableFiles struct{}

func (unreadableFiles) Outcome(int64) *ListingOutcome {
	return &ListingOutcome{Failed: true, Reason: "unknown"}
}

func (unreadableFiles) ReachedEnd() bool {
	return false
}

func (unreadableFiles) ReadListing(context.Context, RefreshBinding, func()) (ImportedListing, error) {
	return ImportedListing{}, ErrNotAListing
}

// settleAttempt writes how the attempt of record ended, from what its
// evidence holds; notStarted when its lister could not be started. The
// record is read again before the status is decided, and once more when a
// cancel was asked for between that read and the write, so a cancel is
// never lost to a settlement that did not see it.
func (lister *InventoryLister) settleAttempt(ctx context.Context, record InventoryRecord, evidence ListingEvidence, notStarted bool, by SettledBy) error {
	attempt := *attemptOrFirst(record.Attempt)
	listing, err := lister.readListing(ctx, record, evidence)
	if err != nil {
		return err
	}
	stop := listingStop{
		notStarted: notStarted,
		listing:    listing,
		reachedEnd: evidence.ReachedEnd(),
		outcome:    evidence.Outcome(attempt),
	}

	var use *listingUsePrepared
	for range 2 {
		state, err := lister.store.ListingAttemptState(ctx, record.ID, attempt)
		if errors.Is(err, ErrInventoryNotFound) || (err == nil && !state.Status.Active()) {
			return nil
		}
		if err != nil {
			return err
		}
		if state.CancelRequested && record.CancelRequestedAt == nil {
			requested := Instant(lister.now())
			record.CancelRequestedAt = &requested
		}

		now := Instant(lister.now())
		settlement := ListingSettlement{ID: record.ID, StorageID: record.StorageID, Attempt: attempt, CancelSeen: state.CancelRequested, FinishedAt: now, By: by}
		settlement.Status, settlement.Result, settlement.ListingError = listingEnd(record, stop, now)
		if settlement.Status == InventoryInterrupted {
			settlement.InterruptionReason = stop.interruptionReason()
		}
		if result := settlement.Result; result != nil {
			if !result.FromReport() {
				result.ListingStartedAt = earliest(result.ListingStartedAt, state.RetainedStart)
			}
			if stop.listing != nil {
				settlement.StorageMatch = stop.listing.StorageMatch
			}
		}
		if use == nil {
			if use, err = lister.prepareUse(ctx, record, settlement); err != nil {
				return err
			}
		}
		settlement.Use, settlement.UseRefusal = use.use, use.refusal

		var settled bool
		var folders SettledFolders
		lister.deletions.settle(record.ID, func() []extid.Payload {
			settled, folders, err = lister.store.SettleListing(ctx, settlement, lister.home.Directory, lister.folderPlan(ctx, settlement))
			if err != nil || !settled {
				return nil
			}
			return inventoriesOf(folders.Dropped)
		})
		if err != nil {
			return err
		}
		if settled {
			lister.removeDropped(ctx, record.ID, folders.Dropped)
			lister.observeRegistered(ctx, record.ID, folders)
			return nil
		}
	}
	return nil
}

// observeRegistered takes the first observation registerPath describes
// (ObserveFirst) of each folder that settling the inventory settled
// registered, claiming the registration by its key. It runs after the
// settlement has committed and what its retention deleted has been
// removed, so that no live read counts those files. A first observation
// that fails leaves the path registered and unobserved, as registerPath
// does, and is logged (LoggingTo). A lister that puts no listing in use
// (PuttingInUse) has no refresher, and observes nothing.
func (lister *InventoryLister) observeRegistered(ctx context.Context, settled extid.Payload, folders SettledFolders) {
	refresher := lister.use.refresher
	if refresher == nil {
		return
	}

	for _, registered := range folders.Registered {
		_, err := refresher.ObserveFirst(ctx, folders.Holder, registered.Path, registered.Key, true)
		if err != nil && lister.logger != nil {
			lister.logger.ErrorContext(ctx, "first observation of a folder registered at settlement failed", "inventory_id", extid.NewInventoryID(settled).String(), "path", registered.Path, "error", err.Error())
		}
	}
}

// removeDropped removes, after the settlement of the inventory settled has
// committed, what the lister wrote for each inventory its retention
// deleted, with the remover that deleteInventory uses. A removal that
// fails leaves the settlement as committed: why is logged (LoggingTo), and
// what is left is for a person to remove. The removal is not canceled
// with ctx.
func (lister *InventoryLister) removeDropped(ctx context.Context, settled extid.Payload, dropped []ListingFiles) {
	remove := lister.listingFiles
	if len(dropped) == 0 || remove == nil {
		return
	}

	if err := remove.RemoveListings(context.WithoutCancel(ctx), dropped); err != nil && lister.logger != nil {
		lister.logger.ErrorContext(ctx, "listing files not all removed after retention", "inventory_id", extid.NewInventoryID(settled).String(), "error", err.Error())
	}
}

// listingUsePrepared is a settlement's use as prepareUse read it: the
// use, or its refusal, or neither.
type listingUsePrepared struct {
	use     *InventoryUse
	refusal *InventoryError
}

// prepareUse reads, from the listing that settlement completes, what the
// settling transaction puts in use, as updateStorage reads an inventory to
// put it in use; a refusal is kept, for that transaction to record as its
// use_error. A listing of one prefix, every other ending, and a lister that
// puts none in use prepare neither; a settlement by listInventories
// prepares the refusal UseRefusedSettledByList.
func (lister *InventoryLister) prepareUse(ctx context.Context, record InventoryRecord, settlement ListingSettlement) (*listingUsePrepared, error) {
	refresher := lister.use.refresher
	if settlement.Status != InventoryCompleted || record.ScopePrefix != nil || refresher == nil {
		return &listingUsePrepared{}, nil
	}
	if settlement.By == SettledByList {
		refusal := InventoryError{Code: string(codeInventoryNotUsable), Details: map[string]any{"reason": UseRefusedSettledByList}}
		return &listingUsePrepared{refusal: &refusal}, nil
	}

	completed := record
	completed.Status = InventoryCompleted
	completed.Result = settlement.Result
	location := InventoryFolder(lister.use.home, record.StorageID, record.ID)
	use, err := refresher.PrepareAutomaticUse(ctx, UsableInventory{Record: completed}, location)
	if refusal, refused := UseRefusal(err); refused {
		return &listingUsePrepared{refusal: &refusal}, nil
	}
	if err != nil {
		return nil, err
	}
	return &listingUsePrepared{use: &use}, nil
}

// earliest is the earlier of two times, either of which may be nil.
func earliest(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		return b
	}
	return a
}

// readListing is the listing the inventory's folder holds, nil when it
// holds none that can be read whole or its storage cannot be bound here:
// it is gone, a Filesystem now on another machine, or a Bucket of a
// provider this binary does not know. A read of the folder asks the
// storage nothing, so a Bucket with a setting this binary does not know
// is bound as its inventory reads are. Any other failure, an error of the
// record or a cancellation, is returned, so that the settlement is left
// to the next reader rather than decided without a listing that may be
// whole.
func (lister *InventoryLister) readListing(ctx context.Context, record InventoryRecord, evidence ListingEvidence) (*ImportedListing, error) {
	binding, err := lister.store.InventoryAttachmentBinding(ctx, record.StorageID)
	if errors.Is(err, ErrStorageNotFound) || IsProviderNotListable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, filesystem := binding.FilesystemLocator(); filesystem && !binding.OnThisMachine() {
		return nil, nil
	}

	listing, err := lister.readListingEvidence(ctx, record, evidence, binding)
	if errors.Is(err, ErrNotAListing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &listing, nil
}

// readListingEvidence marks the carried attempt as importing once it
// opens its published listing. The worker clears the marker after settlement.
func (lister *InventoryLister) readListingEvidence(ctx context.Context, record InventoryRecord, evidence ListingEvidence, binding RefreshBinding) (ImportedListing, error) {
	return evidence.ReadListing(ctx, binding, func() {
		lister.setImportingAttempt(record.ID, *attemptOrFirst(record.Attempt))
	})
}

// listingStop is what an attempt that stopped left: whether its lister
// could not be started; the listing its folder holds, nil when none can
// be read whole; whether that listing says it reached the end of its
// scope; and the lister's report, nil when it wrote none.
type listingStop struct {
	notStarted bool
	listing    *ImportedListing
	reachedEnd bool
	outcome    *ListingOutcome
}

func (stop listingStop) interruptionReason() InterruptionReason {
	if stop.outcome == nil {
		return InterruptionProcessLost
	}
	switch reason := InterruptionReason(stop.outcome.Reason); reason {
	case InterruptionStopped, InterruptionFolderInUse, InterruptionNetwork, InterruptionTimeout, InterruptionDisk, InterruptionConfiguration:
		return reason
	}
	return InterruptionUnknown
}

// listingEnd is the first of createInventory's four rules that holds for
// an attempt that stopped: a listing of the whole storage that reached its
// end completes it, even when a cancel was asked for; a cancel cancels it;
// a lister that could not be started, or that reported that no other
// attempt can carry it on, fails it; a lister that was stopped, or a
// process that ended with no report, interrupts it; a listing that ran to
// its end without covering the storage fails it, as incomplete; anything
// else interrupts it.
func listingEnd(record InventoryRecord, stop listingStop, now time.Time) (InventoryStatus, *InventoryResult, *InventoryError) {
	listing, outcome := stop.listing, stop.outcome
	switch {
	case listing != nil && stop.reachedEnd && listingValidForRecord(record, *listing, now):
		return InventoryCompleted, listingResult(*listing), nil
	case record.CancelRequestedAt != nil:
		return InventoryCanceled, nil, nil
	case stop.notStarted:
		return InventoryFailed, nil, &InventoryError{Code: listingFailed, Details: map[string]any{"reason": "unknown"}}
	case outcome != nil && outcome.Failed:
		return InventoryFailed, nil, listingFailure(*outcome)
	case outcome == nil || outcome.Interrupted:
		return InventoryInterrupted, nil, nil
	case listing != nil:
		return InventoryFailed, nil, &InventoryError{Code: listingFailed, Details: map[string]any{"reason": "incomplete"}}
	}
	return InventoryInterrupted, nil, nil
}

// listingValidForRecord checks that a completed managed listing or report
// conversion covers the whole target storage, carries valid provenance
// matching record (store report with matching format vs direct listing), and
// for report conversions does not carry timestamps beyond futureAllowance.
func listingValidForRecord(record InventoryRecord, listing ImportedListing, now time.Time) bool {
	if listing.Versions || !listing.OfStorage || !listing.Whole || listing.ListingFinishedAt == nil {
		return false
	}
	provenance, ok := listing.resolveProvenance()
	if !ok {
		return false
	}
	if record.ReportFormat != "" {
		if provenance.Kind != ProvenanceStoreReport || provenance.TimeBasis != TimeBasisReport || provenance.ReportFormat != record.ReportFormat {
			return false
		}
		latest := Instant(now).Add(futureAllowance)
		if listing.ListingFinishedAt.After(latest) {
			return false
		}
		if listing.ListingStartedAt != nil && listing.ListingStartedAt.After(latest) {
			return false
		}
		if listing.PublishedAt != nil && listing.PublishedAt.After(latest) {
			return false
		}
		return true
	}
	return provenance.Kind == ProvenanceListing
}

// listingFailure is LISTING_FAILED for a failed outcome: its reason, for
// host_not_found its host, and for configuration the setting to blame.
func listingFailure(outcome ListingOutcome) *InventoryError {
	details := map[string]any{"reason": outcome.Reason}
	if outcome.Host != "" {
		details["host"] = outcome.Host
	}

	if outcome.Region != "" {
		details["region"] = outcome.Region
	}

	if outcome.Setting != "" {
		details["setting"] = outcome.Setting
	}

	return &InventoryError{Code: listingFailed, Details: details}
}

// listingResult is a completed listing's result, its times Instants: full
// only when it left nothing out.
func listingResult(listing ImportedListing) *InventoryResult {
	coverage := InventoryCoverageTruncated
	if listing.Full {
		coverage = InventoryCoverageFull
	}
	fileCount := listing.FileCount

	var reportFormat string
	if provenance, ok := listing.resolveProvenance(); ok && provenance.Kind == ProvenanceStoreReport {
		reportFormat = provenance.ReportFormat
	}
	started := InstantPtr(listing.ListingStartedAt)
	finished := Instant(*listing.ListingFinishedAt)
	if reportFormat != "" {
		started = &finished
	}

	return &InventoryResult{
		Coverage:              coverage,
		UnreadEntriesOnly:     listing.UnreadEntriesOnly,
		FileCount:             &fileCount,
		SizeBytes:             listing.SizeBytes,
		AllocatedBytes:        listing.AllocatedBytes,
		LeftOut:               listing.LeftOut,
		ListingStartedAt:      started,
		ListingFinishedAt:     finished,
		ReportFormat:          reportFormat,
		HierarchicalNamespace: listing.HierarchicalNamespace,
		ManifestSHA256:        listing.ManifestSHA256,
		VolumeID:              listing.VolumeID,
	}
}

// The keys of an inventory's folder (updateStorage, Varve's folders for
// inventories).
const (
	inUseTag           = "varve.in_use"
	inventoryStatusTag = "varve.inventory_status"
)

// folderPlan is Varve's own folders that settling the inventory registers
// in the Filesystem that holds the home: the home's rows, the storage's
// own folder, and the inventory's folder with its status, not in use,
// written over a registered row only when that row is Varve's for this
// inventory, so a person's row there is left as they wrote it; the
// settlement's use, written after these rows, moves varve.in_use. No
// row is planned for a home that cannot hold them or a folder that is not
// there.
func (lister *InventoryLister) folderPlan(ctx context.Context, settlement ListingSettlement) ListingFolderPlan {
	return func(place OwnFolderPlace, listed ListedStorage) []OwnFolderRow {
		if !lister.homeValid {
			return nil
		}
		folder := func(relative string) bool { return lister.home.Folder(ctx, relative) }
		storageFolder := path.Join(inventoriesFolder, settlement.StorageID.String())
		inventoryFolder := path.Join(storageFolder, extid.NewInventoryID(settlement.ID).String())
		registered := path.Join(place.Home, inventoryFolder)
		if !folder("") || !folder(inventoryFolder) || !storagepath.Valid(place.Filesystem, registered) {
			return nil
		}

		named := extid.NewInventoryID(settlement.ID).String()
		rows := fixedRows(folder, place)
		rows = append(rows, OwnFolderRow{Path: path.Join(place.Home, storageFolder), Tags: listedStorageTags(settlement.StorageID, listed)})
		return append(rows, OwnFolderRow{
			Path: registered,
			Tags: map[string]string{
				inUseTag:           "false",
				inventoryStatusTag: string(settlement.Status),
			},
			Attributes:      map[string]AttributeValue{inventoryIDAttribute: named},
			OnlyIfInventory: []string{named},
		})
	}
}

// listedStorageTags are the tags of a storage's own folder, as
// storageFolderRow writes them, from the storage as the settling
// transaction read it.
func listedStorageTags(id extid.StorageID, listed ListedStorage) map[string]string {
	tags := map[string]string{storageIDTag: id.String()}
	switch {
	case listed.Bucket != nil:
		tags[storageSlugTag] = listed.Bucket.Slug
		tags[storageKindTag] = "bucket"
		tags[storageProtocolTag] = ProviderName(listed.Bucket.Provider)
	case listed.Filesystem != nil:
		if listed.Filesystem.Slug != nil {
			tags[storageSlugTag] = *listed.Filesystem.Slug
		}
		tags[storageKindTag] = "filesystem"
		if listed.Filesystem.Machine.Name != "" {
			tags[machineSlugTag] = listed.Filesystem.Machine.Name
		}
	}
	return tags
}
