// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// UpdateStorage applies a storage's merge patch in one transaction, in
// which the storage is found by its ID or slug, and answers the storage as
// it is stored afterwards. Putting an inventory in use reads its listing
// before that transaction begins (inventorySelection). A patch that found
// its inventory in use, and whose transaction finds another in use, is
// prepared again, reading that inventory's listing.
func (ops *operations) UpdateStorage(ctx context.Context, request apiv1.UpdateStorageRequestObject) (apiv1.UpdateStorageResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}

	update, err := storageUpdateFromWire(*request.Body)
	if err != nil {
		return nil, err
	}
	if err := ops.checkReaderChange(ctx, request.Storage, update.Reader); err != nil {
		return nil, err
	}
	if request.Body.Options != nil {
		target, err := ops.checkOptionChange(ctx, request.Storage, *request.Body.Options)
		if err != nil {
			return nil, err
		}
		request.Storage = target
	}
	update.AllContainers = request.Params.AllContainers != nil && *request.Params.AllContainers
	resource, err := ops.updateStorage(ctx, request.Storage, update, request.Body.InventoryID, false)
	if errors.Is(err, storage.ErrSelectionChanged) {
		resource, err = ops.updateStorage(ctx, request.Storage, update, request.Body.InventoryID, true)
	}
	if err != nil {
		return nil, err
	}
	result, err := ops.backend.storageFromResource(resource)
	if err != nil {
		return nil, err
	}

	return apiv1.UpdateStorage200JSONResponse(result), nil
}

// checkReaderChange refuses to make the client the reader of the Bucket
// param names while the server lists it
// (api/v1/spec/api/updateStorage.md#a-new-reader). It settles a stopped
// listing first, and answers before the rules of the patch's other members.
// The update's transaction checks again, for a listing that starts in
// between. A param that names no Bucket is left for the update to answer.
func (ops *operations) checkReaderChange(ctx context.Context, param string, reader *storage.BucketReader) error {
	if reader == nil || *reader != storage.ReaderClient {
		return nil
	}
	id, err := ops.resolveStorage(ctx, param)
	if err != nil {
		return nil
	}
	switch id.Type {
	case extid.Bucket:
		bucket, err := ops.backend.Store.GetBucketByID(ctx, id.Payload)
		if errors.Is(err, storage.ErrBucketNotFound) || err == nil && bucket.Reader == storage.ReaderClient {
			return nil
		}
		if err != nil {
			return domainError(err, param)
		}
	case extid.Filesystem:
		fs, err := ops.backend.Store.GetFilesystemByID(ctx, id.Payload)
		if errors.Is(err, storage.ErrFilesystemNotFound) || (err == nil && (fs.Remote == nil || fs.Remote.Reader == storage.ReaderClient)) {
			return nil
		}
		if err != nil {
			return domainError(err, param)
		}
	default:
		return nil
	}

	if err := ops.settleStoppedOf(ctx, param); err != nil {
		return err
	}
	active, found, err := ops.backend.Store.ActiveInventory(ctx, id)
	if err != nil || !found {
		return domainError(err, param)
	}
	return storage.StorageBeingListed(active)
}

// checkOptionChange refuses an option of the Bucket param names given as
// another type than its protocol declares, and returns the storage's ID for
// the update to name it by: its slug can pass to a Bucket of another protocol
// before the update, and its protocol never changes. A Filesystem is left for
// the update to refuse.
func (ops *operations) checkOptionChange(ctx context.Context, param string, options apiv1.OptionValues) (string, error) {
	id, err := ops.resolveStorage(ctx, param)
	if err != nil {
		return "", err
	}
	if id.Type != extid.Bucket {
		return id.String(), nil
	}
	bucket, err := ops.backend.Store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		return "", domainError(err, param)
	}
	return id.String(), checkOptionTypes(bucket.Provider, options)
}

// updateStorage prepares the patch's inventory_id, member, and applies
// update with it. Read reads the inventory's listing even when it is in
// use. storage.ErrSelectionChanged is returned as it is, for the caller
// to prepare again.
func (ops *operations) updateStorage(ctx context.Context, param string, update storage.StorageUpdate, member wire.Field[string], read bool) (storage.Resource, error) {
	if member.Set {
		selection, err := ops.inventorySelection(ctx, param, member, read)
		if err != nil {
			return storage.Resource{}, err
		}
		update.Inventory = selection
	}

	resource, err := ops.backend.Service.UpdateStorage(ctx, storage.ParseStorageRef(param), update)
	switch {
	case errors.Is(err, storage.ErrSelectionChanged):
		return storage.Resource{}, err
	case errors.Is(err, storage.ErrInventoryNotFound):
		return storage.Resource{}, inventoryNotFound(member.Value)
	case err != nil:
		return storage.Resource{}, domainError(err, param)
	}
	return resource, nil
}

// inventorySelection is the patch's inventory_id as the update applies it:
// null takes the one in use out of use, and an ID puts that inventory in
// use. The inventory is found, after settling its listing when no process
// carries it any more, and checked, in the contract's order, and the
// figures of every registered path read from its listing, before the
// update's transaction begins; that transaction checks it all again. The
// inventory in use already is not read, unless read is set: it is Kept,
// for the transaction to check that it still is.
func (ops *operations) inventorySelection(ctx context.Context, param string, member wire.Field[string], read bool) (*storage.InventorySelection, error) {
	if member.Null {
		return &storage.InventorySelection{}, nil
	}
	if ops.backend.Refresher == nil {
		return nil, errNotImplemented
	}
	storageID, err := ops.resolveStorage(ctx, param)
	if err != nil {
		return nil, err
	}
	inventoryID, err := extid.ParseInventoryID(member.Value)
	if err != nil {
		return nil, inventoryNotFound(member.Value)
	}

	var usable storage.UsableInventory
	_, err = ops.readSettled(ctx, storage.SettledByWrite, func() ([]storage.InventoryRecord, error) {
		var err error
		usable, err = ops.backend.Store.UsableInventory(ctx, inventoryID.Payload)
		return []storage.InventoryRecord{usable.Record}, err
	})
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return nil, inventoryNotFound(member.Value)
	}
	if err != nil {
		return nil, domainError(err, param)
	}
	if err := storage.CheckUsable(storageID, usable.Record); err != nil {
		return nil, err
	}
	if usable.Record.InUse && !read {
		return &storage.InventorySelection{Kept: &inventoryID.Payload}, nil
	}

	location, err := inventoryLocation(usable.Record, ops.backend.ListingHome)
	if err != nil {
		return nil, err
	}
	use, err := ops.backend.Refresher.PrepareInventoryUse(ctx, usable, location)
	if err != nil {
		return nil, domainError(err, param)
	}
	return &storage.InventorySelection{Use: &use}, nil
}

// fieldValue is a member that cannot be removed, nil when absent. The
// decoder has refused null for it.
func fieldValue[T any](field wire.Field[T]) *T {
	if !field.Set || field.Null {
		return nil
	}

	value := field.Value
	return &value
}

// setting is a member that null removes.
func setting[T any](field wire.Field[T]) storage.Setting[T] {
	if !field.Set {
		return storage.Setting[T]{}
	}
	if field.Null {
		return storage.Setting[T]{Set: true}
	}

	value := field.Value
	return storage.Setting[T]{Set: true, Value: &value}
}
