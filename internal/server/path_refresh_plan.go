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
// holds.
func (ops *operations) BeginPathRefresh(ctx context.Context, request apiv1.BeginPathRefreshRequestObject) (apiv1.BeginPathRefreshResponseObject, error) {
	id, err := ops.clientRefreshTarget(ctx, request.Storage, request.Params.Path)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path

	plan, err := ops.backend.Refresher.BeginPathRefresh(ctx, id, path)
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
	token, err := ops.plans.sign(claim)
	if err != nil {
		return nil, err
	}
	return apiv1.BeginPathRefresh200JSONResponse{
		Target:     apiv1.StoragePath{StorageID: id.String(), Path: path},
		BeganAt:    timestamp(claim.BeganAt),
		ExpiresAt:  timestamp(claim.ExpiresAt),
		Paths:      plan.Paths,
		Registered: plan.Registered,
		PlanToken:  token,
	}, nil
}

// CompletePathRefresh completes a refresh of a path that the client read
// with its observations (api/v1/spec/api/completePathRefresh.md). The answer
// is refreshPath's.
//
// It holds the plan while publishing and gives it back only when the read was
// certainly not published, including on refusal or panic before the store call
// (storage.PublicationState). A read that may have been published keeps the
// plan spent so retrying cannot publish it twice.
func (ops *operations) CompletePathRefresh(ctx context.Context, request apiv1.CompletePathRefreshRequestObject) (apiv1.CompletePathRefreshResponseObject, error) {
	id, err := ops.clientRefreshTarget(ctx, request.Storage, request.Params.Path)
	if err != nil {
		return nil, err
	}
	path := request.Params.Path
	body := *request.Body

	claim, mac, err := ops.plans.open(body.PlanToken)
	if err != nil {
		return nil, err
	}
	switch {
	case claim.StorageID != id.String() || claim.Path != path:
		return nil, invalidMember("plan_token", "was made for another path")
	case claim.PathsSHA256 != pathsDigest(body.Paths):
		return nil, invalidMember("paths", "are not the paths of the refresh plan")
	}
	if !ops.backend.Refresher.Now().Before(claim.ExpiresAt) {
		return nil, storage.PathRefreshConflict(id, path, storage.ReasonPlanExpired)
	}

	// A plan completes once: a read published again would be stamped as
	// ended now, over what a later read published.
	undo, err := ops.planUses.Use(ctx, PlanUse{ID: mac, ExpiresAt: claim.ExpiresAt})
	switch {
	case errors.Is(err, ErrPlanUsed):
		return nil, storage.PathRefreshConflict(id, path, storage.ReasonPlanUsed)
	case errors.Is(err, ErrPlanEnded):
		return nil, storage.PathRefreshConflictSaying(id, path, storage.ReasonPlanExpired,
			"the server ended the refresh plan before its expires_at, as it holds as many used plans as it keeps; refresh the path again")
	case err != nil && ctx.Err() == nil:
		return nil, detachedError(err, request.Storage)
	case err != nil:
		return nil, canceled(ctx.Err())
	}

	var pubState storage.PublicationState
	defer func() {
		if pubState == storage.PublicationNotPublished {
			undo()
		}
	}()

	refresh := storage.ClientRefresh{
		Plan:                  storage.PathRefreshPlan{BeganAt: claim.BeganAt, Paths: body.Paths, Registered: claim.Registered},
		Results:               make([]storage.ClientPathResult, len(body.Results)),
		RequireFull:           body.RequireFull != nil && *body.RequireFull,
		AllowNewRegistrations: body.AllowNewRegistrations != nil && *body.AllowNewRegistrations,
	}
	for index, result := range body.Results {
		refresh.Results[index] = clientPathResult(result)
	}

	outcome, err := ops.backend.Refresher.CompletePathRefresh(ctx, id, path, refresh, &pubState)
	if ctx.Err() == nil && isContextError(err) && !errors.Is(err, storage.ErrPathRecordNotFound) {
		// The request did not end: the context error came from the store or
		// host, not the caller.
		return nil, detachedError(err, request.Storage)
	}
	answer, err := ops.refreshAnswer(ctx, request.Storage, id, path, outcome.Result, err)
	if err != nil {
		return nil, err
	}
	return apiv1.CompletePathRefresh200JSONResponse(answer), nil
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
