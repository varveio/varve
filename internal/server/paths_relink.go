// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/wire"
)

// RelinkPath moves the record of a registered path, and of those under it,
// to another path of its storage, and answers each path moved as it is
// stored now. Nothing in the storage is read but the look a new path gets.
func (ops *operations) RelinkPath(ctx context.Context, request apiv1.RelinkPathRequestObject) (apiv1.RelinkPathResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path
	if !storagepath.Valid(id, path) {
		return nil, invalidPath(path)
	}

	moved, err := ops.backend.Service.RelinkPath(ctx, namedStorage(request.Storage, id), path, request.Body.ToPath)
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	}
	if err != nil {
		return nil, domainError(err, request.Storage)
	}

	result := apiv1.RelinkResult{Paths: make([]apiv1.RelinkedPath, 0, len(moved))}
	for _, path := range moved {
		registration, err := pathFromRecord(*path.State.Registration, path.State.Tags)
		if err != nil {
			return nil, err
		}
		result.Paths = append(result.Paths, apiv1.RelinkedPath{FromPath: path.From, Registration: &registration})
	}

	return apiv1.RelinkPath200JSONResponse(result), nil
}

// checkRelinkBody refuses a relink body that is not an object whose one
// member is to_path, a string, before the storage is looked up. A body
// that is null is at fault as a whole, so its refusal names no member.
func checkRelinkBody(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return apierr.New(apierr.CodeInvalidRequest, "the body must be an object, not null", nil)
	}

	var body struct {
		ToPath wire.Field[string] `json:"to_path"`
	}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return err
	}

	switch {
	case !body.ToPath.Set:
		return invalidMember("to_path", "is required")
	case body.ToPath.Null:
		return invalidMember("to_path", "must be a string, not null")
	}
	return nil
}
