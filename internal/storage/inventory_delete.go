// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"fmt"
	"path"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

const (
	codeInventoryActive = apierr.CodeInventoryActive
	codeInventoryInUse  = apierr.CodeInventoryInUse
)

// ListingFiles names a managed or received inventory whose row a committed
// transaction deleted, for the removal of what Varve wrote for it. Its folder
// is the one its storage's ID and its own ID name under the home's
// inventories folder. Attempts is how many attempts of Varve's lister wrote a
// report and a log beside it. Copied says that the folder is the copy of a
// listing a client put, all of it Varve's whatever its names. Deleting an
// inventory, retention and removing a storage
// all hand their lists of it to one ListingFilesRemover after the commit.
type ListingFiles struct {
	StorageID   extid.StorageID
	InventoryID extid.Payload
	Attempts    int64
	Copied      bool
}

// ListingFilesOf is what Varve wrote for record, and false for an
// external inventory, whose files Varve never touches.
func ListingFilesOf(record InventoryRecord) (ListingFiles, bool) {
	return listingFilesOf(record.StorageID, record.ID, record.Ownership, record.Attempt)
}

// listingFilesOf is ListingFilesOf by the members of a record.
func listingFilesOf(storageID extid.StorageID, id extid.Payload, ownership InventoryOwnership, attempt *int64) (ListingFiles, bool) {
	if !ownership.InRecord() {
		return ListingFiles{}, false
	}

	attempts := int64(1)
	if attempt != nil && *attempt > attempts {
		attempts = *attempt
	}
	return ListingFiles{StorageID: storageID, InventoryID: id, Attempts: attempts, Copied: ownership == InventoryReceived}, true
}

// copyOf is what Varve wrote for the received inventory id of storageID.
func copyOf(storageID extid.StorageID, id extid.Payload) ListingFiles {
	return ListingFiles{StorageID: storageID, InventoryID: id, Attempts: 1, Copied: true}
}

// ListingFilesRemover removes what Varve wrote under the home for an
// inventory, and nothing else, after the transaction that deleted the rows has
// committed. An entry already gone is no error, so the same call can be
// repeated after a crash.
type ListingFilesRemover interface {
	// RemoveListings removes what Varve wrote for each listing.
	RemoveListings(ctx context.Context, listings []ListingFiles) error

	// RemoveStorageFolder removes the storage's own folder under the
	// home's inventories folder when it holds nothing.
	RemoveStorageFolder(ctx context.Context, storageID extid.StorageID) error
}

// InventoryFolderPath is the registered path of a managed inventory's
// folder in the Filesystem that holds the home, at place.
func InventoryFolderPath(place OwnFolderPlace, storageID extid.StorageID, id extid.Payload) string {
	return path.Join(place.Home, inventoriesFolder, storageID.String(), extid.NewInventoryID(id).String())
}

// InventoryDeletionRefusal is deleteInventory's checks 2 and 3 on record as
// the deleting transaction read it: INVENTORY_ACTIVE for an inventory that
// is pending, running or canceling, then INVENTORY_IN_USE for the one its
// storage has in use, and nil when it may be deleted.
func InventoryDeletionRefusal(record InventoryRecord) error {
	id := extid.NewInventoryID(record.ID).String()
	details := map[string]any{"storage_id": record.StorageID.String(), "inventory_id": id}

	if record.Status.Active() {
		message := fmt.Sprintf("%s is being listed and is %s; cancel it first", id, record.Status)
		return apierr.New(codeInventoryActive, message, details)
	}
	if record.InUse {
		message := fmt.Sprintf("%s is the inventory in use for %s; put another in use, or none, first", id, record.StorageID)
		return apierr.New(codeInventoryInUse, message, details)
	}
	return nil
}

// InventoryDeletionStore reads and deletes one inventory of the record.
type InventoryDeletionStore interface {
	// GetInventoryRecord reads the inventory id names; one that names none
	// is ErrInventoryNotFound.
	GetInventoryRecord(ctx context.Context, id extid.Payload) (InventoryRecord, error)

	// DeleteInventory finds the inventory id names, refuses it by
	// InventoryDeletionRefusal, and otherwise deletes its row and, for a
	// managed one, the registration of its folder in the Filesystem that
	// holds home, with what is written on it, in one write transaction. It
	// returns the inventory as it was just before, and what its lister
	// wrote, empty for an external one. An ID that names none is
	// ErrInventoryNotFound.
	DeleteInventory(ctx context.Context, id extid.Payload, home string) (InventoryRecord, []ListingFiles, error)
}

// StoppedListings settles the active managed inventories among what read
// reads whose listing no process carries any more, so that no check meets
// as active an inventory that nothing is listing (InventoryLister's
// ReadSettled). It settles nothing else.
type StoppedListings interface {
	ReadSettled(ctx context.Context, read func() ([]InventoryRecord, error)) ([]InventoryRecord, error)
}

// InventoryDeletion is the inventory as it was just before it was deleted,
// whose row is gone, and what Varve's lister wrote for it, which
// RemoveFiles removes. A caller reads what it needs from that folder
// first, then calls RemoveFiles.
type InventoryDeletion struct {
	Inventory InventoryRecord

	listings []ListingFiles
	remove   ListingFilesRemover
}

// RemoveFiles removes what Varve's lister wrote for the deleted inventory,
// and reports why it was not all removed; the inventory is deleted either
// way. The removal is not canceled with ctx.
func (deletion InventoryDeletion) RemoveFiles(ctx context.Context) error {
	if len(deletion.listings) == 0 {
		return nil
	}
	return deletion.remove.RemoveListings(context.WithoutCancel(ctx), deletion.listings)
}

// InventoryDeleter deletes inventories as deleteInventory says.
type InventoryDeleter struct {
	store   InventoryDeletionStore
	stopped StoppedListings
	remove  ListingFilesRemover
	home    string
}

// NewInventoryDeleter returns the deleter of the record store, whose
// listings stopped settles, nil where no lister runs, and whose lister's
// files remove removes from the home at home.
func NewInventoryDeleter(store InventoryDeletionStore, stopped StoppedListings, remove ListingFilesRemover, home string) *InventoryDeleter {
	return &InventoryDeleter{store: store, stopped: stopped, remove: remove, home: home}
}

// Delete settles the inventory id names when its listing has stopped, and
// no other, then deletes it in one transaction, which refuses it while it
// is active. What Varve's lister wrote for it stays until the deletion's
// RemoveFiles. A refusal or a failure deletes nothing.
func (deleter *InventoryDeleter) Delete(ctx context.Context, id extid.Payload) (InventoryDeletion, error) {
	if deleter.stopped != nil {
		_, err := deleter.stopped.ReadSettled(ctx, func() ([]InventoryRecord, error) {
			record, err := deleter.store.GetInventoryRecord(ctx, id)
			return []InventoryRecord{record}, err
		})
		if err != nil {
			return InventoryDeletion{}, err
		}
	}

	record, listings, err := deleter.store.DeleteInventory(ctx, id, deleter.home)
	if err != nil {
		return InventoryDeletion{}, err
	}
	return InventoryDeletion{Inventory: record, listings: listings, remove: deleter.remove}, nil
}
