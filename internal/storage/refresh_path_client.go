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

// PathRefreshPlan is a client's path refresh as the server began it
// (api/v1/spec/api/beginPathRefresh.md). BeganAt is by the server's clock.
// Paths is the path named, then every registered path under it, in byte order.
// Registered is true for a manually registered path. InventoryBase is set when
// the inventory in use can take the read as a new version.
type PathRefreshPlan struct {
	BeganAt       time.Time
	Paths         []string
	Registered    bool
	InventoryBase *InventoryVersion
}

// ClientObservation is what a client's read found at one path. Entry, Subtree
// and Exclusions are nil where none was given.
type ClientObservation struct {
	Kind              observation.Kind
	Coverage          observation.Coverage
	UnreadEntriesOnly *int64
	Entry             *ExactRecord
	Subtree           *StatsRecord
	Exclusions        *observation.Exclusions
}

// ClientPathResult is what a client's read says of one path. Observation is
// given exactly when Reached is true. Blocked says that the read cannot tell
// what is there, and Unwalked that a lookup alone found it.
type ClientPathResult struct {
	Path        string
	Reached     bool
	Blocked     bool
	Unwalked    bool
	Observation *ClientObservation
}

// ClientPatchDropOff names the drop-off holding a client refresh patch for
// CompletePathRefresh.
type ClientPatchDropOff struct {
	DropOffs        DropOffs
	Handle          string
	ManifestSHA256  string
	PlanTokenDigest string
}

// ClientRefresh is a client's path refresh, to complete. Results has one for
// each of the plan's Paths in their order, or is empty when nothing was found
// at the path named. Patch is non-nil when the client uploaded a refresh patch
// to a drop-off reserved with the plan's token.
type ClientRefresh struct {
	Plan                  PathRefreshPlan
	Results               []ClientPathResult
	RequireFull           bool
	AllowNewRegistrations bool
	Patch                 *ClientPatchDropOff
}

// PublicationState records whether a client refresh completion may have been
// published by the store.
type PublicationState uint8

const (
	// PublicationNotPublished means the store was never called, or definitively
	// refused the publication without writing.
	PublicationNotPublished PublicationState = iota
	// PublicationUncertain means the store was called to publish and either
	// failed ambiguously or panicked before returning.
	PublicationUncertain
	// PublicationPublished means the store committed the publication.
	PublicationPublished
)

// ClientRefreshOutcome is the single outcome returned by CompletePathRefresh.
// Cleanup records any error ending the patch drop-off after a successful
// publication; the caller logs it without failing the 200 response.
type ClientRefreshOutcome struct {
	Result  PathRefreshResult
	State   PublicationState
	Cleanup error
}

// publicationUncertain reports whether err, a failure of the store's
// publication of a read, leaves open whether the read was published.
func publicationUncertain(err error) bool {
	return writeUncertain(err, ErrInventoryVersionChanged, errPathRegisteredDuringRead, ErrPathRecordNotFound, ErrStorageNotFound, ErrFilesystemNotFound, ErrBucketNotFound)
}

// The reasons of PATH_REFRESH_CONFLICT.
const (
	ReasonPlanExpired      = "expired"
	ReasonPlanUsed         = "plan_used"
	ReasonPlanUnknown      = "plan_unknown"
	ReasonPathRegistered   = "path_registered"
	ReasonInventoryChanged = "inventory_changed"
)

// PathRefreshConflict is PATH_REFRESH_CONFLICT for reason: the server cannot
// publish the read, and the client may make it again from a new plan.
func PathRefreshConflict(id extid.StorageID, path, reason string) error {
	message := "the path, or a path under it, was registered while it was read; refresh it again"
	switch reason {
	case ReasonPlanExpired:
		message = "the refresh plan expired; refresh the path again"
	case ReasonPlanUsed:
		message = "a completion used the refresh plan already; refresh the path again"
	case ReasonPlanUnknown:
		message = "this server does not know that refresh plan; refresh the path again"
	case ReasonInventoryChanged:
		message = "the inventory in use changed while the path was read; refresh it again"
	}
	return PathRefreshConflictSaying(id, path, reason, message)
}

// PathRefreshConflictSaying is PathRefreshConflict in the words of message.
func PathRefreshConflictSaying(id extid.StorageID, path, reason, message string) error {
	return apierr.New(apierr.CodePathRefreshConflict, message, map[string]any{
		"storage_id": id.String(),
		"path":       path,
		"reason":     reason,
	})
}

// PathRefreshConflictAtStorage is PathRefreshConflict for reserveDropOff where
// no path is in the request URL (path is null when unknown).
func PathRefreshConflictAtStorage(id extid.StorageID, path *string, reason, message string) error {
	var pathVal any
	if path != nil {
		pathVal = *path
	}
	return apierr.New(apierr.CodePathRefreshConflict, message, map[string]any{
		"storage_id": id.String(),
		"path":       pathVal,
		"reason":     reason,
	})
}

// BeginPathRefresh plans a client's refresh of path in the storage id, and
// writes nothing (api/v1/spec/api/beginPathRefresh.md#the-order-of-the-checks).
// When includeBase is true and the storage has a refreshable inventory in use
// that accepts a version for path, it also returns that InventoryBase.
func (service *Refresher) BeginPathRefresh(ctx context.Context, id extid.StorageID, path string, includeBase bool) (PathRefreshPlan, *InventoryBase, error) {
	if err := service.CheckClientRefresh(ctx, id, path); err != nil {
		return PathRefreshPlan{}, nil, err
	}

	// Taken first, so that no path registered since is settled absent.
	began := Instant(service.now())
	rows, err := service.repository.RegisteredPathsUnder(ctx, id, path)
	if err != nil {
		return PathRefreshPlan{}, nil, err
	}
	// An automatic registration of path counts as unregistered.
	registered := len(rows) > 0 && rows[0].Path == path && !rows[0].Automatic
	plan := PathRefreshPlan{BeganAt: began, Paths: make([]string, 0, len(rows)+1), Registered: registered}
	if !registered {
		plan.Paths = append(plan.Paths, path)
	}
	for _, row := range rows {
		if !registered && row.Path == path {
			continue
		}
		plan.Paths = append(plan.Paths, row.Path)
	}
	if registered && !includeBase {
		return plan, nil, nil
	}

	inUse, versioned, err := service.versionedInUse(ctx, id, path, registered)
	switch {
	case err != nil:
		return PathRefreshPlan{}, nil, err
	case !versioned && !registered:
		return PathRefreshPlan{}, nil, ErrPathRecordNotFound
	case !versioned || !includeBase:
		return plan, nil, nil
	}
	patches, ok := service.resolver.(PatchVersions)
	if !ok {
		if !registered {
			return PathRefreshPlan{}, nil, ErrPathRecordNotFound
		}
		return plan, nil, nil
	}
	binding, err := service.repository.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return PathRefreshPlan{}, nil, err
	}
	base, err := patches.OfferInventoryBase(ctx, id, binding, path, inUse)
	switch {
	case ctx.Err() != nil:
		return PathRefreshPlan{}, nil, context.Cause(ctx)
	case err != nil:
		return PathRefreshPlan{}, nil, versionKeptChanging(err)
	case base == nil && !registered:
		return PathRefreshPlan{}, nil, ErrPathRecordNotFound
	case base != nil:
		version := base.InventoryVersion
		plan.InventoryBase = &version
	}
	return plan, base, nil
}

// versionedInUse is the inventory in use, and whether a client's read of path
// may be written into a version of it, by the record alone. Of a Bucket, a path
// not registered must be a prefix ending in "/".
func (service *Refresher) versionedInUse(ctx context.Context, id extid.StorageID, path string, registered bool) (InventoryInUse, bool, error) {
	if !registered && id.Type == extid.Bucket && !strings.HasSuffix(path, "/") {
		return InventoryInUse{}, false, nil
	}
	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil {
		return InventoryInUse{}, false, err
	}
	return inUse, versionable(inUse, ok), nil
}

// CompletePathRefresh publishes a client's refresh of path in the storage id,
// as a live read that began with the plan and ended when the completion arrived.
// With refresh.Patch, it opens the drop-off, checks C5 to C21 in order within
// the 30-minute allowance, writes the patch as a new version, and ends the
// drop-off only after a successful publication.
//
// When state is non-nil, it is updated in place before and after the store call
// so the caller observes PublicationUncertain even if the store panics.
func (service *Refresher) CompletePathRefresh(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh, state *PublicationState) (ClientRefreshOutcome, error) {
	setState := func(s PublicationState) {
		if state != nil {
			*state = s
		}
	}
	setState(PublicationNotPublished)

	if refresh.Patch == nil {
		return service.completeFiguresOnly(ctx, id, path, refresh, setState)
	}
	return service.completeWithPatch(ctx, id, path, refresh, setState)
}

func (service *Refresher) completeFiguresOnly(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh, setState func(PublicationState)) (ClientRefreshOutcome, error) {
	if err := service.checkClientInputs(ctx, id, path, refresh); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}

	read, err := service.buildClientRead(id, path, refresh)
	if err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}
	if !refresh.Plan.Registered {
		if err := service.checkStillUnregistered(ctx, id, path); err != nil {
			return ClientRefreshOutcome{State: PublicationNotPublished}, err
		}
		if read.LeftOut {
			return ClientRefreshOutcome{State: PublicationNotPublished}, service.refuseLeftOut(ctx, read)
		}
		return ClientRefreshOutcome{State: PublicationNotPublished}, ErrPathRecordNotFound
	}

	return service.publishClientFigures(ctx, id, path, read, nil, setState)
}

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

// checkClientInputs runs C6 (storage kind and results) and C7 (unregistered
// Filesystem target that results show is not a folder).
func (service *Refresher) checkClientInputs(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh) error {
	if err := service.CheckClientRefresh(ctx, id, path); err != nil {
		return err
	}
	if err := checkClientResults(id.Type, refresh); err != nil {
		return err
	}
	if !refresh.Plan.Registered && id.Type == extid.Filesystem && clientResultNotFolder(refresh.Results) {
		return ErrPathRecordNotFound
	}
	return nil
}

func (service *Refresher) buildClientRead(id extid.StorageID, path string, refresh ClientRefresh) (PathRead, error) {
	ended := Instant(service.now())
	if ended.Before(refresh.Plan.BeganAt) {
		// A clock set back since the plan: the read ended no earlier
		// than it began.
		ended = refresh.Plan.BeganAt
	}
	read := PathRead{
		StorageID:      id,
		Path:           path,
		Source:         ObservationSourceLive,
		BeganAt:        refresh.Plan.BeganAt,
		EndedAt:        ended,
		RequireFull:    refresh.RequireFull,
		KeepUncaptured: refresh.AllowNewRegistrations,
		ClientRead:     true,
		Captured:       make(map[string]bool, len(refresh.Plan.Paths)),
		Found:          make(map[string]ObservationRecord, len(refresh.Results)),
	}
	for _, planned := range refresh.Plan.Paths {
		read.Captured[planned] = true
	}
	var named observation.Kind
	for index, result := range refresh.Results {
		var found *ObservationRecord
		if result.Reached && result.Observation.Kind != observation.KindAbsent {
			record := result.Observation.record()
			found = &record
		}
		if index == 0 && result.Reached && result.Observation != nil {
			named = result.Observation.Kind
		}
		// A path the read did not reach is one it says nothing of, blocked or not.
		read.note(result.Path, found, result.Blocked || !result.Reached, false, result.Unwalked)
	}
	read.LeftOut = len(refresh.Results) == 0 || !refresh.Results[0].Reached || refresh.Results[0].Observation.Coverage != observation.CoverageFull
	if !refresh.Plan.Registered {
		return read.forUnregisteredTarget(named)
	}
	return read, nil
}

func clientResultNotFolder(results []ClientPathResult) bool {
	return len(results) > 0 && results[0].Reached && results[0].Observation != nil && results[0].Observation.Kind != observation.KindDirectory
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

// CheckClientRefresh makes checks 3 to 5 of beginPathRefresh for path in the
// storage id.
func (service *Refresher) CheckClientRefresh(ctx context.Context, id extid.StorageID, path string) error {
	target, err := service.pathStorage(ctx, id)
	if err != nil {
		return err
	}
	if path == "" {
		return refusedMember("path", "a root is listed whole, and its listing is sent (commitInventory)")
	}
	if err := CheckClientRead(id, target.filesystem, target.bucket); err != nil {
		return err
	}
	if !target.liveListing {
		return InventoryRequired(id.Owner(), ReasonLiveListingOff, "a read of the storage is a live read, which needs live_listing on")
	}
	return nil
}

// CheckClientRead refuses a read of the storage id that a client made and
// sends, unless clients read that storage
// (api/v1/spec/api/beginPathRefresh.md#the-order-of-the-checks). filesystem or
// bucket is the storage's record, by its kind.
func CheckClientRead(id extid.StorageID, filesystem FilesystemRecord, bucket BucketRecord) error {
	if id.Type == extid.Filesystem {
		if filesystem.OnRecordMachine {
			return apierr.New(apierr.CodeInvalidRequest, "a client reads only a Filesystem of another machine; the server reads this one itself", map[string]any{"field": "storage"})
		}
		return nil
	}

	switch {
	case bucket.Reader != ReaderClient:
		return apierr.New(apierr.CodeInvalidRequest, "a client reads only a Bucket read by the client; the server reads this one itself (reader server)", map[string]any{"field": "storage"})
	case !bucket.Provider.Known() || bucket.UnreadSettings:
		return ProviderNotListable(id, bucket.Provider)
	case IsDirectoryBucket(bucket.Provider, bucket.Name):
		return notListable(id, bucket, "Varve cannot list "+bucket.Slug+": it is an S3 directory bucket, which Varve does not read live")
	}
	return nil
}

// checkClientResults refuses results that are not one for each planned path in
// its order, or none, and an observation that checkClientObservation refuses.
func checkClientResults(kind extid.Type, refresh ClientRefresh) error {
	if len(refresh.Results) == 0 {
		return nil
	}
	paths := refresh.Plan.Paths
	if len(refresh.Results) != len(paths) {
		return refusedMember("results", fmt.Sprintf("gives %d results for %d paths: one is given for each path, or none", len(refresh.Results), len(paths)))
	}
	for index, result := range refresh.Results {
		field := fmt.Sprintf("results[%d]", index)
		switch {
		case result.Path != paths[index]:
			return refusedMember(field+".path", "is not the path of the refresh plan at that place")
		case result.Reached != (result.Observation != nil):
			return refusedMember(field+".observation", "is given exactly when reached is true")
		case result.Observation != nil:
			if err := checkClientObservation(kind, field+".observation", *result.Observation); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkClientObservation refuses an observation that the record cannot hold as
// a live read of a storage of kind. These are the rules of the record's own
// checks, made here so that none fails the write.
func checkClientObservation(kind extid.Type, field string, client ClientObservation) error {
	has := func(entry, subtree, exclusions bool) bool {
		return (client.Entry != nil) == entry && (client.Subtree != nil) == subtree && (client.Exclusions != nil) == exclusions
	}
	var facts bool
	switch client.Kind {
	case observation.KindAbsent, observation.KindSymlink, observation.KindOther:
		facts = has(false, false, false)
	case observation.KindFile, observation.KindObject:
		facts = has(true, false, false)
	case observation.KindDirectory, observation.KindPrefix:
		facts = has(false, true, true)
	case observation.KindObjectAndPrefix:
		facts = has(true, true, true)
	}

	switch {
	case !observation.KindValidFor(kind, client.Kind):
		return refusedMember(field+".kind", fmt.Sprintf("%q is not a kind of this storage", client.Kind))
	case client.Coverage != observation.CoverageFull && client.Coverage != observation.CoverageTruncated:
		return refusedMember(field+".coverage", "must be full or truncated")
	case client.Kind == observation.KindAbsent && client.Coverage != observation.CoverageFull:
		return refusedMember(field+".coverage", "absent is always full")
	case !facts:
		return refusedMember(field, fmt.Sprintf("entry, subtree and exclusions are not those of %s", client.Kind))
	case client.UnreadEntriesOnly != nil && (*client.UnreadEntriesOnly < 1 || client.Coverage != observation.CoverageTruncated):
		return refusedMember(field+".unread_entries_only", "is at least 1, and given only with truncated")
	}
	if entry := client.Entry; entry != nil {
		if err := checkClientEntry(field+".entry", client.Kind, *entry); err != nil {
			return err
		}
	}
	if subtree := client.Subtree; subtree != nil {
		if err := checkClientSubtree(field+".subtree", client.Kind, *subtree); err != nil {
			return err
		}
	}
	if exclusions := client.Exclusions; exclusions != nil {
		if exclusions.PermissionDenied < 0 || exclusions.NestedMount < 0 || exclusions.Symlink < 0 || exclusions.Budget < 0 || exclusions.IOError < 0 {
			return refusedMember(field+".exclusions", "has a count below 0")
		}
	}
	return nil
}

func checkClientEntry(field string, kind observation.Kind, entry ExactRecord) error {
	switch {
	case negative(entry.SizeBytes):
		return refusedMember(field+".size_bytes", "is below 0")
	case negative(entry.AllocatedBytes):
		return refusedMember(field+".allocated_bytes", "is below 0")
	case entry.SizeBytes == nil:
		return refusedMember(field+".size_bytes", "a live read gives the length of a file or an object")
	case kind != observation.KindFile && entry.AllocatedBytes != nil:
		return refusedMember(field+".allocated_bytes", "only a file has space on disk of its own")
	case !WritableYear(entry.ModifiedAt):
		return refusedMember(field+".last_modified_at", "its year is outside 1 to 9999")
	}
	return nil
}

func checkClientSubtree(field string, kind observation.Kind, subtree StatsRecord) error {
	switch {
	case subtree.Count < 0:
		return refusedMember(field+".file_count", "is below 0")
	case negative(subtree.SizeBytes):
		return refusedMember(field+".size_bytes", "is below 0")
	case negative(subtree.AllocatedBytes):
		return refusedMember(field+".allocated_bytes", "is below 0")
	case subtree.UnsizedFiles < 0:
		return refusedMember(field+".unsized_files", "is below 0")
	case subtree.UnmeasuredEntries < 0:
		return refusedMember(field+".unmeasured_entries", "is below 0")
	case kind == observation.KindDirectory && subtree.SizeBytes == nil:
		return refusedMember(field+".size_bytes", "a live read of a directory gives the sum of its lengths")
	case kind != observation.KindDirectory && subtree.AllocatedBytes != nil:
		return refusedMember(field+".allocated_bytes", "only a directory has space on disk")
	case kind != observation.KindDirectory && subtree.SizeBytes == nil && subtree.UnsizedFiles == 0:
		return refusedMember(field+".size_bytes", "is known when no file is unsized")
	case !WritableYear(subtree.ModifiedAt):
		return refusedMember(field+".last_modified_at", "its year is outside 1 to 9999")
	}
	return nil
}

func negative(value *int64) bool {
	return value != nil && *value < 0
}

// WritableYear reports whether at is nil, or in a year that RFC 3339 writes and
// the record reads back (years 1 to 9999 in UTC).
func WritableYear(at *time.Time) bool {
	if at == nil {
		return true
	}
	year := at.UTC().Year()
	return year >= 1 && year <= 9999
}

// record is the observation record of client, without when or where from, which
// settling the read stamps.
func (client ClientObservation) record() ObservationRecord {
	record := ObservationRecord{Kind: client.Kind, Coverage: client.Coverage, UnreadEntriesOnly: client.UnreadEntriesOnly}
	if entry := client.Entry; entry != nil {
		exact := *entry
		exact.Bytes = known(exact.AllocatedBytes, exact.SizeBytes)
		record.Exact = &exact
	}
	if subtree := client.Subtree; subtree != nil {
		stats := *subtree
		stats.Bytes = known(stats.AllocatedBytes, stats.SizeBytes)
		record.Stats = &stats
	}
	if exclusions := client.Exclusions; exclusions != nil {
		record.PermissionDeniedCount = exclusions.PermissionDenied
		record.NestedMountCount = exclusions.NestedMount
		record.SymlinkCount = exclusions.Symlink
		record.BudgetCount = exclusions.Budget
		record.IOErrorCount = exclusions.IOError
	}
	return record
}

// known is the first of figures that is known, 0 when none is.
func known(figures ...*int64) int64 {
	for _, figure := range figures {
		if figure != nil {
			return *figure
		}
	}
	return 0
}

// ClientObservationOf is result as a client's path refresh sends it.
func ClientObservationOf(result observation.Result) ClientObservation {
	record := observationRecord(result)
	client := ClientObservation{Kind: record.Kind, Coverage: record.Coverage, UnreadEntriesOnly: record.UnreadEntriesOnly, Entry: record.Exact, Subtree: record.Stats}
	if record.Stats != nil {
		client.Exclusions = &observation.Exclusions{
			PermissionDenied: record.PermissionDeniedCount,
			NestedMount:      record.NestedMountCount,
			Symlink:          record.SymlinkCount,
			Budget:           record.BudgetCount,
			IOError:          record.IOErrorCount,
		}
	}
	return client
}
