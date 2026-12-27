// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/wire"
)

// GetPath answers one registered path, read from the record, and from the
// inventory in use for a Bucket key that may name its key prefix
// (readResolved). An automatic registration is answered as a folder that
// is not registered unless the request includes them.
func (ops *operations) GetPath(ctx context.Context, request apiv1.GetPathRequestObject) (apiv1.GetPathResponseObject, error) {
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
	exact := request.Params.Exact != nil && *request.Params.Exact
	includeAutomatic := request.Params.IncludeAutomatic != nil && *request.Params.IncludeAutomatic

	var registered *apiv1.Path
	err = ops.readResolved(ctx, id, path, exact, includeAutomatic, func(resolved string) (_ *extid.Payload, err error) {
		path = resolved
		registered, err = ops.readPath(ctx, request.Storage, id, path)
		return nil, err
	})
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}
	if registered == nil || !includeAutomatic && automaticRegistration(registered) {
		return nil, ops.pathNotRegistered(ctx, request.Storage, id, path, fmt.Sprintf("%s is not registered in %s", path, request.Storage), false)
	}

	return apiv1.GetPath200JSONResponse(*registered), nil
}

// UpdatePath applies one JSON Merge Patch to a path in one transaction. A
// patch that sets something on a path that is not registered registers it,
// and the path then gets its first observation as createPath gives one; a
// patch that only removes writes nothing there and answers a null
// registration.
func (ops *operations) UpdatePath(ctx context.Context, request apiv1.UpdatePathRequestObject) (apiv1.UpdatePathResponseObject, error) {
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
	if request.Params.Anonymous != nil && id.Type == extid.Filesystem {
		return nil, invalidParameter("anonymous", "only a Bucket is read with or without credentials")
	}
	path := request.Params.Path
	if !storagepath.Valid(id, path) {
		return nil, invalidPath(path)
	}

	body := *request.Body
	write, err := ops.backend.Service.UpdatePath(ctx, id, path, updatePathPatch(body))
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	wantsRefresh := request.Params.Refresh == nil || *request.Params.Refresh
	result, err := ops.writeResult(ctx, request.Storage, id, write, wantsRefresh, request.Params.Anonymous != nil && *request.Params.Anonymous)
	if err != nil {
		return nil, err
	}

	return apiv1.UpdatePath200JSONResponse(result), nil
}

// RegisterPath registers a path with what the request writes on it, then
// observes a new path by default and a repeat only on explicit refresh.
// The write is committed before the reading and stands if it fails.
func (ops *operations) RegisterPath(ctx context.Context, request apiv1.RegisterPathRequestObject) (apiv1.RegisterPathResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	body := *request.Body
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if body.Anonymous != nil && id.Type == extid.Filesystem {
		return nil, invalidParameter("anonymous", "only a Bucket is read with or without credentials")
	}
	if !storagepath.Valid(id, body.Path) {
		return nil, invalidPath(body.Path)
	}
	write, err := ops.backend.Service.CreatePath(ctx, id, body.Path, pathPatch(body.Description, body.Tags, body.Attributes))
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	explicitRefresh := body.Refresh != nil && *body.Refresh
	wantsRefresh := explicitRefresh || (write.Created && body.Refresh == nil)
	replace := !write.Created && explicitRefresh
	result, err := ops.pathWriteResult(ctx, request.Storage, id, write, wantsRefresh, replace, body.Anonymous != nil && *body.Anonymous)
	if err != nil {
		return nil, err
	}
	if result.Registration == nil {
		return nil, apierr.New(apierr.CodeInternal, "the path is not registered after its registration", nil)
	}

	if write.Created {
		return apiv1.RegisterPath201JSONResponse(result), nil
	}
	return apiv1.RegisterPath200JSONResponse(result), nil
}

// readAttempts bounds how many times readResolved reads a path whose
// meaning keeps changing under the read.
const readAttempts = 3

// readResolved runs read, a read operation, for the path it answers for
// when it is given path (explore.Service.ResolvePath), or for path as given
// with exact; read returns the inventory its answer names, nil for none.
// An automatic registration decides the path only with includeAutomatic.
// Where the inventory in use decided the path, it then checks that the
// path still means what it did (explore.Service.Holds), which costs a read
// of the record where nothing else was put in use, and a lookup where
// something was. Where the path's meaning changed, the read may have
// answered for the wrong one, and it decides and reads again, at most
// readAttempts times. A version published under the read that leaves the
// path's meaning as it was costs that lookup and no second read. A
// resolution that is not conclusive keeps the answer out of the answer
// cache. Errors are returned as the domain has them.
func (ops *operations) readResolved(ctx context.Context, id extid.StorageID, path string, exact, includeAutomatic bool, read func(path string) (*extid.Payload, error)) error {
	if exact {
		_, err := read(path)
		return err
	}
	admit := admitOf(ctx)
	for attempt := 1; ; attempt++ {
		resolution, err := ops.backend.Explore.ResolvePath(ctx, id, path, includeAutomatic, admit)
		if err != nil {
			return err
		}
		if !resolution.Conclusive {
			keepNoAnswer(ctx)
		}

		answered, readErr := read(resolution.Path)
		if ctx.Err() != nil || !resolution.Consulted() {
			return readErr
		}
		held, err := ops.backend.Explore.Holds(ctx, id, resolution, answered, admit)
		switch {
		case err != nil:
			return err
		case held:
			return readErr
		case attempt == readAttempts:
			return apierr.New(apierr.CodeUnavailable, "the path's registrations or the inventory in use changed while it was read; try again", nil)
		}
	}
}

// scanAdmitKey carries, in a read-only server's request context, the turn
// of its reads of inventories (scanGate) that an operation takes only
// where it reads an inventory to decide a path (getPath).
type scanAdmitKey struct{}

// admitOf is the turn ctx carries (scanAdmitKey), or the turn of an
// operation that takes its own among the reads of inventories
// (inventoryReadGate), nil for none: deciding a path without its
// final slash takes a turn where it reads, under the same rule.
func admitOf(ctx context.Context) storage.Admission {
	if admit, ok := ctx.Value(scanAdmitKey{}).(storage.Admission); ok {
		return admit
	}
	if gate := inventoryReadGate(ctx); gate != nil {
		return gate
	}
	return nil
}

// servesPaths reports whether the handler has the domain and record the
// path operations need.
func (ops *operations) servesPaths() bool {
	return ops.backend.Service != nil && ops.backend.Store != nil
}

// servesExplore reports whether the handler has the explore service and
// record that read-only browsing, usage reports, patterns and public-bucket
// operations need.
func (ops *operations) servesExplore() bool {
	return ops.backend.Explore != nil && ops.backend.Store != nil
}

// resolveStorage finds the Filesystem or Bucket a route names by its ID or
// its slug. An ID is not looked up here: the read or write that follows
// reports a storage that does not exist.
func (ops *operations) resolveStorage(ctx context.Context, param string) (extid.StorageID, error) {
	if id, err := extid.ParseStorageID(param); err == nil {
		return id, nil
	}

	filesystem, err := ops.backend.Store.GetFilesystemBySlug(ctx, param)
	if err == nil {
		return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: filesystem.ID}}, nil
	}
	if !errors.Is(err, storage.ErrFilesystemNotFound) {
		return extid.StorageID{}, domainError(err, param)
	}
	bucket, err := ops.backend.Store.GetBucketBySlug(ctx, param)
	if err != nil {
		return extid.StorageID{}, domainError(err, param)
	}

	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}, nil
}

// readPath reads a registered path in one snapshot; nil is a path that is
// not registered.
func (ops *operations) readPath(ctx context.Context, storageParam string, id extid.StorageID, path string) (*apiv1.Path, error) {
	state, err := ops.backend.Store.GetMetadataState(ctx, id.Owner(), path)
	if err != nil {
		return nil, domainError(err, storageParam)
	}
	if state.Registration == nil {
		return nil, nil
	}

	registered, err := pathFromRecord(*state.Registration, state.Tags)
	if err != nil {
		return nil, err
	}
	return &registered, nil
}

// notRegistered is PATH_NOT_REGISTERED for path as an operation that takes
// it exactly was given it, naming the nearest registered path above it and
// the key prefix a read would have answered for (pathNotRegistered). The
// root is always registered, so a path that is not has one.
func (ops *operations) notRegistered(ctx context.Context, storageParam string, id extid.StorageID, path string) error {
	return ops.pathNotRegistered(ctx, storageParam, id, path, fmt.Sprintf("%s is not registered in %s", path, storageParam), true)
}

// pathNotRegistered is PATH_NOT_REGISTERED for path with message, naming
// the nearest registered path above it. With folder, it names in
// folder_path the key prefix path+"/" where a read given path would answer
// for it (explore.Service.ResolvePath), so that a client can name it
// itself; a resolution that fails names none.
func (ops *operations) pathNotRegistered(ctx context.Context, storageParam string, id extid.StorageID, path, message string, folder bool) error {
	nearest, err := ops.backend.Store.NearestRegisteredAncestor(ctx, id.Owner(), path)
	if err != nil {
		return domainError(err, storageParam)
	}

	details := map[string]any{
		"storage_id":              id.String(),
		"path":                    path,
		"nearest_registered_path": nearest,
	}
	if folder {
		resolution, err := ops.backend.Explore.ResolvePath(ctx, id, path, false, admitOf(ctx))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domainError(ctxErr, storageParam)
		}
		if err == nil && resolution.Path != path {
			details["folder_path"] = resolution.Path
		}
		if err != nil || !resolution.Conclusive {
			keepNoAnswer(ctx)
		}
	}

	return apierr.New(apierr.CodePathNotRegistered, message, details)
}

// automaticRegistration reports whether path was registered by an
// inventory analysis's rules, not by a request (Path.registration_method).
func automaticRegistration(path *apiv1.Path) bool {
	return path.RegistrationMethod != "" && path.RegistrationMethod != string(storage.RegisteredManually)
}

// pathPatch is the domain's patch for the members a createPath or
// batch item body writes. The domain checks every key and value.
func pathPatch(description wire.Field[string], tags wire.Field[map[string]*string], attributes wire.Field[map[string]any]) storage.PathPatch {
	patch := storage.PathPatch{
		RemoveDescription: description.Null,
		Tags:              tags.Value,
		RemoveTags:        tags.Null,
		Attributes:        attributes.Value,
		RemoveAttributes:  attributes.Null,
	}
	if description.Set && !description.Null {
		patch.Description = &description.Value
	}

	return patch
}

// updatePathPatch is the domain's patch for an updatePath body, including
// string-set attribute mutations.
func updatePathPatch(body apiv1.PathPatch) storage.PathPatch {
	patch := pathPatch(body.Description, body.Tags, body.Attributes)
	if body.AddAttributes != nil {
		patch.AddAttributes = *body.AddAttributes
	}
	if body.RemoveAttributeValues != nil {
		patch.RemoveAttributeValues = *body.RemoveAttributeValues
	}

	return patch
}

// writeResult is what a write of a path did, with the state its write
// left. A path the write registered first gets its first observation when
// wanted, and the registration answered has the observation that call
// published, whatever another call has written or removed since. A null
// registration is a path the write did not register.
func (ops *operations) writeResult(ctx context.Context, storageParam string, id extid.StorageID, write storage.PathWrite, wantsRefresh, anonymous bool) (apiv1.PathWriteResult, error) {
	return ops.pathWriteResult(ctx, storageParam, id, write, write.Created && wantsRefresh, false, anonymous)
}

func (ops *operations) pathWriteResult(ctx context.Context, storageParam string, id extid.StorageID, write storage.PathWrite, wanted, replace, anonymous bool) (apiv1.PathWriteResult, error) {
	observation, observeErr := ops.observeRegistration(ctx, storageParam, id, write, wanted, storage.RegistrationRead{Live: true, Replace: replace, Anonymous: anonymous})
	if err := ctx.Err(); err != nil {
		return apiv1.PathWriteResult{}, domainError(err, storageParam)
	}

	registered, err := ops.writtenPath(ctx, storageParam, id, write)
	if err != nil {
		return apiv1.PathWriteResult{}, err
	}
	refresh := apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeSkipped}
	if registered != nil {
		if observation != nil || (replace && observeErr != nil) {
			registered.Observation = observation
		}
		observeErr = domainErrorWithContext(ctx, observeErr, storageParam)
		refresh = registrationRefresh(ctx, observation, observeErr, storageParam)
	}

	return apiv1.PathWriteResult{
		Registration: registered,
		Created:      write.Created,
		Changed:      write.Changed,
		Refresh:      refresh,
	}, nil
}

// writtenPath is the registration a write left, as its transaction read
// it: nil when it found the path unregistered and left it so, whatever
// another call has written since. A write that did not read it is read as
// stored now. An automatic registration,
// which only a write that removes leaves so, is a folder that is not
// registered: nil.
func (ops *operations) writtenPath(ctx context.Context, storageParam string, id extid.StorageID, write storage.PathWrite) (*apiv1.Path, error) {
	var registered *apiv1.Path
	var err error
	switch {
	case !write.StateRead:
		registered, err = ops.readPath(ctx, storageParam, id, write.Path)
	case write.State.Registration == nil:
		return nil, nil
	default:
		var written apiv1.Path
		written, err = pathFromRecord(*write.State.Registration, write.State.Tags)
		registered = &written
	}
	if err != nil || registered == nil || automaticRegistration(registered) {
		return nil, err
	}
	return registered, nil
}

// observeRegistration reads a path after its registration write commits and
// returns the observation it published, if any. Only inventory activation
// supplies a root observation.
func (ops *operations) observeRegistration(ctx context.Context, storageParam string, id extid.StorageID, write storage.PathWrite, wanted bool, read storage.RegistrationRead) (*apiv1.Observation, error) {
	if !wanted || ops.backend.Observer == nil || write.Path == "" {
		return nil, nil
	}

	record, err := ops.backend.Observer.ObserveRegistration(ctx, id, write.Path, write.State.RegistrationKey, read)
	return ops.publishedObservation(ctx, storageParam, id, write.Path, record, err)
}

// publishedObservation is the observation a first observation published,
// on the wire, or its failure. A registration removed, or removed and made
// again by another call, before it published is PATH_NOT_REGISTERED.
func (ops *operations) publishedObservation(ctx context.Context, storageParam string, id extid.StorageID, path string, record *storage.ObservationRecord, err error) (*apiv1.Observation, error) {
	if errors.Is(err, storage.ErrRegistrationGone) {
		return nil, ops.registrationGone(ctx, storageParam, id, path)
	}
	if err != nil {
		return nil, err
	}
	return observationFromRecord(record)
}

// registrationRefresh says what the first observation did: failed when a
// read was tried and gave no observation, succeeded when this call
// published one, and skipped otherwise, which includes a source that had
// nothing and a read that was not allowed. A failure of the record is
// logged, as the refresh is best effort and the call goes on.
func registrationRefresh(ctx context.Context, observation *apiv1.Observation, observeErr error, storageParam string) apiv1.RegistrationRefresh {
	switch {
	case observeErr != nil:
		mapped := domainErrorWithContext(ctx, observeErr, storageParam)
		logRecordFailure(ctx, mapped)
		failure := errorBody(mapped)
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeFailed, Error: &failure}
	case observation != nil:
		source := observation.Source
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeSucceeded, Source: &source}
	default:
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeSkipped}
	}
}
