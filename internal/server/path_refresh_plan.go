// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// BeginPathRefresh begins a refresh of a path that the client reads
// (api/v1/spec/api/beginPathRefresh.md). The plan token signs what the plan
// holds, including any offered inventory base.
func (ops *operations) BeginPathRefresh(ctx context.Context, request apiv1.BeginPathRefreshRequestObject) (apiv1.BeginPathRefreshResponseObject, error) {
	id, err := ops.clientRefreshTarget(ctx, request.Storage, request.Params.Path)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path
	includeBase := request.Params.IncludeInventoryBase == nil || *request.Params.IncludeInventoryBase

	plan, base, err := ops.backend.Refresher.BeginPathRefresh(ctx, id, path, includeBase)
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return nil, ops.notRegistered(ctx, request.Storage, id, path)
	}
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}

	claim := planClaim{
		Version:     planClaimVersion,
		Nonce:       newPlanNonce(),
		StorageID:   id.String(),
		Path:        path,
		BeganAt:     plan.BeganAt,
		ExpiresAt:   plan.BeganAt.Add(planLifetime),
		PathsSHA256: pathsDigest(plan.Paths),
		Registered:  plan.Registered,
	}
	var wireBase *apiv1.PathRefreshInventoryBase
	if base != nil {
		invID := extid.NewInventoryID(base.InventoryID).String()
		claim.InventoryBase = &planInventoryBase{
			InventoryID:    invID,
			ManifestSHA256: base.ManifestSHA256,
		}
		wireBase = &apiv1.PathRefreshInventoryBase{
			InventoryID:     invID,
			ManifestDigest:  storage.ManifestDigest(base.ManifestSHA256),
			Manifest:        base.Manifest,
			BaseListsFolder: base.BaseListsFolder,
		}
	}
	token, err := ops.plans.sign(claim)
	if err != nil {
		return nil, err
	}
	return apiv1.BeginPathRefresh200JSONResponse{
		Target:        apiv1.StoragePath{StorageID: id.String(), Path: path},
		StartedAt:     timestamp(claim.BeganAt),
		ExpiresAt:     timestamp(claim.ExpiresAt),
		Paths:         plan.Paths,
		Registered:    plan.Registered,
		InventoryBase: wireBase,
		PlanToken:     token,
	}, nil
}

// CompletePathRefresh completes a refresh of a path that the client read
// with its observations and optional drop-off patch
// (api/v1/spec/api/completePathRefresh.md). The answer is refreshPath's.
//
// It holds the plan while publishing and gives it back only when the read was
// certainly not published, including on refusal or panic before the store call
// (storage.PublicationState). A read that may have been published keeps the
// plan spent so retrying cannot publish it twice.
func (ops *operations) CompletePathRefresh(ctx context.Context, request apiv1.CompletePathRefreshRequestObject) (apiv1.CompletePathRefreshResponseObject, error) {
	body := *request.Body

	// C1: handle and patch_manifest_digest must be given together or omitted.
	var patchDigest string
	switch {
	case body.Handle != nil && body.PatchManifestDigest == nil:
		return nil, invalidMember("patch_manifest_digest", `is required with "handle"`)
	case body.Handle == nil && body.PatchManifestDigest != nil:
		return nil, invalidMember("handle", `is required with "patch_manifest_digest"`)
	case body.Handle != nil:
		if err := checkHandle(*body.Handle); err != nil {
			return nil, err
		}
		var err error
		if patchDigest, err = parseManifestDigest("patch_manifest_digest", *body.PatchManifestDigest); err != nil {
			return nil, err
		}
		if ops.backend.DropOffs == nil {
			return nil, errNotImplemented
		}
	}

	// C2: storage and path.
	id, err := ops.clientRefreshTarget(ctx, request.Storage, request.Params.Path)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path

	// C3: plan_token form, handler signature, storage/path, and paths list.
	claim, mac, err := ops.openPlan(id, &path, body.PlanToken)
	if err != nil {
		return nil, err
	}
	switch {
	case claim.StorageID != id.String() || claim.Path != path:
		return nil, invalidMember("plan_token", "was made for another path")
	case claim.PathsSHA256 != pathsDigest(body.Paths):
		return nil, invalidMember("paths", "are not the paths of the refresh plan")
	}

	// C4: expiry and single-use table.
	var undo func()
	if err := ops.checkPlanUse(ctx, id, request.Storage, claim, func() error {
		var useErr error
		undo, useErr = ops.planUses.Use(ctx, PlanUse{ID: mac, ExpiresAt: claim.ExpiresAt})
		return useErr
	}); err != nil {
		return nil, err
	}

	var pubState storage.PublicationState
	defer func() {
		if pubState == storage.PublicationNotPublished {
			undo()
		}
	}()

	plan := storage.PathRefreshPlan{
		BeganAt:    claim.BeganAt,
		Paths:      body.Paths,
		Registered: claim.Registered,
	}
	if claim.InventoryBase != nil {
		parsedID, parseErr := extid.ParseInventoryID(claim.InventoryBase.InventoryID)
		if parseErr != nil {
			return nil, errNotAPlan
		}
		plan.InventoryBase = &storage.InventoryVersion{
			InventoryID:    parsedID.Payload,
			ManifestSHA256: claim.InventoryBase.ManifestSHA256,
		}
	}

	refresh := storage.ClientRefresh{
		Plan:                  plan,
		Results:               make([]storage.ClientPathResult, len(body.Results)),
		RequireFull:           body.RequireFull != nil && *body.RequireFull,
		AllowNewRegistrations: body.AllowNewRegistrations != nil && *body.AllowNewRegistrations,
	}
	switch {
	case body.StorageEmpty != nil && *body.StorageEmpty:
		refresh.StorageEmpty = &storage.EmptyStorage{Unread: body.UnreadPath}
	case body.UnreadPath != nil:
		return nil, invalidMember("unread_path", "goes with storage_empty alone")
	}
	for index, result := range body.Results {
		refresh.Results[index] = clientPathResult(result)
	}
	if body.Handle != nil {
		refresh.Patch = &storage.ClientPatchDropOff{
			DropOffs:        ops.backend.DropOffs,
			Handle:          *body.Handle,
			ManifestSHA256:  patchDigest,
			PlanTokenDigest: planTokenDigest(mac),
		}
	}

	outcome, err := ops.backend.Refresher.CompletePathRefresh(ctx, id, path, refresh, &pubState)
	if outcome.Cleanup != nil {
		requestLogger(ctx).ErrorContext(ctx, "drop-off not ended after path refresh", "storage_id", id.String(), "error", outcome.Cleanup.Error())
	}
	if err != nil {
		if ctx.Err() == nil && isContextError(err) && !errors.Is(err, storage.ErrPathRecordNotFound) {
			// The request did not end: the context error came from the store or
			// host, not the caller.
			return nil, detachedError(err, request.Storage)
		}
		if body.Handle != nil && outcome.State != storage.PublicationNotPublished {
			// Publication already ran detached from client cancellation.
			return nil, detachedError(err, request.Storage)
		}
		_, err = ops.refreshAnswer(ctx, request.Storage, id, path, outcome.Result, err)
		return nil, err
	}
	answerCtx := ctx
	if body.Handle != nil {
		answerCtx = context.WithoutCancel(ctx)
	}
	answer, err := ops.refreshAnswer(answerCtx, request.Storage, id, path, outcome.Result, nil)
	if err != nil {
		return nil, err
	}
	return apiv1.CompletePathRefresh200JSONResponse(answer), nil
}

// openPlan verifies token with this handler's key and maps errPlanUnknown to
// PATH_REFRESH_CONFLICT (with path null when path is nil, as in reserveDropOff).
func (ops *operations) openPlan(id extid.StorageID, path *string, token string) (planClaim, planMAC, error) {
	claim, mac, err := ops.plans.open(token)
	if errors.Is(err, errPlanUnknown) {
		if path != nil {
			return planClaim{}, planMAC{}, storage.PathRefreshConflict(id, *path, storage.ReasonPlanUnknown)
		}
		return planClaim{}, planMAC{}, storage.PathRefreshConflictAtStorage(id, nil, storage.ReasonPlanUnknown,
			"this server does not know that refresh plan; refresh the path again")
	}
	return claim, mac, err
}

// checkPlanUse checks that claim has not expired and runs check against the
// single-use table (Check for reserveDropOff, Use for completePathRefresh),
// mapping plan-use and context failures to the contract errors.
func (ops *operations) checkPlanUse(ctx context.Context, id extid.StorageID, storageParam string, claim planClaim, check func() error) error {
	if !ops.backend.Refresher.Now().Before(claim.ExpiresAt) {
		return storage.PathRefreshConflict(id, claim.Path, storage.ReasonPlanExpired)
	}
	err := check()
	switch {
	case errors.Is(err, ErrPlanUsed):
		return storage.PathRefreshConflict(id, claim.Path, storage.ReasonPlanUsed)
	case errors.Is(err, ErrPlanEnded):
		return storage.PathRefreshConflictSaying(id, claim.Path, storage.ReasonPlanExpired,
			"the server ended the refresh plan before its expires_at, as it holds as many used plans as it keeps; refresh the path again")
	case err != nil && ctx.Err() == nil:
		return detachedError(err, storageParam)
	case err != nil:
		return canceled(ctx.Err())
	}
	return nil
}

// clientRefreshTarget is the storage a client's path refresh names, which
// exists, with its path checked for its storage's kind.
func (ops *operations) clientRefreshTarget(ctx context.Context, storageParam, path string) (extid.StorageID, error) {
	if !ops.servesPaths() || ops.backend.Refresher == nil {
		return extid.StorageID{}, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, storageParam)
	if err != nil {
		return extid.StorageID{}, err
	}
	if err := ops.storageExists(ctx, storageParam, id); err != nil {
		return extid.StorageID{}, err
	}
	if !storagepath.Valid(id, path) {
		return extid.StorageID{}, invalidPath(path)
	}
	return id, nil
}

func clientPathResult(result apiv1.PathReadResult) storage.ClientPathResult {
	client := storage.ClientPathResult{
		Path:     result.Path,
		Reached:  result.Reached,
		Blocked:  result.Blocked != nil && *result.Blocked,
		Unwalked: result.Unwalked != nil && *result.Unwalked,
	}
	found := result.Observation
	if found == nil {
		return client
	}

	observed := &storage.ClientObservation{
		Kind:              observation.Kind(found.Kind),
		Coverage:          observation.Coverage(found.Coverage),
		UnreadEntriesOnly: found.UnreadEntriesOnly,
	}
	if entry := found.Entry; entry != nil {
		observed.Entry = &storage.ExactRecord{SizeBytes: entry.SizeBytes, AllocatedBytes: entry.AllocatedBytes, ModifiedAt: wireTime(entry.LastModifiedAt)}
	}
	if subtree := found.Subtree; subtree != nil {
		observed.Subtree = &storage.StatsRecord{
			Count:          subtree.FileCount,
			SizeBytes:      subtree.SizeBytes,
			AllocatedBytes: subtree.AllocatedBytes,
			ModifiedAt:     wireTime(subtree.LastModifiedAt),
			LeftOut:        storage.LeftOut{UnsizedFiles: subtree.UnsizedFiles, UnmeasuredEntries: subtree.UnmeasuredEntries},
		}
	}
	if exclusions := found.Exclusions; exclusions != nil {
		observed.Exclusions = &observation.Exclusions{
			PermissionDenied: exclusions.PermissionDenied,
			NestedMount:      exclusions.NestedMount,
			Symlink:          exclusions.Symlink,
			Budget:           exclusions.OverBudget,
			IOError:          exclusions.IoError,
		}
	}
	client.Observation = observed
	return client
}

func wireTime(at *apiv1.Timestamp) *time.Time {
	if at == nil {
		return nil
	}
	value := at.Time
	return &value
}
