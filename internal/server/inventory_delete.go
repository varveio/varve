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

// DeleteInventory deletes one inventory and answers it as it was just
// before. The deleter settles that inventory first when its listing has
// stopped, then refuses it when it is active or in use. After the commit
// the answer is made, from the folder as it was, and then what Varve's
// lister wrote for a managed inventory is removed; the contract says
// nothing of a removal that fails, so the deletion still answers success
// and the failure is logged (logCleanupError).
func (ops *operations) DeleteInventory(ctx context.Context, request apiv1.DeleteInventoryRequestObject) (apiv1.DeleteInventoryResponseObject, error) {
	if ops.backend.InventoryDeleter == nil {
		return nil, errNotImplemented
	}
	id, err := extid.ParseInventoryID(request.Inventory)
	if err != nil {
		return nil, inventoryNotFound(request.Inventory)
	}

	deletion, err := ops.backend.InventoryDeleter.Delete(ctx, id.Payload)
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return nil, inventoryNotFound(request.Inventory)
	}
	if err != nil {
		return nil, domainError(err, "")
	}

	inventory, err := inventoryWire(deletion.Inventory, ops.backend.managedHome(), !ops.backend.ReadOnly)
	logCleanupError(ctx, "inventory_id", request.Inventory, deletion.RemoveFiles(ctx))
	if err != nil {
		return nil, err
	}
	return apiv1.DeleteInventory200JSONResponse(inventory), nil
}

// logCleanupError logs, with a request ID of its own, why what Varve's
// lister wrote was not all removed after a deletion committed: the
// deletion is answered as a success, and what is left is for a person to
// remove. It logs to the logger of the handler serving ctx's request. A
// nil err logs nothing.
func logCleanupError(ctx context.Context, key, id string, err error) {
	if err == nil {
		return
	}
	requestLogger(ctx).ErrorContext(ctx, "listing files not all removed after the deletion", "request_id", newRequestID(), key, id, "error", err.Error())
}
