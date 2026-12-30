// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// UnregisteredRefreshInventory returns nil for a registered path and the
// captured inventory for an unregistered refresh candidate: a storage whose
// inventory in use can take a version (versionable). Other unregistered targets
// are refused before the source or its members are checked. An automatic
// registration counts as none.
func (service *Refresher) UnregisteredRefreshInventory(ctx context.Context, id extid.StorageID, path string) (*InventoryInUse, error) {
	record, err := service.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if err == nil && record.RegistrationMethod.Manual() || err != nil && !errors.Is(err, ErrPathRecordNotFound) {
		return nil, err
	}
	if id.Type == extid.Bucket && !strings.HasSuffix(path, "/") {
		return nil, ErrPathRecordNotFound
	}

	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil {
		return nil, err
	}
	if !versionable(inUse, ok) {
		return nil, ErrPathRecordNotFound
	}
	return &inUse, nil
}

// CheckUnregisteredMembers refuses the members of request that a refresh of a
// folder not registered does not take.
func CheckUnregisteredMembers(request PathRefreshRequest) error {
	switch {
	case request.Source != nil && *request.Source == EntrySourceInventory:
		return refusedMember("source", "an unregistered folder is read live")
	case request.MaxEntries != nil:
		return refusedMember("max_entry_count", "an unregistered folder must be read without an entry limit")
	case request.MaxDuration != nil:
		return refusedMember("max_duration_seconds", "an unregistered folder must be read without a time limit")
	}
	return nil
}

// refreshUnregistered publishes only through the captured inventory
// version. A read that left something out publishes when the version
// records where (CaptureFolderWithGaps), and is refused with
// INCOMPLETE_COVERAGE with require_full, or when the version could not
// record it (PathRead.Settle). With require_full the capture is strict
// (CaptureFolder): swath refuses a walk that went on past a place it could
// not read before it writes anything, so that the refusal adds no file to
// the inventory's folder, and records only the nested mounts the walk
// listed and did not enter, which are no shortfall. A registered path the
// walk cannot reach refuses the read too: the capture walks no version
// when the lookups found one (localfs.ErrUnreachedPath), and the read is
// settled before a version is asked for. One registered while the walk
// ran is found only then, after swath wrote the version's files, which
// stay unnamed and leave the inventory in use as it was.
func (service *Refresher) refreshUnregistered(ctx context.Context, target pathStorage, path string, request PathRefreshRequest, inUse InventoryInUse, reachable ReachableRoot, observer observation.MultiSource, writer RangeVersionWriter) (PathRefreshResult, error) {
	if writer == nil {
		return PathRefreshResult{}, ErrPathRecordNotFound
	}
	requireFull := request.RequireFull != nil && *request.RequireFull
	mode := RangeCaptureMode(target.id.Type, false, requireFull)
	captured, err := writer.CaptureRange(ctx, target.id, path, inUse, mode)
	if err != nil {
		return PathRefreshResult{}, versionKeptChanging(err)
	}
	if !captured {
		return PathRefreshResult{}, ErrPathRecordNotFound
	}

	read, err := service.readLive(ctx, target, path, request, observer, time.Time{}, readForUnregisteredRefresh)
	if err != nil {
		return PathRefreshResult{}, err
	}
	if err := service.paths.RecheckReachable(ctx, reachable); err != nil {
		return PathRefreshResult{}, err
	}
	result, err := service.publishUnregistered(ctx, ctx, read, requireFull, writer, &inUse.ID)
	if errors.Is(err, ErrInventoryVersionChanged) {
		return PathRefreshResult{}, service.inventoryConflict(ctx, target.id, inUse.ID)
	}
	if err != nil {
		return PathRefreshResult{}, versionKeptChanging(err)
	}
	return result, nil
}

// inventoryConflict is INVENTORY_CONFLICT for a read written into a version of
// expected, which is no longer the version in use.
func (service *Refresher) inventoryConflict(ctx context.Context, id extid.StorageID, expected extid.Payload) error {
	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil {
		return err
	}
	var current *extid.Payload
	if ok {
		current = &inUse.ID
	}
	return InventoryConflict(id, expected, current)
}

// publishUnregistered publishes read, of a folder that is not registered,
// through the version that writer wrote it into, and refuses it when there is
// none. measureCtx bounds require_full settlement and version preparation, and
// publishCtx is passed to the publishing transaction. writingInto names the
// inventory the version will update so require_full applies rule 2 before a
// version is written. A version replaced since the read began is
// ErrInventoryVersionChanged, and a path registered above the folder
// errPathRegisteredDuringRead.
func (service *Refresher) publishUnregistered(measureCtx, publishCtx context.Context, read PathRead, requireFull bool, writer RangeVersionWriter, writingInto *extid.Payload) (PathRefreshResult, error) {
	path := read.Path
	if err := service.requireFullRefusal(measureCtx, read, requireFull, writingInto); err != nil {
		return PathRefreshResult{}, err
	}

	var version *InventoryVersionUpdate
	if writer != nil {
		var err error
		if version, err = service.prepareVersion(measureCtx, writer, read); err != nil {
			return PathRefreshResult{}, err
		}
	}
	if version == nil || version.ReplacedHolder {
		if read.LeftOut {
			// The version could not record what the read left out.
			return PathRefreshResult{}, service.refuseLeftOut(measureCtx, read)
		}
		if err := service.checkUnregisteredNotManual(measureCtx, read.StorageID, path); err != nil {
			return PathRefreshResult{}, err
		}
		return PathRefreshResult{}, ErrPathRecordNotFound
	}
	if err := measureCtx.Err(); err != nil {
		return PathRefreshResult{}, err
	}
	anchor, found := version.Read.Found[path]
	version.Subtree = refreshedSubtree(anchor)
	result, err := service.publishRead(publishCtx, version.Read, version)
	if err != nil {
		return PathRefreshResult{}, err
	}
	if !found {
		anchor = ObservationRecord{Coverage: observation.CoverageFull}
	}
	result.FolderRead = &anchor
	return result, nil
}

// checkUnregisteredNotManual refuses with errPathRegisteredDuringRead when
// path has been registered by hand since the read began, so a read that could
// enter no version does not answer a stale PATH_NOT_REGISTERED. An automatic
// registration counts as none.
func (service *Refresher) checkUnregisteredNotManual(ctx context.Context, id extid.StorageID, path string) error {
	record, err := service.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, ErrPathRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.RegistrationMethod.Manual() {
		return errPathRegisteredDuringRead
	}
	return nil
}

// requireFullRefusal is the refusal that requireFull gives read, of a folder
// that is not registered; nil when it would publish. It is found before a
// version is written, as settlement would find it only after.
func (service *Refresher) requireFullRefusal(ctx context.Context, read PathRead, requireFull bool, writingInto *extid.Payload) error {
	switch {
	case !requireFull:
		return nil
	case read.LeftOut:
		return service.refuseLeftOut(ctx, read)
	}
	return service.settleRefusal(ctx, read, writingInto)
}

// refuseLeftOut is the INCOMPLETE_COVERAGE refusal of read, a read of a
// folder that is not registered that left something out and publishes
// nothing, with the counts of the registered paths it serves.
func (service *Refresher) refuseLeftOut(ctx context.Context, read PathRead) error {
	if err := service.settleRefusal(ctx, read, nil); err != nil {
		return err
	}
	return errors.New("refresh: a read that left something out settled without being written into a version")
}

// settleRefusal is the refusal that settling read would give now, or the
// failure to read its paths; nil when it would publish. When writingInto is
// non-nil, it settles a copy of read naming that inventory so rule 2 applies
// before any version is written.
func (service *Refresher) settleRefusal(ctx context.Context, read PathRead, writingInto *extid.Payload) error {
	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, read.Path)
	if err != nil {
		return err
	}
	if writingInto != nil {
		read.WrittenInto = &InventoryVersion{InventoryID: *writingInto}
	}
	_, err = read.Settle(rows)
	return err
}

// refreshedSubtree includes an exact object at a slash-ended key and
// distinguishes a complete empty prefix from a prefix of unknown size.
func refreshedSubtree(anchor ObservationRecord) *StatsRecord {
	if anchor.Stats != nil {
		return anchor.Stats
	}
	if anchor.Exact != nil {
		return &StatsRecord{Count: 1, SizeBytes: anchor.Exact.SizeBytes, ModifiedAt: anchor.Exact.ModifiedAt}
	}
	return &StatsRecord{SizeBytes: new(int64)}
}
