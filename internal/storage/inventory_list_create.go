// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// InventoryCreateRequest is createInventory's body as the lister takes it:
// whether anonymous was given and its value.
type InventoryCreateRequest struct {
	AnonymousGiven bool
	Anonymous      bool
}

// Create starts a listing of the whole storage id, with createInventory's
// checks from the third, and answers the inventory and true; or the
// storage's active listing of the whole of it, and false. The listing goes
// on after Create returns, until it ends or Close stops it.
func (lister *InventoryLister) Create(ctx context.Context, id extid.StorageID, request InventoryCreateRequest) (InventoryRecord, bool, error) {
	if id.Type == extid.Filesystem && request.AnonymousGiven {
		return InventoryRecord{}, false, apierr.New(apierr.CodeInvalidRequest, "--anonymous is not taken for a Filesystem", map[string]any{"field": "anonymous"})
	}
	place, err := lister.readPlace(ctx, id, request.Anonymous)
	if err != nil {
		return InventoryRecord{}, false, err
	}

	// A losing insert answers the listing another request recorded first,
	// which is checked again as any active one before it is joined. What
	// is checked and what is listed are the one place read above, so a
	// move recorded meanwhile never has one place checked and another
	// listed.
	for range 2 {
		active, found, err := lister.activeInventory(ctx, id)
		if err != nil || found {
			return active, false, err
		}
		if err := lister.checkReachable(ctx, place); err != nil {
			return InventoryRecord{}, false, err
		}
		if err := lister.checkSource(ctx, place); err != nil {
			return InventoryRecord{}, false, err
		}

		record, created, err := lister.start(ctx, id, place.target)
		if err != nil || created {
			return record, created, err
		}
	}
	active, found, err := lister.activeInventory(ctx, id)
	if err == nil && !found {
		err = errListingsKeepEnding
	}
	return active, false, err
}

// checkSource is the root check of each attempt of a listing of place,
// made before a create or a resume records it: a create that joins the
// active listing starts none, and is not checked. A Bucket has no root to
// check.
func (lister *InventoryLister) checkSource(ctx context.Context, place listingPlace) error {
	if lister.source == nil || place.filesystem == nil {
		return nil
	}
	return lister.source.CheckFilesystemSource(ctx, place.filesystem.CurrentLocator)
}

// activeInventory is the storage's active inventory that a process
// carries (check 5), read by ReadSettled, so the decision is never taken
// on a row that a process recorded and then died with.
func (lister *InventoryLister) activeInventory(ctx context.Context, id extid.StorageID) (InventoryRecord, bool, error) {
	records, err := lister.ReadSettled(ctx, func() ([]InventoryRecord, error) {
		record, found, err := lister.store.ActiveInventory(ctx, id)
		if err != nil || !found {
			return nil, err
		}
		return []InventoryRecord{record}, nil
	})
	if err != nil || len(records) == 0 {
		return InventoryRecord{}, false, err
	}
	return records[0], true, nil
}

// start records the pending inventory and starts its listing. What shows
// that this process carries it is taken before the row is written, so no
// reader ever settles a listing that is only starting.
func (lister *InventoryLister) start(ctx context.Context, id extid.StorageID, target ListingTarget) (InventoryRecord, bool, error) {
	requestedAt := Instant(lister.now())
	inventoryID, err := extid.NewPayload(requestedAt, lister.random)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	attemptCtx, err := lister.carry(inventoryID)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	process, err := lister.runner.Hold(id, inventoryID)
	if err != nil {
		lister.drop(inventoryID)
		return InventoryRecord{}, false, err
	}

	pending := PendingInventory{ID: inventoryID, StorageID: id, RequestedAt: requestedAt, Anonymous: target.Anonymous}
	record, created, err := lister.store.InsertPendingInventory(ctx, pending)
	if err != nil || !created {
		lister.drop(inventoryID)
		return record, false, errors.Join(err, process.Abandon())
	}

	go lister.run(attemptCtx, process, record, target)
	return record, true, nil
}
