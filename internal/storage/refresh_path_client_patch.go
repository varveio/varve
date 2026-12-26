// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// defaultPatchAllowance is how long a patch completion has from DropOff.Open
// (end of C8) until the server asks the record to publish (I3).
const defaultPatchAllowance = 30 * time.Minute

// errPatchTimedOut is the context cause when a patch completion exceeds its
// 30-minute allowance before publication begins.
var errPatchTimedOut = errors.New("the refresh patch did not finish in time")

func (service *Refresher) completeWithPatch(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh, setState func(PublicationState)) (ClientRefreshOutcome, error) {
	patchRef := refresh.Patch
	if patchRef.DropOffs == nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, apierr.New(apierr.CodeNotImplemented, "drop-offs are not enabled on this server", nil)
	}

	// C5 (handle & plan binding), C6 (storage & results), C7 (unregistered
	// non-folder), and C8 (commit turn & drop-off lock) in DropOffs.Open order.
	drop, err := patchRef.DropOffs.Open(ctx, DropOffOpening{
		Storage:         id,
		Handle:          patchRef.Handle,
		PlanTokenDigest: patchRef.PlanTokenDigest,
		Check: func(checkCtx context.Context, _ InventoryOrigin) error {
			if err := service.checkClientInputs(checkCtx, id, path, refresh); err != nil {
				return err
			}
			if refresh.Plan.InventoryBase == nil {
				return apierr.New(apierr.CodeInvalidRequest, "the refresh plan gave no inventory base", map[string]any{
					"field":  "plan_token",
					"reason": PatchReasonNoInventoryBase,
				})
			}
			return nil
		},
	})
	if err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}
	defer drop.Close()

	// Start the 30-minute deadline right when Open returns (end of C8), and
	// stamp the read's end time before waiting for patchTurn.
	allowance := service.patchAllowance
	if allowance <= 0 {
		allowance = defaultPatchAllowance
	}
	deadline := time.Now().Add(allowance)
	read, err := service.buildClientRead(id, path, refresh)
	if err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}

	working, stopWorking := context.WithDeadlineCause(ctx, deadline, errPatchTimedOut)
	defer stopWorking()

	// Wait for the single patch-application turn.
	releaseTurn, err := service.takePatchTurn(working)
	if err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
	}
	defer releaseTurn()

	// C9: re-check storage after turn arrives.
	if err := service.CheckClientRefresh(working, id, path); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
	}

	// C10: unregistered target must not have been registered manually since plan.
	if !refresh.Plan.Registered {
		if err := service.checkStillUnregistered(working, id, path); err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
		}
	}

	// C11: inventory in use must still match the plan's base version.
	inUse, ok, err := service.repository.InventoryInUse(working, id)
	if err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
	}
	if !versionable(inUse, ok) || !matchesInventoryVersion(inUse, *refresh.Plan.InventoryBase) {
		return ClientRefreshOutcome{State: PublicationNotPublished}, PathRefreshConflict(id, path, ReasonInventoryChanged)
	}

	// C12: registered target must still be registered, and no new path under it
	// unless allow_new_registrations is true.
	if refresh.Plan.Registered {
		if err := service.checkRegisteredStillValid(working, read); err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
		}
	}

	// C13: require_full refuses before locking or reading the patch (applying
	// rule 2 for inUse.ID).
	if refresh.RequireFull {
		var err error
		if !refresh.Plan.Registered {
			err = service.requireFullRefusal(working, read, true, &inUse.ID)
		} else {
			err = service.settleRefusal(working, read, &inUse.ID)
		}
		if err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
		}
	}

	patches, hasPatches := service.resolver.(PatchVersions)
	var (
		writer   RangeVersionWriter
		captured bool
	)
	if hasPatches {
		binding, err := service.repository.InventoryAttachmentBinding(working, id)
		if err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
		}
		pathNotFolder := id.Type == extid.Filesystem && clientResultNotFolder(refresh.Results)
		var holderDropped bool
		if refresh.Plan.Registered && pathNotFolder {
			holderDropped, err = service.registeredBeside(working, read)
			if err != nil {
				return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
			}
		}
		received := patchAt(drop, patchRef.ManifestSHA256, read.BeganAt, read.EndedAt, pathNotFolder, holderDropped)
		writer = patches.PatchWriter(id, binding, received)
		if closer, ok := writer.(io.Closer); ok {
			defer func() { _ = closer.Close() }()
		}
		mode := RangeCaptureMode(id.Type, refresh.Plan.Registered, refresh.RequireFull)
		captured, err = writer.CaptureRange(working, id, path, inUse, mode)
		if err != nil {
			if errors.Is(err, ErrInventoryVersionChanged) {
				return ClientRefreshOutcome{State: PublicationNotPublished}, PathRefreshConflict(id, path, ReasonInventoryChanged)
			}
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, err)
		}
	}

	// If the client left or the 30-minute deadline expired right as CaptureRange
	// finished, stop before detaching.
	if err := working.Err(); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, context.Cause(working))
	}

	if !captured {
		// Patch was declined (group 1 or 3).
		if !refresh.Plan.Registered {
			// C19: unregistered path has no figures to publish alone.
			if read.LeftOut {
				return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(working, allowance, service.refuseLeftOut(working, read))
			}
			return ClientRefreshOutcome{State: PublicationNotPublished}, ErrPathRecordNotFound
		}
		return service.publishClientFigures(ctx, id, path, read, drop, setState)
	}

	// Patch version is written on disk: detach from client cancellation while
	// keeping the same 30-minute deadline until publication begins.
	publishCtx := context.WithoutCancel(ctx)
	measureCtx, stopMeasure := context.WithDeadlineCause(publishCtx, deadline, errPatchTimedOut)
	defer stopMeasure()

	if !refresh.Plan.Registered {
		version, err := service.prepareVersion(measureCtx, writer, read)
		if err != nil {
			if errors.Is(err, ErrInventoryVersionChanged) {
				return ClientRefreshOutcome{State: PublicationNotPublished}, PathRefreshConflict(id, path, ReasonInventoryChanged)
			}
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, err)
		}
		if version == nil || version.ReplacedHolder {
			if read.LeftOut {
				return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, service.refuseLeftOut(measureCtx, read))
			}
			if err := service.checkStillUnregistered(measureCtx, id, path); err != nil {
				return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, err)
			}
			return ClientRefreshOutcome{State: PublicationNotPublished}, ErrPathRecordNotFound
		}
		if err := measureCtx.Err(); err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, context.Cause(measureCtx))
		}
		anchor, found := version.Read.Found[path]
		version.Subtree = refreshedSubtree(anchor)
		return service.publishClientVersion(publishCtx, id, path, version, &anchor, found, drop, setState)
	}

	version, err := service.prepareVersion(measureCtx, writer, read)
	if err != nil {
		if errors.Is(err, ErrInventoryVersionChanged) {
			return ClientRefreshOutcome{State: PublicationNotPublished}, PathRefreshConflict(id, path, ReasonInventoryChanged)
		}
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, err)
	}
	if err := measureCtx.Err(); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, patchTimedOut(measureCtx, allowance, context.Cause(measureCtx))
	}
	if version == nil {
		// Declined during PrepareVersion: publish figures alone (ends with request ctx).
		return service.publishClientFigures(ctx, id, path, read, drop, setState)
	}
	return service.publishClientVersion(publishCtx, id, path, version, nil, false, drop, setState)
}

func (service *Refresher) publishClientVersion(publishCtx context.Context, id extid.StorageID, path string, version *InventoryVersionUpdate, anchor *ObservationRecord, foundAnchor bool, drop DropOff, setState func(PublicationState)) (ClientRefreshOutcome, error) {
	setState(PublicationUncertain)
	result, err := service.publishVersion(publishCtx, version)
	if err == nil {
		if version.Read.UnregisteredTarget {
			if !foundAnchor {
				fallback := ObservationRecord{Coverage: observation.CoverageFull}
				result.FolderRead = &fallback
			} else {
				result.FolderRead = anchor
			}
		}
		result.Source = EntrySourceLive
		setState(PublicationPublished)
		var cleanup error
		if drop != nil {
			cleanup = drop.End(publishCtx)
		}
		return ClientRefreshOutcome{Result: result, State: PublicationPublished, Cleanup: cleanup}, nil
	}

	outcomeState := PublicationUncertain
	if !publicationUncertain(err) {
		outcomeState = PublicationNotPublished
	}
	setState(outcomeState)
	switch {
	case errors.Is(err, ErrInventoryVersionChanged):
		return ClientRefreshOutcome{State: outcomeState}, PathRefreshConflict(id, path, ReasonInventoryChanged)
	case errors.Is(err, errPathRegisteredDuringRead):
		return ClientRefreshOutcome{State: outcomeState}, PathRefreshConflict(id, path, ReasonPathRegistered)
	}
	return ClientRefreshOutcome{State: outcomeState}, err
}

func (service *Refresher) publishClientFigures(ctx context.Context, id extid.StorageID, path string, read PathRead, drop DropOff, setState func(PublicationState)) (ClientRefreshOutcome, error) {
	setState(PublicationUncertain)
	result, err := service.repository.PublishPathRefresh(ctx, id, read)
	if err == nil {
		result.Source = EntrySourceLive
		setState(PublicationPublished)
		var cleanup error
		if drop != nil {
			cleanup = drop.End(context.WithoutCancel(ctx))
		}
		return ClientRefreshOutcome{Result: result, State: PublicationPublished, Cleanup: cleanup}, nil
	}

	outcomeState := PublicationUncertain
	if !publicationUncertain(err) {
		outcomeState = PublicationNotPublished
	}
	setState(outcomeState)
	if errors.Is(err, errPathRegisteredDuringRead) {
		return ClientRefreshOutcome{State: outcomeState}, PathRefreshConflict(id, path, ReasonPathRegistered)
	}
	return ClientRefreshOutcome{State: outcomeState}, err
}

func (service *Refresher) takePatchTurn(ctx context.Context) (func(), error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if service.patchTurn == nil {
		return func() {}, nil
	}
	select {
	case service.patchTurn <- struct{}{}:
		return func() { <-service.patchTurn }, nil
	default:
	}
	if service.onPatchTurnWait != nil {
		service.onPatchTurnWait()
	}
	select {
	case service.patchTurn <- struct{}{}:
		return func() { <-service.patchTurn }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// checkStillUnregistered executes C10: an unregistered target that has since
// been registered manually refuses with PATH_REFRESH_CONFLICT (path_registered).
// Automatic registrations do not count.
func (service *Refresher) checkStillUnregistered(ctx context.Context, id extid.StorageID, path string) error {
	record, err := service.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, ErrPathRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.RegistrationMethod.Manual() {
		return PathRefreshConflict(id, path, ReasonPathRegistered)
	}
	return nil
}

// checkRegisteredStillValid executes C12: a target registered at the plan must
// still be registered manually, and without allow_new_registrations no path
// under it may have been registered since the plan.
func (service *Refresher) checkRegisteredStillValid(ctx context.Context, read PathRead) error {
	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, read.Path)
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Path != read.Path || rows[0].Automatic {
		return ErrPathRecordNotFound
	}
	if !read.KeepUncaptured {
		for _, row := range rows {
			if !read.Captured[row.Path] {
				return PathRefreshConflict(read.StorageID, read.Path, ReasonPathRegistered)
			}
		}
	}
	return nil
}

func matchesInventoryVersion(inUse InventoryInUse, expected InventoryVersion) bool {
	return inUse.Handle != nil &&
		inUse.ID == expected.InventoryID &&
		strings.EqualFold(inUse.Handle.ManifestSHA256, expected.ManifestSHA256)
}

func patchTimedOut(ctx context.Context, allowance time.Duration, err error) error {
	ended := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, errPatchTimedOut)
	if !ended || !errors.Is(context.Cause(ctx), errPatchTimedOut) {
		return err
	}
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the refresh patch did not finish within %s", allowance), nil).WithHTTPStatus(http.StatusRequestTimeout)
}

// publicationUncertain reports whether err, a failure of the store's
// publication of a read, leaves open whether the read was published.
func publicationUncertain(err error) bool {
	return writeUncertain(err, ErrInventoryVersionChanged, errPathRegisteredDuringRead, ErrPathRecordNotFound, ErrStorageNotFound, ErrFilesystemNotFound, ErrBucketNotFound)
}

func clientResultNotFolder(results []ClientPathResult) bool {
	return len(results) > 0 && results[0].Reached && results[0].Observation != nil && results[0].Observation.Kind != observation.KindDirectory
}
