// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// createFilesystem adds the Filesystem that is the mount holding the
// request's folder, or finds it recorded, and registers the folder in it
// with the first observation refresh allows; the Filesystem, added or
// found, that holds the record's home gets Varve's own paths. The
// registration of those paths is repeatable, and runs on a repeat too, so
// an add stopped after its commit and before them gets them when it is
// repeated. It answers 201 when the Filesystem was added and 200 when it
// was recorded already.
func (ops *operations) createFilesystem(ctx context.Context, request storage.NewFilesystem, refresh bool, machineParam string) (apiv1.AddStorageResponseObject, error) {
	added, err := ops.backend.Service.AddFilesystem(ctx, request)
	if err != nil {
		return nil, machineError(err, machineParam)
	}
	onRecord := added.Resource.Filesystem != nil && added.Resource.Filesystem.OnRecordMachine
	if onRecord && ops.backend.FilesystemAdded != nil {
		ops.backend.FilesystemAdded(ctx, added.Resource.ID())
		if added.FolderState, err = ops.sameRegistration(ctx, added.Resource.ID(), added.Folder, added.FolderState); err != nil {
			return nil, err
		}
	}
	result, err := ops.filesystemAddResult(ctx, added, onRecord && refresh)
	if err != nil {
		return nil, err
	}

	if added.Created {
		return apiv1.AddStorage201JSONResponse(result), nil
	}
	return apiv1.AddStorage200JSONResponse(result), nil
}

// sameRegistration is path's state as stored now when it is still the
// registration left, by key, so that the answer has what registering
// Varve's own folders wrote on it; otherwise, another call having removed
// or replaced it, it is left. A path left unregistered stays so.
func (ops *operations) sameRegistration(ctx context.Context, id extid.StorageID, path string, left storage.MetadataState) (storage.MetadataState, error) {
	if left.RegistrationKey == 0 {
		return left, nil
	}
	state, err := ops.backend.Store.GetMetadataState(ctx, id.Owner(), path)
	if err != nil {
		return storage.MetadataState{}, domainError(err, id.String())
	}
	if state.RegistrationKey != left.RegistrationKey {
		return left, nil
	}
	return state, nil
}

// filesystemAddResult is the answer to an add: the folder's registration,
// with its first observation when this call registered it and refresh
// allows one; the marker's outcome; and the storage as it is stored after
// both.
func (ops *operations) filesystemAddResult(ctx context.Context, added storage.FilesystemAdded, refresh bool) (apiv1.CreateStorageResult, error) {
	id := added.Resource.ID()
	result := apiv1.CreateStorageResult{Created: added.Created, Marker: markerOutcome(added.Marker)}
	if added.Folder != "" {
		write := storage.PathWrite{Path: added.Folder, Created: added.FolderCreated, Changed: added.FolderCreated, State: added.FolderState, StateRead: true}
		registration, err := ops.writeResult(ctx, id.String(), id, write, refresh, false)
		if err != nil {
			return apiv1.CreateStorageResult{}, err
		}
		result.RegistrationResult = &registration
	}

	resource, err := ops.backend.Store.GetResource(ctx, id)
	if err != nil {
		return apiv1.CreateStorageResult{}, domainError(err, id.String())
	}
	result.Storage, err = ops.backend.storageFromResource(resource)
	if err != nil {
		return apiv1.CreateStorageResult{}, err
	}

	return result, nil
}

// WriteStorageMarker writes a Filesystem's marker at the top of its mount
// when it holds none, or finds the Filesystem's own there, and answers the
// Filesystem, which requires its marker from then on.
func (ops *operations) WriteStorageMarker(ctx context.Context, request apiv1.WriteStorageMarkerRequestObject) (apiv1.WriteStorageMarkerResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	force := request.Body != nil && request.Body.Force != nil && *request.Body.Force

	resource, write, err := ops.backend.Service.WriteStorageMarker(ctx, storage.ParseStorageRef(request.Storage), force)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	stored, err := ops.backend.storageFromResource(resource)
	if err != nil {
		return nil, err
	}

	return apiv1.WriteStorageMarker200JSONResponse{Storage: stored, Marker: *markerOutcome(&write)}, nil
}

// markerOutcome is what a call did with a marker, as the wire says it; nil
// when nothing was asked of it.
func markerOutcome(write *storage.MarkerWrite) *apiv1.MarkerOutcome {
	if write == nil {
		return nil
	}

	outcome := &apiv1.MarkerOutcome{Path: write.Path, Outcome: apiv1.MarkerOutcomeOutcome(write.Outcome)}
	if write.Err != nil {
		failure := errorBody(write.Err)
		outcome.Error = &failure
	}

	return outcome
}
