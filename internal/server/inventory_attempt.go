// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// CancelInventory asks the listing of an inventory to stop and answers it
// canceling, or as it is when it is not pending or running, settled first
// when no process carries its listing any more.
func (ops *operations) CancelInventory(ctx context.Context, request apiv1.CancelInventoryRequestObject) (apiv1.CancelInventoryResponseObject, error) {
	result, err := ops.inventoryAttempt(ctx, request.Inventory, (*storage.InventoryLister).Cancel)
	if err != nil {
		return nil, err
	}
	return apiv1.CancelInventory200JSONResponse(result), nil
}

// ResumeInventory starts the next attempt of an interrupted inventory and
// answers it pending, with the contract's checks in its order.
func (ops *operations) ResumeInventory(ctx context.Context, request apiv1.ResumeInventoryRequestObject) (apiv1.ResumeInventoryResponseObject, error) {
	result, err := ops.inventoryAttempt(ctx, request.Inventory, (*storage.InventoryLister).Resume)
	if err != nil {
		return nil, err
	}
	return apiv1.ResumeInventory200JSONResponse(result), nil
}

// inventoryAttempt applies change, Cancel or Resume, to the inventory the
// parameter names; one it does not name is INVENTORY_NOT_FOUND.
func (ops *operations) inventoryAttempt(ctx context.Context, param string, change func(*storage.InventoryLister, context.Context, extid.Payload) (storage.InventoryChange, error)) (apiv1.InventoryChangeResult, error) {
	if !ops.servesInventories() || ops.backend.Lister == nil {
		return apiv1.InventoryChangeResult{}, errNotImplemented
	}
	id, err := extid.ParseInventoryID(param)
	if err != nil {
		return apiv1.InventoryChangeResult{}, inventoryNotFound(param)
	}

	result, err := change(ops.backend.Lister, ctx, id.Payload)
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return apiv1.InventoryChangeResult{}, inventoryNotFound(param)
	}
	if err != nil {
		return apiv1.InventoryChangeResult{}, domainError(err, "")
	}
	inventory, err := inventoryWire(ops.withInventoryDetails(ctx, result.Inventory), ops.backend.managedHome(), !ops.backend.ReadOnly)
	if err != nil {
		return apiv1.InventoryChangeResult{}, err
	}
	return apiv1.InventoryChangeResult{Inventory: inventory, Changed: result.Changed}, nil
}
