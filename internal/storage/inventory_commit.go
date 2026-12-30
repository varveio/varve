// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"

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

// errManifestPasses stops the first read of a copied listing.
var errManifestPasses = errors.New("the manifest passes")

// droppedListing names a listing at a drop-off, which has no location.
func droppedListing(id extid.StorageID) checkedListing {
	return checkedListing{storage: id, name: "the listing at the drop-off", notAListing: "no listing that Varve can read is at the drop-off"}
}

// Commit starts to record a listing as an inventory of the storage id: a copy
// of the one at a drop-off of drops, or the one at request.Location, left where
// it is. It answers the inventory running, and the work goes on after it
// returns, until it ends, is canceled or the lister closes (InventoryLister).
// The checks before the answer, in order, are the contract's
// (api/v1/spec/api/commitInventory.md#the-order-of-the-checks). A refusal
// leaves no inventory, and the drop-off as it was.
//
// A commit made before, or one on its way, is answered as it is now, not
// created. Another active inventory of the storage refuses the commit
// (InventoryInProgress).
//
// What the work finds is the inventory's to tell: a listing at fault fails it
// (InventoryRecord.ListingError), and only a completed one is ever in use. The
// drop-off of any other can be committed again.
func (receiver *InventoryReceiver) Commit(ctx context.Context, drops DropOffs, id extid.StorageID, request InventoryCommitRequest) (Received, error) {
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
		// A handle that recorded an inventory names no open drop-off, and its
		// commit holds the drop-off while it runs.
		if repeat, found, repeatErr := receiver.repeat(ctx, id, request); found || repeatErr != nil {
			return repeat, repeatErr
		}
		return Received{}, err
	}
	if repeat, found, err := receiver.repeat(ctx, id, request); found || err != nil {
		if found && !repeat.Inventory.Status.Active() {
			receiver.lister.logError(ctx, "a drop-off not ended after a repeated commit", repeat.Inventory, drop.End(context.WithoutCancel(ctx)))
		}
		drop.Close()
		return repeat, err
	}

	row := PendingCommit{
		StorageID:      id,
		Origin:         drop.Origin(),
		ManifestSHA256: request.ManifestSHA256,
		CommitKey:      CommitKey(request.Handle),
		ImportedFrom:   request.ImportedFrom,
	}
	started, err := receiver.start(ctx, row, request.Use, &droppedCommit{receiver: receiver, storage: id, drop: drop, binding: binding, request: request})
	if err != nil || started.Created {
		return started, err
	}
	return repeatOf(id, started.Inventory, request)
}

// repeat is what request's handle recorded in the storage id, or is recording,
// if anything. A commit that no process carries any more is settled first, and
// its handle then names nothing.
func (receiver *InventoryReceiver) repeat(ctx context.Context, id extid.StorageID, request InventoryCommitRequest) (Received, bool, error) {
	records, err := receiver.lister.ReadSettled(ctx, func() ([]InventoryRecord, error) {
		recorded, found, err := receiver.store.FindCommittedInventory(ctx, id, CommitKey(request.Handle))
		if err != nil || !found {
			return nil, err
		}
		return []InventoryRecord{recorded}, nil
	})
	if err != nil || len(records) == 0 {
		return Received{}, false, err
	}
	repeat, err := repeatOf(id, records[0], request)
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

// droppedCommit is the source of a commit that copies the listing at a drop-off.
type droppedCommit struct {
	receiver *InventoryReceiver
	storage  extid.StorageID
	drop     DropOff
	binding  RefreshBinding
	request  InventoryCommitRequest

	copied       CopiedListing
	kept, marked bool
}

func (source *droppedCommit) read(ctx context.Context) (ImportedListing, error) {
	receiver := source.receiver
	receiver.lister.logError(ctx, "files of stopped commits not all removed", InventoryRecord{StorageID: source.storage}, receiver.inbox.Sweep(ctx, source.storage, receiver.recorded))
	var listing ImportedListing
	var err error
	source.copied, listing, err = receiver.copy(ctx, source.storage, source.drop, source.binding, source.request)
	return listing, err
}

func (source *droppedCommit) keep(ctx context.Context, id extid.Payload) error {
	if err := source.copied.Keep(ctx, id); err != nil {
		return droppedListing(source.storage).unread(err)
	}
	source.kept = true
	if err := source.drop.Recording(ctx); err != nil {
		return err
	}
	source.marked = true
	return nil
}

func (source *droppedCommit) location(id extid.Payload) string {
	return InventoryFolder(source.receiver.home, source.storage, id)
}

func (source *droppedCommit) recorded(ctx context.Context) error { return source.drop.End(ctx) }

func (source *droppedCommit) abandon(ctx context.Context, id extid.Payload) error {
	var err error
	if source.kept {
		err = source.receiver.removeListings(ctx, []ListingFiles{copyOf(source.storage, id)})
	}
	if source.marked {
		err = errors.Join(err, source.drop.NotRecorded(ctx))
	}
	return err
}

func (source *droppedCommit) close() error {
	var err error
	if source.copied != nil {
		err = source.copied.Discard()
	}
	source.drop.Close()
	return err
}
