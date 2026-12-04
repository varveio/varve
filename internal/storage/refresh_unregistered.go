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
func (service *Refresher) UnregisteredRefreshInventory(ctx context.Context, id extid.StorageID, path string) (*InventoryInUse, error) {
	_, err := service.paths.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if !errors.Is(err, ErrPathRecordNotFound) {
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

// refreshUnregistered publishes only through the captured inventory version.
func (service *Refresher) refreshUnregistered(ctx context.Context, target pathStorage, path string, request PathRefreshRequest, inUse InventoryInUse, reachable ReachableRoot, observer observation.MultiSource, writer RangeVersionWriter) (PathRefreshResult, error) {
	if writer == nil {
		return PathRefreshResult{}, ErrPathRecordNotFound
	}
	captured, err := writer.CaptureRange(ctx, target.id, path, inUse, true)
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
	if read.LeftOut {
		rows, err := service.repository.RegisteredPathsUnder(ctx, target.id, path)
		if err != nil {
			return PathRefreshResult{}, err
		}
		_, err = read.Settle(rows)
		return PathRefreshResult{}, err
	}

	version, err := service.prepareVersion(ctx, writer, read)
	if err != nil {
		return PathRefreshResult{}, versionKeptChanging(err)
	}
	if version == nil || version.ReplacedHolder {
		return PathRefreshResult{}, ErrPathRecordNotFound
	}
	version.Subtree = refreshedSubtree(version.Read.Found[path])
	result, err := service.publishVersion(ctx, version)
	return result, versionKeptChanging(err)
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
