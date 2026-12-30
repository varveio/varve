// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// DropOffs are the places where clients put the listings that a commit
// records (api/v1/spec/api/reserveDropOff.md).
type DropOffs interface {
	// Open holds a drop-off for its commit. It checks the handle (CommitKey), then
	// opening.Check, then whether the commit can run now. The last is UNAVAILABLE
	// while as many run as may, or another commit or an upload has the drop-off. A
	// refusal is an *apierr.Error, and holds nothing.
	Open(ctx context.Context, opening DropOffOpening) (DropOff, error)

	// CommitTurn takes a turn to commit a listing at no drop-off, until the caller
	// calls release. It is UNAVAILABLE while as many commits run as may.
	CommitTurn(ctx context.Context) (release func(), err error)
}

// DropOffOpening names the drop-off to open. Check, given the origin it was
// reserved with (empty for a refresh-patch drop-off), refuses an invalid
// commit or completion. PlanTokenDigest is the SHA-256 hex digest of the
// refresh plan's token for a refresh-patch completion, and empty for a listing
// commit; Open refuses a drop-off whose bound plan digest differs.
type DropOffOpening struct {
	Storage         extid.StorageID
	Handle          string
	PlanTokenDigest string
	Check           func(ctx context.Context, origin InventoryOrigin) error
}

// DropOff is a drop-off held for its commit. Until Close no upload, cleanup or
// other commit takes it, even once its handle has expired or its storage is
// removed. A client can still write into one whose files it puts there itself.
type DropOff interface {
	// Origin is the origin the drop-off was reserved with.
	Origin() InventoryOrigin

	// MaxBytes is the most bytes its files may hold together.
	MaxBytes() int64

	// OpenFile opens the file that the client put at name, its path in the
	// listing. A link, a special file or a link on the way matches
	// localfs.ErrNotRegularFile. A name that no file has matches fs.ErrNotExist.
	OpenFile(name string) (*os.File, error)

	// Reserve counts size bytes for the commit's copy, in place of what it
	// reserved before, among those the server holds for all drop-offs. Past their
	// limit it is UNAVAILABLE. Close gives them back.
	Reserve(ctx context.Context, size int64) error

	// Recording marks on the disk that the inventory is about to be recorded. When
	// the commit then stops short of End and NotRecorded, the handle names no
	// drop-off any more, recorded or not. A failure leaves no mark.
	Recording(ctx context.Context) error

	// NotRecorded takes the mark back, as nothing was recorded.
	NotRecorded(ctx context.Context) error

	// End ends the drop-off, whose listing is recorded. Its handle names it no
	// more, and Close has its files removed.
	End(ctx context.Context) error

	// Close gives the drop-off back.
	Close()
}

// CommitKey is what the record keeps of a drop-off's handle, and finds its
// inventory by. A handle whose inventory is recorded names no drop-off.
func CommitKey(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:])
}

// InventoryCommitRequest is a listing to record, at the drop-off Handle or,
// when Location is not empty, at that address in an object store.
// ManifestSHA256 is the hex SHA-256 its manifest must have, and may be empty
// for a Location alone. ImportedFrom is where an imported listing at a drop-off
// was, empty when the client does not say.
type InventoryCommitRequest struct {
	Handle         string
	Location       string
	ManifestSHA256 string
	ImportedFrom   string
	Use            bool
}

// commitAllowance is how long one commit has, from when it begins to read
// (api/v1/spec/api/commitInventory.md#record-it-then-put-it-in-use).
const commitAllowance = 2 * time.Hour

// errCommitTimedOut is the cause of a context ended by commitAllowance.
var errCommitTimedOut = errors.New("the commit did not end in time")

// errManifestPasses stops the first read of a copied listing.
var errManifestPasses = errors.New("the manifest passes")

// droppedListing names a listing at a drop-off, which has no location.
func droppedListing(id extid.StorageID) checkedListing {
	return checkedListing{storage: id, name: "the listing at the drop-off", notAListing: "no listing that Varve can read is at the drop-off"}
}

// Commit records a listing as an inventory of the storage id: a copy of the one
// at a drop-off of drops, or the one at request.Location, left where it is. The
// checks, in order, are the contract's
// (api/v1/spec/api/commitInventory.md#the-order-of-the-checks). A handle that
// recorded an inventory answers it as it is now, not created.
//
// A refusal before the inventory is recorded leaves none, no copy, and the
// drop-off as it was. What stops a recorded one from being put in use is its
// use_error (Received.NotUsed). Only its deletion meanwhile is then a refusal:
// ErrStorageNotFound with its storage, INVENTORY_NOT_FOUND alone.
//
// A row's write whose outcome stays open can leave the copy for
// ListingInbox.Sweep. The drop-off is spent when the record then cannot be
// asked for the row, and when the server stops during the write
// (DropOff.Recording).
func (receiver *InventoryReceiver) Commit(ctx context.Context, drops DropOffs, id extid.StorageID, request InventoryCommitRequest) (result Received, err error) {
	binding, err := receiver.store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return Received{}, err
	}

	if request.Location != "" {
		return receiver.commitInPlace(ctx, drops, id, binding, request)
	}

	drop, err := drops.Open(ctx, DropOffOpening{Storage: id, Handle: request.Handle, Check: func(ctx context.Context, origin InventoryOrigin) error {
		if request.ImportedFrom != "" && origin != OriginImported {
			return apierr.New(apierr.CodeInvalidRequest, `"imported_from" goes with a drop-off reserved for an imported listing alone`, map[string]any{"field": "imported_from"})
		}
		return receiver.takes(ctx, id, binding, origin)
	}})
	if err != nil {
		// A handle that recorded an inventory names no open drop-off.
		if repeat, found, repeatErr := receiver.repeat(ctx, id, request); found || repeatErr != nil {
			return repeat, repeatErr
		}
		return Received{}, err
	}
	defer drop.Close()
	if repeat, found, err := receiver.repeat(ctx, id, request); found || err != nil {
		if found {
			repeat.Cleanup = drop.End(context.WithoutCancel(ctx))
		}
		return repeat, err
	}

	var (
		copied  CopiedListing
		listing ImportedListing
		swept   error
	)
	defer func() {
		if copied != nil {
			_ = copied.Discard()
		}
		result.Cleanup = errors.Join(swept, result.Cleanup)
	}()
	return receiver.runCommitWithinAllowance(ctx,
		func(reading context.Context) error {
			swept = receiver.inbox.Sweep(reading, id, receiver.recorded)
			var err error
			copied, listing, err = receiver.copy(reading, id, drop, binding, request)
			return err
		},
		func(recording, settling context.Context) (Received, error) {
			return receiver.commitCopy(recording, settling, id, drop, copied, listing, request)
		},
	)
}

// runCommitWithinAllowance runs the check/copy phase bounded by ctx and
// commitAllowance, then the record/activation phase bounded by commitAllowance
// (detached from client cancellation once the listing passed its checks) with a
// non-canceled settling context for final cleanup and record settlement.
func (receiver *InventoryReceiver) runCommitWithinAllowance(
	ctx context.Context,
	checkPhase func(reading context.Context) error,
	recordPhase func(recording, settling context.Context) (Received, error),
) (Received, error) {
	deadline := time.Now().Add(commitAllowance)
	reading, stopRead := context.WithDeadlineCause(ctx, deadline, errCommitTimedOut)
	defer stopRead()
	err := checkPhase(reading)
	if err == nil {
		// The read can succeed as its context ends.
		err = requestEnd(reading)
	}
	if err != nil {
		return Received{}, commitTimedOut(reading, err)
	}

	settling := context.WithoutCancel(ctx)
	recording, stopRecord := context.WithDeadlineCause(settling, deadline, errCommitTimedOut)
	defer stopRecord()
	result, err := recordPhase(recording, settling)
	result.Checked = true
	return result, commitTimedOut(recording, err)
}

// repeat is what request's handle recorded in the storage id, if anything.
func (receiver *InventoryReceiver) repeat(ctx context.Context, id extid.StorageID, request InventoryCommitRequest) (Received, bool, error) {
	recorded, found, err := receiver.store.FindCommittedInventory(ctx, id, CommitKey(request.Handle))
	if err != nil || !found {
		return Received{}, false, err
	}
	repeat, err := repeatOf(id, recorded, request)
	return repeat, true, err
}

// repeatOf answers request with recorded, which its handle recorded before.
// Another manifest digest than the one committed is refused.
func repeatOf(id extid.StorageID, recorded InventoryRecord, request InventoryCommitRequest) (Received, error) {
	if recorded.CommittedManifestSHA256 != request.ManifestSHA256 {
		return Received{}, droppedListing(id).refuse(InventoryDigestMismatch)
	}
	return Received{Inventory: recorded}, nil
}

// copy copies the listing at drop and checks it. The copy returned beside an
// error is the caller's to discard, and nil when there is none.
func (receiver *InventoryReceiver) copy(ctx context.Context, id extid.StorageID, drop DropOff, binding RefreshBinding, request InventoryCommitRequest) (CopiedListing, ImportedListing, error) {
	checked := droppedListing(id)
	terms := listingTerms{manifestSHA256: request.ManifestSHA256, imported: drop.Origin() == OriginImported, allowExternal: binding.IsRemoteFilesystem(), maxBytes: drop.MaxBytes()}
	check := func(listing ImportedListing) error {
		return receiver.importer.refusal(checked, listing, terms)
	}
	if drop.Origin() == OriginClient {
		// What the listing says of its machine is not looked up on this one.
		binding = binding.OnAnotherMachine()
	}

	copied, err := receiver.inbox.Copy(ctx, id, drop)
	if err != nil {
		return nil, ImportedListing{}, checked.unread(err)
	}
	returned := false
	defer func() {
		if !returned {
			_ = copied.Discard() // A read of it panicked.
		}
	}()
	listing, err := copyChecked(ctx, copied, binding, check)
	returned = true
	return copied, listing, checked.unread(err)
}

// copyChecked copies the parts of copied, whose manifest is there, and reads
// its rows. check judges the manifest before any part is copied.
func copyChecked(ctx context.Context, copied CopiedListing, binding RefreshBinding, check ManifestCheck) (ImportedListing, error) {
	// The parts are copied between two reads, so that no host's turn to read
	// is held while they are.
	var files []ListedFile
	_, err := copied.Read(ctx, binding, func(listing ImportedListing) error {
		if err := check(listing); err != nil {
			return err
		}
		files = listing.Files
		return errManifestPasses
	})
	if !errors.Is(err, errManifestPasses) {
		if err == nil {
			err = errors.New("the manifest of a copied listing was not judged")
		}
		return ImportedListing{}, err
	}
	if err := copied.CopyParts(ctx, files); err != nil {
		return ImportedListing{}, err
	}
	listing, err := copied.Read(ctx, binding, check)
	if err == nil {
		err = check(listing)
	}
	return listing, err
}

// commitTimedOut is err, or a refusal with status 408 when the commit's
// allowance is what ended it. The 408 says that nothing was recorded, so an
// uncertainWrite keeps its own answer.
func commitTimedOut(ctx context.Context, err error) error {
	if _, uncertain := errors.AsType[uncertainWrite](err); uncertain {
		return err
	}
	ended := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, errCommitTimedOut)
	if !ended || !errors.Is(context.Cause(ctx), errCommitTimedOut) {
		return err
	}
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the listing was not checked and recorded within %s", commitAllowance), nil).WithHTTPStatus(http.StatusRequestTimeout)
}

// commitCopy records listing, whose copy is copied, and puts the inventory in
// use when request asks for it. Both end with ctx, the commit's allowance.
// Finding what was recorded and the cleanup go by settling, which does not end.
func (receiver *InventoryReceiver) commitCopy(ctx, settling context.Context, id extid.StorageID, drop DropOff, copied CopiedListing, listing ImportedListing, request InventoryCommitRequest) (Received, error) {
	discarded := func(err error) (Received, error) { return Received{Cleanup: copied.Discard()}, err }
	use := request.Use
	if use && drop.Origin() == OriginImported {
		kept, err := receiver.importer.keepsInUse(ctx, id, listing)
		if err != nil {
			return discarded(err)
		}
		use = !kept
	}
	row, err := receiver.importer.newRow(id, listing, use)
	if err != nil {
		return discarded(err)
	}
	row.Origin, row.CommitKey, row.ImportedFrom = drop.Origin(), CommitKey(request.Handle), request.ImportedFrom

	result, err := receiver.record(ctx, copied, row, drop)
	deleted := result.Inventory.Deleted
	if err != nil && rowUncertain(err) {
		// The record can hold the row whatever its write said.
		if stored, readErr := receiver.store.UsableInventory(settling, row.ID); readErr == nil {
			result, err = Received{Inventory: stored.Record, Created: true, Cleanup: result.Cleanup}, nil
		}
	}
	if err != nil {
		result.Cleanup = errors.Join(result.Cleanup, copied.Discard())
		return receiver.withoutStorage(settling, id, result, droppedListing(id).unread(err))
	}
	result.Cleanup = errors.Join(result.Cleanup, drop.End(settling))
	if !result.Created {
		// An earlier write for the handle came to be recorded meanwhile.
		repeat, err := repeatOf(id, result.Inventory, request)
		repeat.Cleanup = result.Cleanup
		return repeat, err
	}

	var gone error
	var dropped []ListingFiles
	if use {
		var used InventoryRecord
		used, dropped, err = receiver.putInUse(ctx, id, result.Inventory)
		result.Cleanup = errors.Join(result.Cleanup, receiver.removeListings(ctx, dropped))
		gone = receiver.settleUse(settling, &result, used, err)
	}
	surplus, err := receiver.dropSurplus(settling, id)
	result.Inventory.Deleted = append([]extid.Payload{}, slices.Concat(deleted, inventoriesOf(dropped), surplus)...)
	receiver.deletions.committed(row.ID, result.Inventory.Deleted)
	result.Cleanup = errors.Join(result.Cleanup, err)
	if _, err := receiver.store.InventoryAttachmentBinding(settling, id); errors.Is(err, ErrStorageNotFound) {
		result.Cleanup = errors.Join(result.Cleanup, receiver.removeListings(ctx, []ListingFiles{copyOf(id, row.ID)}))
		return receiver.withoutStorage(settling, id, result, err)
	}
	if gone != nil {
		return Received{Cleanup: result.Cleanup}, gone
	}
	return result, nil
}

// settleUse gives result the inventory after a call to put it in use: used, or,
// when that call failed with err, as the record has it now. It returns the
// refusal of an inventory deleted meanwhile, as by another commit's retention.
func (receiver *InventoryReceiver) settleUse(ctx context.Context, result *Received, used InventoryRecord, err error) error {
	if err != nil {
		// It can be in use all the same, when a later read is what failed.
		used = result.Inventory
		stored, readErr := receiver.store.UsableInventory(ctx, used.ID)
		switch {
		case errors.Is(readErr, ErrInventoryNotFound):
			id := extid.NewInventoryID(used.ID).String()
			return apierr.New(apierr.CodeInventoryNotFound, "the listing was recorded as "+id+", and that inventory was deleted before it was put in use", map[string]any{"inventory": id})
		case readErr == nil:
			used = stored.Record
		}
		if !used.InUse {
			result.NotUsed = err
		}
	}
	result.Inventory = used
	return nil
}

// withoutStorage is result and err of a commit that recorded nothing, or whose
// inventory went with its storage. When the storage id is gone, that is the
// refusal, and its empty folder is removed.
func (receiver *InventoryReceiver) withoutStorage(ctx context.Context, id extid.StorageID, result Received, err error) (Received, error) {
	if _, gone := receiver.store.InventoryAttachmentBinding(ctx, id); !errors.Is(gone, ErrStorageNotFound) {
		return Received{Cleanup: result.Cleanup}, err
	}
	return Received{Cleanup: errors.Join(result.Cleanup, receiver.remove.RemoveStorageFolder(ctx, id))}, ErrStorageNotFound
}
