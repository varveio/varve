// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// RefreshPath reads storage again for a path and the registered
// paths under it, and answers the path as it is stored after the refresh
// with what the read published. The body, the storage and the path are
// checked here, in that order; the domain checks the rest. The root is
// refused: a reading of a whole storage is a listing (CreateInventory).
func (ops *operations) RefreshPath(ctx context.Context, request apiv1.RefreshPathRequestObject) (apiv1.RefreshPathResponseObject, error) {
	if !ops.servesPaths() || ops.backend.Refresher == nil {
		return nil, errNotImplemented
	}
	if request.Body != nil && request.Body.InventoryID != nil {
		return ops.refreshNamed(ctx, request)
	}
	return ops.refreshPath(ctx, request)
}

func (ops *operations) refreshPath(ctx context.Context, request apiv1.RefreshPathRequestObject) (apiv1.RefreshPathResponseObject, error) {
	refresh, err := refreshRequest(request.Body)
	if err != nil {
		return nil, err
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

	result, err := ops.backend.Refresher.RefreshPath(ctx, id, path, refresh)
	answer, err := ops.refreshAnswer(ctx, request.Storage, id, path, result, err)
	if err != nil {
		return nil, err
	}
	return apiv1.RefreshPath200JSONResponse(answer), nil
}

// refreshAnswer is the answer to a refresh of path in the storage id, which
// storageParam named, that published result or was refused with err. The
// path as it is stored now is read in a context the end of the request does
// not stop, since what was published stands whatever comes of the request.
func (ops *operations) refreshAnswer(ctx context.Context, storageParam string, id extid.StorageID, path string, result storage.PathRefreshResult, err error) (apiv1.RefreshResult, error) {
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return apiv1.RefreshResult{}, ops.notRegistered(ctx, storageParam, id, path)
	}
	if err != nil {
		return apiv1.RefreshResult{}, domainErrorWithContext(ctx, err, storageParam)
	}
	if result.Subtree != nil {
		return refreshResult(id, path, nil, result), nil
	}

	ctx = context.WithoutCancel(ctx)
	refreshed, err := ops.readPath(ctx, storageParam, id, path)
	if err != nil {
		return apiv1.RefreshResult{}, err
	}
	if refreshed == nil {
		return apiv1.RefreshResult{}, ops.notRegistered(ctx, storageParam, id, path)
	}
	return refreshResult(id, path, refreshed, result), nil
}

// storageExists is STORAGE_NOT_FOUND for an ID no storage has: a typed ID
// resolves without a lookup, and the storage is checked before the path.
func (ops *operations) storageExists(ctx context.Context, storageParam string, id extid.StorageID) error {
	var err error
	if id.Type == extid.Filesystem {
		_, err = ops.backend.Store.GetFilesystemByID(ctx, id.Payload)
	} else {
		_, err = ops.backend.Store.GetBucketByID(ctx, id.Payload)
	}
	return domainError(err, storageParam)
}

// pathRegistered is PATH_NOT_REGISTERED for a path that has no row. It
// reads the row as the record holds it, so an observation the contract's
// wire cannot carry does not stop the read that replaces it.
func (ops *operations) pathRegistered(ctx context.Context, storageParam string, id extid.StorageID, path string) error {
	_, err := ops.backend.Store.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return ops.notRegistered(ctx, storageParam, id, path)
	}
	return domainError(err, storageParam)
}

// checkRefreshBody refuses a refresh body its decoder refuses and then a
// member that breaks a rule of its schema. It runs before the query is
// bound, so these faults are reported before a fault of the path.
func checkRefreshBody(data []byte) error {
	body, err := decodeAs[apiv1.RefreshPathJSONRequestBody](data)
	if err != nil {
		return err
	}

	if _, err := refreshRequest(&body); err != nil {
		return err
	}
	if body.InventoryID != nil && !inventoryIDForm(*body.InventoryID) {
		return invalidMember("inventory_id", "is not an inventory's ID")
	}
	return nil
}

// refreshRequest checks the members of a refresh body against the rules
// of their schemas; an absent body is an empty one.
func refreshRequest(body *apiv1.RefreshRequest) (storage.PathRefreshRequest, error) {
	if body == nil {
		return storage.PathRefreshRequest{}, nil
	}
	request := storage.PathRefreshRequest{RequireFull: body.RequireFull, MaxEntries: body.MaxEntryCount, Anonymous: body.Anonymous}
	if body.Source != nil {
		if !body.Source.Valid() {
			return storage.PathRefreshRequest{}, invalidMember("source", "must be live or inventory")
		}
		source := storage.EntrySource(*body.Source)
		request.Source = &source
	}
	if body.ExpectedInventoryID != nil {
		typed, err := extid.ParseAs(*body.ExpectedInventoryID, extid.Inventory)
		if err != nil {
			return storage.PathRefreshRequest{}, invalidMember("expected_inventory_id", "is not an inventory's ID")
		}
		request.ExpectedInventoryID = &typed.Payload
	}
	if seconds := body.MaxDurationSeconds; seconds != nil {
		if *seconds < 1 {
			return storage.PathRefreshRequest{}, invalidMember("max_duration_seconds", "must be at least 1")
		}
		duration := time.Duration(min(int64(*seconds), math.MaxInt64/int64(time.Second))) * time.Second
		request.MaxDuration = &duration
	}
	if err := storage.CheckEntryLimit(body.MaxEntryCount); err != nil {
		return storage.PathRefreshRequest{}, err
	}

	return request, nil
}

// refreshResult is the answer of a refresh of path in storage id: the
// path named, its registration as it is stored now, nil for a folder that
// is not registered, and what the read published. For a folder that is
// not registered it gives, beside the new version's figures, the read's
// coverage, unread entries and exclusions of it, and names no path the
// read could not read.
func refreshResult(id extid.StorageID, path string, registration *apiv1.Path, result storage.PathRefreshResult) apiv1.RefreshResult {
	body := apiv1.RefreshResult{
		Target:         apiv1.StoragePath{StorageID: id.String(), Path: path},
		Registration:   registration,
		Source:         apiv1.Source(result.Source),
		ObservedAt:     timestamp(result.ObservedAt),
		UpdatedCount:   result.UpdatedCount,
		UnchangedCount: result.UnchangedCount,
		Unchanged:      make([]apiv1.UnchangedPath, 0, len(result.Unchanged)),
	}
	if result.InventoryID != nil {
		inventory := extid.ID{Type: extid.Inventory, Payload: *result.InventoryID}.String()
		body.InventoryID = &inventory
	}
	if result.ReplacedFullObservedAt != nil {
		replaced := timestamp(*result.ReplacedFullObservedAt)
		body.ReplacedFullObservedAt = &replaced
	}
	if stats := result.Subtree; stats != nil {
		body.Subtree = subtreeFacts(stats)
	}
	if folder := result.FolderRead; folder != nil && registration == nil {
		coverage := apiv1.Coverage(folder.Coverage)
		body.Coverage = &coverage
		if coverage == apiv1.CoverageTruncated {
			body.UnreadEntriesOnly = folder.UnreadEntriesOnly
		}
		body.Exclusions = &apiv1.Exclusions{
			PermissionDenied: folder.PermissionDeniedCount,
			NestedMount:      folder.NestedMountCount,
			Symlink:          folder.SymlinkCount,
			OverBudget:       folder.BudgetCount,
			IoError:          folder.IOErrorCount,
		}
	}
	for _, unchanged := range result.Unchanged {
		body.Unchanged = append(body.Unchanged, apiv1.UnchangedPath{Path: unchanged.Path, Reason: apiv1.UnchangedReason(unchanged.Reason)})
	}
	return body
}
