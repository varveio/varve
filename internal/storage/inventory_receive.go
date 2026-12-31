// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// CopiedListing is the copy of a listing, in a folder of the record that no
// inventory names yet. It holds the manifest alone until CopyParts.
type CopiedListing interface {
	// Read reads the listing as a ListingReader does, for the storage binding
	// names, and never as one Varve's lister made.
	Read(ctx context.Context, binding RefreshBinding, check ManifestCheck) (ImportedListing, error)

	// CopyParts copies files, which Read gave to check, in their order. The first
	// that has not its size and SHA-256 is a *ListingRefusal. A full disk, or no
	// room among the bytes the server holds, is UNAVAILABLE.
	CopyParts(ctx context.Context, files []ListedFile) error

	// Keep moves the files to the folder of the inventory id (InventoryFolder),
	// and Discard then removes nothing. They stay there when the process stops,
	// but perhaps not after a loss of power. It fails as CopyParts does.
	Keep(ctx context.Context, id extid.Payload) error

	// Discard removes the copy, unless Keep moved it. It can be called more
	// than once.
	Discard() error
}

// ListingInbox stages what clients send: listings copied from a drop-off.
type ListingInbox interface {
	// Copy copies the manifest of the listing at drop, which the caller holds
	// until the parts are copied too. It fails as ListingReader and CopyParts do.
	Copy(ctx context.Context, id extid.StorageID, drop DropOff) (CopiedListing, error)

	// Sweep removes what commits to the storage id that stopped over
	// swathlist.AbandonedStagingAge ago left: copies that were never whole, and the
	// files of each inventory that given reports as given up. So a wrong true from
	// it loses files.
	Sweep(ctx context.Context, id extid.StorageID, given GivenUp) error

	// SweepAll is Sweep of every storage that has a folder of inventories and that
	// known reports.
	SweepAll(ctx context.Context, known func(context.Context, extid.StorageID) (bool, error), given GivenUp) error

	CommitHolds
}

// GivenUp reports whether the record says that the files of the inventory, in the
// folder of the storage, are not needed any more.
type GivenUp func(ctx context.Context, id extid.StorageID, inventory extid.Payload) (bool, error)

// InventoryReceiveStore is the record a received listing is written to.
type InventoryReceiveStore interface {
	InventoryImportStore

	// GetBucketByID is the Bucket with the ID, or ErrBucketNotFound.
	GetBucketByID(ctx context.Context, id extid.Payload) (BucketRecord, error)

	// GetInventoryRecord reads the inventory id, ErrInventoryNotFound when the
	// record has none.
	GetInventoryRecord(ctx context.Context, id extid.Payload) (InventoryRecord, error)

	// FindExternalInventory is the inventory of the storage recorded from
	// location with the manifest manifestSHA256, and whether there is one.
	// It first refuses a digest that CheckManifestSHA256 refuses.
	FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (InventoryRecord, bool, error)

	// FindCommittedInventory is the inventory that commitKey recorded in the
	// storage, as it is now, and whether there is one: a commit on its way, or one
	// that completed.
	FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (InventoryRecord, bool, error)

	// InsertCommit records row running, alone in one transaction. When the storage
	// has an inventory of row's CommitKey, of its Location and ManifestSHA256, or
	// an active one, it writes nothing and returns that one with false. A row of
	// OriginClient is refused (CheckClientRead) unless a client reads the storage,
	// as the transaction finds it. It first refuses a row that PendingCommit.Check
	// refuses.
	//
	// An error may mean that the row was committed, or still will be. Only a
	// refusal says that nothing was written: ErrStorageNotFound, an apierr.Error of
	// any code but INTERNAL and UNAVAILABLE, an error marked NothingWritten (such as
	// a retryable UNAVAILABLE returned before any commit could begin), or the error
	// of ctx with no apierr.Error. The last is the answer to a ctx that has ended
	// before the call. A store that cannot tell what a write that ctx ended did
	// returns INTERNAL or UNAVAILABLE without NothingWritten.
	InsertCommit(ctx context.Context, row PendingCommit) (InventoryRecord, bool, error)

	CommitSettler
}

// CommitSettler is the record that the end of a commit is written to.
type CommitSettler interface {
	// SettleCommit writes how the commit of an active inventory that is not
	// managed ended, in one transaction with its use or the refusal of it; false
	// when the inventory was not active, or a cancel was asked for that the
	// settlement did not see (CancelSeen), and nothing was written. It first
	// refuses, writing nothing, what CommitSettlement.Check refuses.
	//
	// Only a completed inventory keeps its commit key. One of OriginClient is not
	// put in use when no client reads the storage any more, and its use_error is
	// then use_not_finished. One of the whole storage that is put in use applies
	// the storage's retention to those of its origin, and the Filesystem that holds
	// home loses the registration of each folder deleted. Then, unless the
	// retention is RetentionAll or KeptUnused is 0, the storage's received
	// inventories not in use are deleted, but the newest KeptUnused completed ones
	// of each origin and, apart from them, the newest KeptUnused commits that ended
	// otherwise, kept in place or not. The files returned are the deleted
	// inventories', for the caller to remove after the commit: one kept in place
	// has none.
	//
	// An error leaves open what InsertCommit's does.
	SettleCommit(ctx context.Context, settlement CommitSettlement, home string) (bool, []ListingFiles, error)
}

// InventoryReceiver receives listings that clients send to record as
// inventories (Commit).
type InventoryReceiver struct {
	importer *InventoryImporter
	store    InventoryReceiveStore
	inbox    ListingInbox
	remove   ListingFilesRemover
	// lister carries the commits of this process and settles those of others.
	lister *InventoryLister

	// beginning lets one commit of a storage at a time go from the look for what it
	// repeats to its record, so that of the same commits sent at once each finds
	// the first.
	beginning storageTurns

	// unknown are the storages and inventories that SweepLeft last left as the
	// record does not have them.
	unknownMu sync.Mutex
	unknown   []string

	home       string
	recordHome string
}

// NewInventoryReceiver returns the receiver over importer, store and inbox,
// which removes what retention deletes with remove. lister, its process's,
// carries the commits beside its listings, so that its Close stops both. home is
// the absolute folder whose inventories folder keeps the listings, as the store
// reads it. recordHome is that home as it was given, by which the record finds
// the Filesystem that holds it.
func NewInventoryReceiver(importer *InventoryImporter, store InventoryReceiveStore, inbox ListingInbox, remove ListingFilesRemover, lister *InventoryLister, home, recordHome string) *InventoryReceiver {
	return &InventoryReceiver{importer: importer, store: store, inbox: inbox, remove: remove, lister: lister, home: home, recordHome: recordHome}
}

// keptUnusedReceived is the most completed received inventories not in use that
// a storage whose retention is not RetentionAll keeps of each origin after a
// commit. It keeps unused listings from filling the record's disk. As many
// commits that did not complete, which hold no files, are kept beside them, so
// that a failed commit never costs a listing.
const keptUnusedReceived = 8

// Received is what a call of Commit did. Created says whether the call recorded
// Inventory.
type Received struct {
	Inventory InventoryRecord
	Created   bool
}

// inventoriesOf are the inventories whose files dropped are.
func inventoriesOf(dropped []ListingFiles) []extid.Payload {
	ids := make([]extid.Payload, len(dropped))
	for index, files := range dropped {
		ids[index] = files.InventoryID
	}
	return ids
}

// SweepLeft removes what the commits that stopped left, in every storage of the
// record (ListingInbox.SweepAll). A server runs it as it starts and while it
// serves. Files of a storage or an inventory that the record does not have stay,
// as the record can be a new or an older one beside files that another names.
// They are logged when they are not those that the call before found.
func (receiver *InventoryReceiver) SweepLeft(ctx context.Context) error {
	var storages, inventories []string
	err := receiver.inbox.SweepAll(ctx, func(ctx context.Context, id extid.StorageID) (bool, error) {
		_, err := receiver.store.InventoryAttachmentBinding(ctx, id)
		switch {
		case errors.Is(err, ErrStorageNotFound):
			storages = append(storages, id.String())
			return false, nil
		case err != nil && !IsProviderNotListable(err):
			return false, err
		}
		return true, nil
	}, func(ctx context.Context, id extid.StorageID, inventory extid.Payload) (bool, error) {
		given, known, err := receiver.givenUp(ctx, id, inventory)
		if err == nil && !known {
			inventories = append(inventories, extid.NewInventoryID(inventory).String())
		}
		return given, err
	})

	receiver.unknownMu.Lock()
	defer receiver.unknownMu.Unlock()
	unknown := slices.Concat(storages, inventories)
	if logger := receiver.lister.logger; logger != nil && len(unknown) > 0 && !slices.Equal(unknown, receiver.unknown) {
		logger.WarnContext(ctx, "files of inventories that this record does not have are left as they are",
			"storage_count", len(storages), "inventory_count", len(inventories), "first", unknown[0])
	}
	receiver.unknown = unknown
	return err
}

// givenUp reports whether the files of the inventory are those of a commit to the
// storage id that ended without completing it, and whether the record has the
// inventory. The files of the server's own listings stay when those fail.
func (receiver *InventoryReceiver) givenUp(ctx context.Context, id extid.StorageID, inventory extid.Payload) (given, known bool, err error) {
	record, err := receiver.store.GetInventoryRecord(ctx, inventory)
	if errors.Is(err, ErrInventoryNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return record.StorageID == id && record.Origin != OriginServer && record.Status != InventoryCompleted && !record.Status.Active(), true, nil
}

func (receiver *InventoryReceiver) removeListings(ctx context.Context, dropped []ListingFiles) error {
	if len(dropped) == 0 {
		return nil
	}
	return receiver.remove.RemoveListings(context.WithoutCancel(ctx), dropped)
}

// takes is CheckListingOrigin of the storage id that binding names.
func (receiver *InventoryReceiver) takes(ctx context.Context, id extid.StorageID, binding RefreshBinding, origin InventoryOrigin) error {
	if binding.Kind() == RefreshBindingFilesystem {
		return CheckListingOrigin(id, origin, FilesystemRecord{OnRecordMachine: binding.OnThisMachine()}, BucketRecord{})
	}
	if remote, ok := binding.RemoteFilesystem(); ok {
		return CheckListingOrigin(id, origin, FilesystemRecord{Remote: &remote}, BucketRecord{})
	}
	bucket, err := receiver.store.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, ErrBucketNotFound) {
		return MapStorageNotFound(id, ErrStorageNotFound)
	}
	if err != nil {
		return err
	}
	return CheckListingOrigin(id, origin, FilesystemRecord{}, bucket)
}

// CheckListingOrigin refuses the storage id when it takes no listing of origin
// from a client (api/v1/spec/api/reserveDropOff.md#who-may-send-a-listing).
// filesystem or bucket is the storage's record, by its kind.
func CheckListingOrigin(id extid.StorageID, origin InventoryOrigin, filesystem FilesystemRecord, bucket BucketRecord) error {
	switch {
	case origin == OriginClient:
		return CheckClientRead(id, filesystem, bucket)
	case id.Type == extid.Bucket:
		return bucket.CheckListable(id, false)
	}
	return nil
}

// ErrNothingWritten marks a write failure that happened before any commit could
// take effect, such as timing out while waiting for a database connection or
// rolling back before COMMIT. Wrap a retryable UNAVAILABLE or INTERNAL error
// with NothingWritten so callers can clean up at once.
var ErrNothingWritten = errors.New("storage: write failed before anything was written")

// NothingWritten returns an error matching ErrNothingWritten while preserving
// err's message, *apierr.Error, and error chain. Returns nil when err is nil.
func NothingWritten(err error) error {
	if err == nil {
		return nil
	}
	return nothingWritten{err: err}
}

type nothingWritten struct {
	err error
}

func (w nothingWritten) Error() string { return w.err.Error() }

func (w nothingWritten) Unwrap() []error { return []error{w.err, ErrNothingWritten} }

type (
	singleUnwrap interface{ Unwrap() error }
	multiUnwrap  interface{ Unwrap() []error }
)

// allNothingWritten reports whether every error branch in err is wrapped by
// NothingWritten. A marked sibling in a joined or multi-%w error never clears
// an unmarked branch whose write outcome remains uncertain.
func allNothingWritten(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := err.(nothingWritten); ok {
		return true
	}
	switch wrapped := err.(type) {
	case singleUnwrap:
		return allNothingWritten(wrapped.Unwrap())
	case multiUnwrap:
		seen := false
		for _, sub := range wrapped.Unwrap() {
			if sub == nil {
				continue
			}
			seen = true
			if !allNothingWritten(sub) {
				return false
			}
		}
		return seen
	default:
		return false
	}
}

// writeUncertain reports whether err, a failed write of the store's, leaves
// open whether it was written. That is INTERNAL, UNAVAILABLE, or an error with
// no code that is none of refusals, unless every branch of err is marked
// NothingWritten. The first code in err's chain decides, before refusals: of
// the two, uncertainty is the one that undoes nothing. What the server answers
// is domainError's to decide, in package server.
func writeUncertain(err error, refusals ...error) bool {
	if allNothingWritten(err) {
		return false
	}
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return !slices.ContainsFunc(refusals, func(refusal error) bool { return errors.Is(err, refusal) })
	}
	switch failure.Code() {
	case apierr.CodeInternal, apierr.CodeUnavailable:
		return true
	}
	return false
}

// rowUncertain is writeUncertain of InsertCommit.
func rowUncertain(err error) bool {
	return writeUncertain(err, ErrStorageNotFound, context.Canceled, context.DeadlineExceeded)
}

// storageTurns gives one caller at a time the turn of a storage.
type storageTurns struct {
	mu    sync.Mutex
	taken map[extid.StorageID]chan struct{}
}

// take waits for the turn of the storage id, which the caller gives back once.
func (turns *storageTurns) take(ctx context.Context, id extid.StorageID) (giveBack func(), err error) {
	for {
		turns.mu.Lock()
		before, busy := turns.taken[id]
		if !busy {
			mine := make(chan struct{})
			if turns.taken == nil {
				turns.taken = map[extid.StorageID]chan struct{}{}
			}
			turns.taken[id] = mine
			turns.mu.Unlock()
			return func() {
				turns.mu.Lock()
				defer turns.mu.Unlock()
				delete(turns.taken, id)
				close(mine)
			}, nil
		}
		turns.mu.Unlock()
		select {
		case <-before:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
