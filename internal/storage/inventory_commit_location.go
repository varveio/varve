// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// commitInPlace is Commit of a listing that stays at request.Location. It is
// recorded as an external inventory, with the versions of the objects read. The
// same place with the same manifest answers the inventory recorded for it, and
// tries again to put it in use.
func (receiver *InventoryReceiver) commitInPlace(ctx context.Context, drops DropOffs, id extid.StorageID, binding RefreshBinding, request InventoryCommitRequest) (Received, error) {
	location, err := receiver.namedLocation(ctx, request.Location)
	if err != nil {
		return Received{}, err
	}
	if err := receiver.takes(ctx, id, binding, OriginImported); err != nil {
		return Received{}, err
	}
	giveBack, err := drops.CommitTurn(ctx)
	if err != nil {
		return Received{}, err
	}
	defer giveBack()

	var listing ImportedListing
	return receiver.runCommitWithinAllowance(ctx,
		func(reading context.Context) error {
			var err error
			listing, err = receiver.importer.checkListing(reading, id, location, binding, request.ManifestSHA256)
			return err
		},
		func(recording, settling context.Context) (Received, error) {
			return receiver.recordInPlace(recording, settling, id, location, listing, request.Use)
		},
	)
}

// namedLocation is the one form of location, a listing's address as a client
// gave it, once the client may name it and the server may read there.
func (receiver *InventoryReceiver) namedLocation(ctx context.Context, location string) (string, error) {
	location, err := ListingLocation(location)
	if err != nil {
		return "", err
	}
	server := receiver.importer.refresher.paths
	if err := server.Placement().checkNamed(location); err != nil {
		return "", err
	}
	err = server.CheckListingRead(ctx, location)
	if inside, ok := errors.AsType[*ClientBucketError](err); ok {
		return "", apierr.New(apierr.CodeInvalidRequest, `"location" is in a Bucket that only the client reads (reader client)`, map[string]any{
			"field":      "location",
			"reason":     ReasonClientReader,
			"storage_id": inside.bucketID(),
		})
	}
	return location, err
}

// recordInPlace records listing at location, unless the storage id has the
// inventory of that place and manifest, and puts it in use when use asks for
// it. ctx and settling are commitCopy's.
func (receiver *InventoryReceiver) recordInPlace(ctx, settling context.Context, id extid.StorageID, location string, listing ImportedListing, use bool) (Received, error) {
	recorded, found, err := receiver.store.FindExternalInventory(ctx, id, location, listing.ManifestSHA256)
	if err != nil {
		return Received{}, err
	}
	if use && listing.ScopePrefix != "" {
		kept, err := receiver.importer.keepsWhole(settling, id)
		if err != nil {
			return Received{}, err
		}
		use = !kept
	}
	created := false
	if !found {
		if recorded, created, err = receiver.insertInPlace(ctx, settling, id, location, listing, use); err != nil {
			return Received{}, err
		}
	}
	result := Received{Inventory: recorded, Created: created}
	if !use || recorded.InUse {
		return result, nil
	}

	if !created {
		// As the first call's row does, it says so until the use has ended.
		err = receiver.store.RecordInventoryUseRefusal(settling, recorded.ID, *useNotFinished())
	}
	used := recorded
	if err == nil {
		used, err = receiver.importer.putInUse(ctx, id, recorded)
	}
	gone := receiver.settleUse(settling, &result, used, err)
	if _, err := receiver.store.InventoryAttachmentBinding(settling, id); errors.Is(err, ErrStorageNotFound) {
		return Received{}, ErrStorageNotFound
	}
	if gone != nil {
		return Received{}, gone
	}
	return result, nil
}

// insertInPlace writes the inventory of listing at location. A write whose
// outcome is open is looked for by its place, and is an uncertainWrite when it
// is not found there.
func (receiver *InventoryReceiver) insertInPlace(ctx, settling context.Context, id extid.StorageID, location string, listing ImportedListing, use bool) (InventoryRecord, bool, error) {
	row, err := receiver.importer.newRow(id, listing, use)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	row.Location = location
	if err := requestEnd(ctx); err != nil {
		return InventoryRecord{}, false, err
	}
	recorded, created, err := receiver.store.InsertExternalInventory(ctx, row)
	if err != nil && rowUncertain(err) {
		if stored, found, readErr := receiver.store.FindExternalInventory(settling, id, location, listing.ManifestSHA256); readErr == nil && found {
			return stored, stored.ID == row.ID, nil
		}
		return InventoryRecord{}, false, uncertainWrite{err}
	}
	return recorded, created, err
}
