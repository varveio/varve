// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// RemoveStorage removes a Filesystem or a Bucket from the record in one
// transaction, in which the storage is found by its ID or slug, and
// answers the storage as it was and a count of what went with it. Each
// stopped listing of that storage is settled before removal. After the
// commit, managed inventory files and the storage's drop-offs are removed.
// A cleanup failure is logged and the answer is still a success.
func (ops *operations) RemoveStorage(ctx context.Context, request apiv1.RemoveStorageRequestObject) (apiv1.RemoveStorageResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	force := request.Params.Force != nil && *request.Params.Force
	if err := ops.settleStoppedOf(ctx, request.Storage); err != nil {
		return nil, err
	}

	removal, err := ops.backend.Service.RemoveStorage(ctx, storage.ParseStorageRef(request.Storage), ops.backend.Home, force)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	cleanupErr := removal.CleanupError
	if ops.backend.DropOffs != nil {
		// The storage is gone whatever comes of the request.
		cleanupErr = errors.Join(cleanupErr, ops.backend.DropOffs.RemoveStorage(context.WithoutCancel(ctx), removal.Resource.ID()))
	}
	logCleanupError(ctx, "storage_id", removal.Resource.ID().String(), cleanupErr)

	removed, err := ops.backend.storageFromResource(removal.Resource)
	if err != nil {
		return nil, err
	}

	return apiv1.RemoveStorage200JSONResponse{
		Storage:                   removed,
		PathCount:                 removal.PathCount,
		InventoryCount:            removal.InventoryCount,
		InPlaceInventoryLocations: removal.ExternalInventoryLocations,
		MarkerPath:                removal.MarkerPath,
	}, nil
}

// settleStoppedOf settles the active managed inventory of the storage
// param names when no process carries its listing any more, and no other
// inventory: it reads only that storage's active inventory, so another
// storage's row cannot fail the removal. A param that names no storage,
// or that cannot be resolved, settles nothing: the removal answers it.
func (ops *operations) settleStoppedOf(ctx context.Context, param string) error {
	if ops.backend.Lister == nil {
		return nil
	}
	id, err := ops.resolveStorage(ctx, param)
	if err != nil {
		return nil
	}

	_, err = ops.backend.Lister.ReadSettled(ctx, func() ([]storage.InventoryRecord, error) {
		record, found, err := ops.backend.Store.ActiveInventory(ctx, id)
		if err != nil || !found {
			return nil, err
		}
		return []storage.InventoryRecord{record}, nil
	})
	return domainError(err, "")
}
