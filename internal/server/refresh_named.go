// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// refreshNamed refreshes a registered path that is not the root from the
// inventory the request names (refreshPath, *A listing named*), in the
// contract's order: the body, inventory_id's form among it, the storage,
// the path, the members a request that names its listing may not have,
// then the inventory found, settled when its listing stopped, of this
// storage, completed and listing the path. The read and its fenced publication are the
// domain's.
func (ops *operations) refreshNamed(ctx context.Context, request apiv1.RefreshPathRequestObject) (apiv1.RefreshPathResponseObject, error) {
	refresh, err := refreshRequest(request.Body)
	if err != nil {
		return nil, err
	}
	if !inventoryIDForm(*request.Body.InventoryID) {
		return nil, invalidMember("inventory_id", "is not an inventory's ID")
	}

	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if err := ops.storageExists(ctx, request.Storage, id); err != nil {
		return nil, err
	}
	path := request.Params.Path
	if !storagepath.Valid(id, path) {
		return nil, invalidPath(path)
	}
	if path == "" {
		return nil, invalidMember("path", "is the root, which is listed whole (createInventory)")
	}
	inUse, err := ops.backend.Refresher.UnregisteredRefreshInventory(ctx, id, path)
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	}
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	if err := storage.CheckNamedMembers(id, refresh, inUse != nil); err != nil {
		return nil, err
	}

	named, err := ops.namedListing(ctx, request.Storage, id, path, *request.Body.InventoryID)
	if err != nil {
		return nil, err
	}
	requireFull := refresh.RequireFull != nil && *refresh.RequireFull
	result, err := ops.backend.Refresher.RefreshNamed(ctx, id, path, named, requireFull)
	switch {
	case errors.Is(err, storage.ErrPathRecordNotFound):
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	case errors.Is(err, storage.ErrInventoryNotFound):
		return nil, inventoryNotFound(*request.Body.InventoryID)
	case err != nil:
		return nil, domainError(err, request.Storage)
	}

	refreshed, err := ops.readPath(ctx, request.Storage, id, path)
	if err != nil {
		return nil, err
	}
	if refreshed == nil {
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	}
	return apiv1.RefreshPath200JSONResponse(refreshResult(id, path, refreshed, result)), nil
}

// namedListing finds the inventory member names, after settling its
// listing when no process carries it any more, so that a listing that
// stopped is read as what settlement makes it, and checks it for path
// (storage.CheckNamed). It answers the inventory with its listing's
// place.
func (ops *operations) namedListing(ctx context.Context, storageParam string, id extid.StorageID, path, member string) (storage.NamedListing, error) {
	inventoryID, err := extid.ParseInventoryID(member)
	if err != nil {
		return storage.NamedListing{}, inventoryNotFound(member)
	}

	var usable storage.UsableInventory
	_, err = ops.readSettled(ctx, storage.SettledByWrite, func() ([]storage.InventoryRecord, error) {
		var err error
		usable, err = ops.backend.Store.UsableInventory(ctx, inventoryID.Payload)
		return []storage.InventoryRecord{usable.Record}, err
	})
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return storage.NamedListing{}, inventoryNotFound(member)
	}
	if err != nil {
		return storage.NamedListing{}, domainError(err, storageParam)
	}
	if err := storage.CheckNamed(id, path, usable.Record); err != nil {
		return storage.NamedListing{}, err
	}

	location, err := inventoryLocation(usable.Record, ops.backend.ListingHome)
	if err != nil {
		return storage.NamedListing{}, err
	}
	return storage.NamedListing{Inventory: usable, Location: location}, nil
}

// inventoryIDForm reports whether value is an inventory's ID, in either
// letter case.
func inventoryIDForm(value string) bool {
	_, err := extid.ParseInventoryID(value)
	return err == nil
}
