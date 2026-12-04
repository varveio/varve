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

// UnregisterPath unregisters one path: its row goes, with what belongs to that
// row alone, and nothing in the storage is touched. The answer is the path
// as it was just before.
func (ops *operations) UnregisterPath(ctx context.Context, request apiv1.UnregisterPathRequestObject) (apiv1.UnregisterPathResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path
	if !storagepath.Valid(id, path) {
		return nil, invalidPath(path)
	}

	named := namedStorage(request.Storage, id)
	force := request.Params.Force != nil && *request.Params.Force

	// The answer is built inside the delete's transaction, so a path the
	// contract cannot answer stays registered.
	var removed apiv1.Path
	err = ops.backend.Service.UnregisterPath(ctx, named, path, force, func(state storage.MetadataState) error {
		var err error
		removed, err = pathFromRecord(*state.Registration, state.Tags)
		return err
	})
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	}
	if err != nil {
		return nil, domainError(err, request.Storage)
	}

	return apiv1.UnregisterPath200JSONResponse(removed), nil
}

// namedStorage is the storage a request named by param, with the slug it
// gave, so a write acts only while that slug still names the storage.
func namedStorage(param string, id extid.StorageID) storage.NamedStorage {
	named := storage.NamedStorage{ID: id}
	if _, err := extid.ParseStorageID(param); err != nil {
		named.Slug = param
	}

	return named
}
