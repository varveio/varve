// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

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
	// StorageEmpty is PathRead.StorageEmpty, as the client found it.
	StorageEmpty *EmptyStorage
	Patch        *ClientPatchDropOff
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
			return ClientRefreshOutcome{State: PublicationNotPublished}, clientRefusalError(id, path, service.refuseLeftOut(ctx, read))
		}
		return ClientRefreshOutcome{State: PublicationNotPublished}, ErrPathRecordNotFound
	}

	return service.publishClientFigures(ctx, id, path, read, nil, setState)
}

// clientRefusalError maps internal errPathRegisteredDuringRead from a
// pre-publication settlement check to PATH_REFRESH_CONFLICT (path_registered),
// matching publishClientFigures and publishClientVersion.
func clientRefusalError(id extid.StorageID, path string, err error) error {
	if errors.Is(err, errPathRegisteredDuringRead) {
		return PathRefreshConflict(id, path, ReasonPathRegistered)
	}
	return err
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
	if err := CheckClientLiveRead(id, target.filesystem, target.bucket); err != nil {
		return err
	}
	if !target.liveListing {
		return InventoryRequired(id.Owner(), ReasonLiveListingOff, "a read of the storage is a live read, which needs live_listing on")
	}
	return nil
}

// CheckClientLiveRead refuses a live path read (beginPathRefresh and
// completePathRefresh) of storage id unless clients read that storage AND its
// protocol supports live reads (Capabilities.Live). Whole-inventory listings
// (commitInventory) check CheckClientRead (Capabilities.List) instead.
func CheckClientLiveRead(id extid.StorageID, filesystem FilesystemRecord, bucket BucketRecord) error {
	if id.Type == extid.Filesystem && filesystem.Remote != nil {
		protocol, known := TreeProtocolNamed(filesystem.Remote.Protocol)
		if !known || !protocol.Capabilities.Live {
			return RemoteFilesystemNotLiveListable(id, *filesystem.Remote)
		}
	}
	return CheckClientRead(id, filesystem, bucket)
}

// CheckClientRead refuses a read of the storage id that a client made and
// sends, unless clients read that storage
// (api/v1/spec/api/beginPathRefresh.md#the-order-of-the-checks). filesystem or
// bucket is the storage's record, by its kind.
func CheckClientRead(id extid.StorageID, filesystem FilesystemRecord, bucket BucketRecord) error {
	if id.Type == extid.Filesystem {
		if filesystem.Remote != nil {
			protocol, known := TreeProtocolNamed(filesystem.Remote.Protocol)
			if !known || !protocol.Capabilities.List {
				return RemoteFilesystemNotListable(id, *filesystem.Remote)
			}
			if filesystem.Remote.Reader != ReaderClient {
				return apierr.New(apierr.CodeInvalidRequest, "a client reads only a Filesystem read by the client; the server reads this one itself (reader server)", map[string]any{"field": "storage"})
			}
			return nil
		}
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
