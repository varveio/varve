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
// captured inventory for an unregistered refresh candidate. Other
// unregistered targets are refused before the source or its members are checked.
// An automatic registration is a folder that is not registered.
func (service *Refresher) UnregisteredRefreshInventory(ctx context.Context, id extid.StorageID, path string) (*InventoryInUse, error) {
	record, err := service.paths.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if err == nil && !record.RegistrationMethod.Automatic() || err != nil && !errors.Is(err, ErrPathRecordNotFound) {
		return nil, err
	}
	if id.Type == extid.Bucket && !strings.HasSuffix(path, "/") {
		return nil, ErrPathRecordNotFound
	}

	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok || !inUse.Completed || inUse.Handle == nil || !inUse.Handle.Managed ||
		inUse.Handle.InventoryID == nil || *inUse.Handle.InventoryID != inUse.ID {
		return nil, ErrPathRecordNotFound
	}
	return &inUse, nil
}

func checkUnregisteredMembers(request PathRefreshRequest) error {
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
	mode := CaptureFolderWithGaps
	if requireFull || target.id.Type != extid.Filesystem {
		mode = CaptureFolder
	}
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
	// A refusal counts, and a version holds, only what the walk reached.
	read = read.walkedOnly()
	if err := service.paths.RecheckReachable(ctx, reachable); err != nil {
		return PathRefreshResult{}, err
	}
	if read.LeftOut && requireFull {
		return PathRefreshResult{}, service.refuseLeftOut(ctx, read)
	}
	if requireFull {
		// A registered path the read did not reach refuses it too, as
		// settlement would after the version was written: the capture
		// handed such a walk to no version when the lookups found it.
		if err := service.settleRefusal(ctx, read); err != nil {
			return PathRefreshResult{}, err
		}
	}

	version, err := service.prepareVersion(ctx, writer, read)
	if err != nil {
		return PathRefreshResult{}, versionKeptChanging(err)
	}
	if version == nil || version.ReplacedHolder {
		if read.LeftOut {
			// The version could not record what the read left out.
			return PathRefreshResult{}, service.refuseLeftOut(ctx, read)
		}
		return PathRefreshResult{}, ErrPathRecordNotFound
	}
	anchor, found := version.Read.Found[path]
	version.Subtree = refreshedSubtree(anchor)
	result, err := service.publishVersion(ctx, version)
	if err != nil {
		return PathRefreshResult{}, versionKeptChanging(err)
	}
	if !found {
		anchor = ObservationRecord{Coverage: observation.CoverageFull}
	}
	result.FolderRead = &anchor
	return result, nil
}

// refuseLeftOut is the INCOMPLETE_COVERAGE refusal of read, a read of a
// folder that is not registered that left something out and publishes
// nothing, with the counts of the registered paths it serves.
func (service *Refresher) refuseLeftOut(ctx context.Context, read PathRead) error {
	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, read.Path)
	if err != nil {
		return err
	}
	if _, err := read.Settle(rows); err != nil {
		return err
	}
	return errors.New("refresh: a read that left something out settled without being written into a version")
}

// settleRefusal is the refusal settling read, a read of a folder that is
// not registered, would give, with the registered paths it serves as they
// are now (PathRead.Settle); nil when it would publish.
func (service *Refresher) settleRefusal(ctx context.Context, read PathRead) error {
	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, read.Path)
	if err != nil {
		return err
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
