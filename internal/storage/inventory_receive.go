// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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
	// swathlist.AbandonedStagingAge ago left. The files of an inventory that
	// recorded reports stay, so a wrong false from it loses files.
	Sweep(ctx context.Context, id extid.StorageID, recorded func(context.Context, extid.Payload) (bool, error)) error
}

// InventoryReceiveStore is the record a received listing is written to.
type InventoryReceiveStore interface {
	InventoryImportStore

	// GetFilesystemByID is the Filesystem with the ID, or ErrFilesystemNotFound.
	GetFilesystemByID(ctx context.Context, id extid.Payload) (FilesystemRecord, error)

	// GetBucketByID is the Bucket with the ID, or ErrBucketNotFound.
	GetBucketByID(ctx context.Context, id extid.Payload) (BucketRecord, error)

	// FindCommittedInventory is the inventory that commitKey recorded in the
	// storage, as it is now, and whether there is one.
	FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (InventoryRecord, bool, error)

	// InsertReceivedInventory records row, whose Location is empty, alone in one
	// transaction. When the storage has an inventory of row's CommitKey already,
	// it writes nothing and returns that one with false. row's own files are then
	// no inventory's. A row of OriginClient is refused (CheckClientRead) unless a
	// client reads the storage, as the transaction finds it.
	//
	// An error may mean that the row was committed, or still will be, so removing
	// row's files after one is unsafe. Only a refusal says that nothing was
	// written: ErrStorageNotFound, an apierr.Error of any code but INTERNAL and
	// UNAVAILABLE, an error marked NothingWritten (such as a retryable
	// UNAVAILABLE returned before any commit could begin), or the error of ctx
	// with no apierr.Error. The last is the answer to a ctx that has ended before
	// the call. A store that cannot tell what a write that ctx ended did returns
	// INTERNAL or UNAVAILABLE without NothingWritten.
	//
	// After any other error, a row not visible within
	// swathlist.AbandonedStagingAge of the files being kept never will be. A store
	// keeps this by docs/internals/inventories.md#recording-a-received-listing.
	InsertReceivedInventory(ctx context.Context, row ExternalInventory) (InventoryRecord, bool, error)

	// PutReceivedInventoryInUse is PutInventoryInUse of a received inventory. One
	// of OriginClient is refused when no client reads the storage. One of the
	// whole storage applies, in the same transaction, the storage's retention to
	// those of its origin. The Filesystem that holds home loses the registration
	// of each folder deleted. The files returned are the deleted inventories', for
	// the caller to remove after the commit.
	PutReceivedInventoryInUse(ctx context.Context, use InventoryUse, now time.Time, home string) (InventoryUseResult, []ListingFiles, error)

	// DeleteSurplusReceivedInventories deletes the storage's received inventories
	// not in use, but the newest kept of each origin. It returns their files, for
	// the caller to remove after the commit.
	DeleteSurplusReceivedInventories(ctx context.Context, id extid.StorageID, kept int) ([]ListingFiles, error)
}

// InventoryReceiver receives listings that clients send to record as
// inventories (Commit).
type InventoryReceiver struct {
	importer *InventoryImporter
	store    InventoryReceiveStore
	inbox    ListingInbox
	remove   ListingFilesRemover
	// deletions are what the commits of this process deleted.
	deletions *InventoryDeletions

	home       string
	recordHome string
}

// NewInventoryReceiver returns the receiver over importer, store and inbox,
// which removes what retention deletes with remove and remembers it in
// deletions, its process's lister's. home is the absolute folder
// whose inventories folder keeps the listings, as the store reads it.
// recordHome is that home as it was given, by which the record finds the
// Filesystem that holds it.
func NewInventoryReceiver(importer *InventoryImporter, store InventoryReceiveStore, inbox ListingInbox, remove ListingFilesRemover, deletions *InventoryDeletions, home, recordHome string) *InventoryReceiver {
	return &InventoryReceiver{importer: importer, store: store, inbox: inbox, remove: remove, deletions: deletions, home: home, recordHome: recordHome}
}

// keptUnusedReceived is the most received inventories not in use that a storage
// whose retention is not RetentionAll keeps of each origin after a commit that
// records one. It keeps unused listings from filling the record's disk. A write
// made after its commit ended can leave one more until the next commit.
const keptUnusedReceived = 8

// Received is what a call of Commit did. Created says whether the call recorded
// Inventory. Cleanup is why files no longer needed were not all removed, and
// changes nothing else.
type Received struct {
	Inventory InventoryRecord
	Created   bool
	Cleanup   error

	// NotUsed is why Commit did not put the inventory in use, when that was no
	// refusal of the inventory, as when its time ran out. The inventory's
	// use_error is then use_not_finished.
	NotUsed error

	// Checked reports that the listing passed its checks, after which the end of
	// the call's context no longer stops it.
	Checked bool
}

// requestEnd is ctx's error once it has ended or its deadline has passed, for
// the last look at ctx before context.WithoutCancel. A deadline can pass before
// its timer fires. ctx is then waited for, so that it has the error and the
// context.Cause of what ended it.
func requestEnd(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		<-ctx.Done()
	}
	return ctx.Err()
}

// dropSurplus deletes the received inventories past keptUnusedReceived, and
// returns them. It deletes none of a storage whose retention is RetentionAll.
func (receiver *InventoryReceiver) dropSurplus(ctx context.Context, id extid.StorageID) ([]extid.Payload, error) {
	retention, err := receiver.retention(ctx, id)
	if err != nil || retention == RetentionAll {
		return nil, err
	}
	dropped, err := receiver.store.DeleteSurplusReceivedInventories(ctx, id, keptUnusedReceived)
	return inventoriesOf(dropped), errors.Join(err, receiver.removeListings(ctx, dropped))
}

// retention is the retention of the storage id, RetentionAll for one that is
// gone, which has no inventory to delete.
func (receiver *InventoryReceiver) retention(ctx context.Context, id extid.StorageID) (InventoryRetention, error) {
	var retention InventoryRetention
	var err error
	if id.Type == extid.Bucket {
		var bucket BucketRecord
		bucket, err = receiver.store.GetBucketByID(ctx, id.Payload)
		retention = bucket.InventoryRetention
	} else {
		var filesystem FilesystemRecord
		filesystem, err = receiver.store.GetFilesystemByID(ctx, id.Payload)
		retention = filesystem.InventoryRetention
	}
	if errors.Is(err, ErrBucketNotFound) || errors.Is(err, ErrFilesystemNotFound) {
		return RetentionAll, nil
	}
	return retention, err
}

// inventoriesOf are the inventories whose files dropped are.
func inventoriesOf(dropped []ListingFiles) []extid.Payload {
	ids := make([]extid.Payload, len(dropped))
	for index, files := range dropped {
		ids[index] = files.InventoryID
	}
	return ids
}

func (receiver *InventoryReceiver) recorded(ctx context.Context, id extid.Payload) (bool, error) {
	_, err := receiver.store.UsableInventory(ctx, id)
	if errors.Is(err, ErrInventoryNotFound) {
		return false, nil
	}
	return err == nil, err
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

// record keeps the copy in the folder of the inventory row and then records it,
// or returns the inventory that the handle recorded already. An uncertainWrite
// leaves the folder to afterFailedWrite. Any other failure removes it.
//
// The mark of drop (DropOff.Recording) is taken back only when the store wrote
// nothing, or the record can be read and does not have the row.
func (receiver *InventoryReceiver) record(ctx context.Context, copied CopiedListing, row ExternalInventory, drop DropOff) (Received, error) {
	id := row.StorageID
	if err := copied.Keep(ctx, row.ID); err != nil {
		return Received{}, err
	}
	kept := []ListingFiles{copyOf(id, row.ID)}
	removeKept := func() error {
		return receiver.remove.RemoveListings(context.WithoutCancel(ctx), kept)
	}

	// The copy's publication can outlast the commit's allowance.
	if err := requestEnd(ctx); err != nil {
		return Received{Cleanup: removeKept()}, err
	}
	if err := drop.Recording(ctx); err != nil {
		return Received{Cleanup: removeKept()}, err
	}
	notRecorded := func() error { return drop.NotRecorded(context.WithoutCancel(ctx)) }
	recorded, created, err := receiver.store.InsertReceivedInventory(ctx, row)
	switch {
	case err != nil && rowUncertain(err):
		deleted, cleanup := receiver.afterFailedWrite(ctx, id, row.ID, removeKept, notRecorded)
		return Received{Inventory: InventoryRecord{Deleted: deleted}, Cleanup: cleanup}, uncertainWrite{err}
	case err != nil:
		return Received{Cleanup: errors.Join(removeKept(), notRecorded())}, err
	}
	result := Received{Inventory: recorded, Created: created}
	if !created {
		result.Cleanup = removeKept()
	}
	return result, nil
}

// ErrNothingWritten marks a write failure that happened before any commit could
// take effect, such as timing out while waiting for a database connection or
// rolling back before COMMIT. Wrap a retryable UNAVAILABLE or INTERNAL error
// with NothingWritten so callers can safely clean up staged files and restore
// drop-off state without another store read while still returning the wrapped
// error to the client.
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

// rowUncertain is writeUncertain of InsertReceivedInventory and
// InsertExternalInventory.
func rowUncertain(err error) bool {
	return writeUncertain(err, ErrStorageNotFound, context.Canceled, context.DeadlineExceeded)
}

// uncertainWrite is the failure of a row's write that may have been made.
type uncertainWrite struct{ error }

func (write uncertainWrite) Unwrap() error { return write.error }

// afterFailedWrite settles the files kept for the inventory id once its write
// failed with its outcome open, and returns the inventories dropSurplus deleted.
// An inventory recorded keeps them. Those of a
// storage that is gone are removed, as no later commit to it sweeps them. The
// others are left for ListingInbox.Sweep, as the write may still be made.
//
// The record is read by the inventory's ID, as a refresh can change its
// manifest. When it can be read and does not name it, notRecorded tells the
// drop-off.
func (receiver *InventoryReceiver) afterFailedWrite(ctx context.Context, storageID extid.StorageID, id extid.Payload, remove, notRecorded func() error) ([]extid.Payload, error) {
	ctx = context.WithoutCancel(ctx)
	recorded, err := receiver.recorded(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("leave the copy for the sweep: %w", err)
	}
	if recorded {
		return receiver.dropSurplus(ctx, storageID)
	}
	unmarked := notRecorded()
	if _, err := receiver.store.InventoryAttachmentBinding(ctx, storageID); errors.Is(err, ErrStorageNotFound) {
		return nil, errors.Join(unmarked, remove())
	}
	return nil, unmarked
}

// putInUse puts the received inventory recorded in use (InventoryImporter.use).
// It returns it as the record then holds it, with what retention deleted.
func (receiver *InventoryReceiver) putInUse(ctx context.Context, id extid.StorageID, recorded InventoryRecord) (InventoryRecord, []ListingFiles, error) {
	if recorded.InUse {
		return recorded, nil, nil
	}
	usable, err := receiver.store.UsableInventory(ctx, recorded.ID)
	if err != nil {
		return InventoryRecord{}, nil, err
	}

	var dropped []ListingFiles
	if !usable.Record.InUse {
		err := receiver.importer.use(ctx, id, usable, InventoryFolder(receiver.home, id, recorded.ID), func(use InventoryUse) error {
			var err error
			_, dropped, err = receiver.store.PutReceivedInventoryInUse(ctx, use, Instant(receiver.importer.now()), receiver.recordHome)
			return err
		})
		if err != nil {
			return InventoryRecord{}, nil, err
		}
	}

	stored, err := receiver.store.UsableInventory(ctx, recorded.ID)
	return stored.Record, dropped, err
}
