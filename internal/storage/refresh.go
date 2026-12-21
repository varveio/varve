// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// Refresher coordinates synchronous storage observation publication.
type Refresher struct {
	repository RefreshRepository
	resolver   RefreshObserverResolver
	paths      *Service
	now        func() time.Time
}

// NewRefresher creates the storage refresh operation.
func NewRefresher(repository RefreshRepository, resolver RefreshObserverResolver, paths *Service, now func() time.Time) *Refresher {
	if now == nil {
		now = time.Now
	}
	return &Refresher{repository: repository, resolver: resolver, paths: paths, now: now}
}

// refreshSourceKind is where one refresh reads its evidence.
type refreshSourceKind uint8

const (
	refreshSourceLive refreshSourceKind = iota + 1
	refreshSourceInventory
	refreshSourceSwath
)

// refreshSource is the evidence source selected before allocation. handle is
// the captured attached run for refreshSourceInventory; swath is the requested
// import for refreshSourceSwath.
type refreshSource struct {
	kind   refreshSourceKind
	handle InventoryHandleRecord
	swath  *SwathImport
}

// resolveSource binds the selected source's observer.
func (service *Refresher) resolveSource(ctx context.Context, id extid.StorageID, binding RefreshBinding, source refreshSource) (observation.MultiSource, error) {
	switch source.kind {
	case refreshSourceSwath:
		resolver, ok := service.resolver.(SwathRefreshObserverResolver)
		if !ok {
			return nil, apierr.New(apierr.CodeCapabilityUnavailable, "Swath refresh is unavailable", nil)
		}
		observer, _, err := resolver.ResolveSwath(ctx, id, binding, *source.swath)
		if err != nil {
			return nil, err
		}
		return observer, nil
	case refreshSourceInventory:
		resolver, ok := service.resolver.(InventoryRefreshObserverResolver)
		if !ok {
			return nil, apierr.New(apierr.CodeCapabilityUnavailable, "inventory refresh is unavailable", nil)
		}
		observer, err := resolver.ResolveInventory(ctx, id, binding, source.handle)
		if err != nil {
			return nil, err
		}
		return observer, nil
	default:
		return service.resolver.Resolve(ctx, id, binding)
	}
}

// ObservationOf is the observation a refresh publishes for what an
// observer found at one path. Its times are Instants.
func ObservationOf(result observation.Result) ObservationRecord {
	return observationRecord(result)
}

func observationRecord(result observation.Result) ObservationRecord {
	record := ObservationRecord{Kind: result.Kind, Coverage: result.Coverage, UnreadEntriesOnly: result.UnreadEntriesOnly, ObservedAt: Instant(result.ObservedAt), PermissionDeniedCount: result.Exclusions.PermissionDenied, NestedMountCount: result.Exclusions.NestedMount, SymlinkCount: result.Exclusions.Symlink, BudgetCount: result.Exclusions.Budget, IOErrorCount: result.Exclusions.IOError}
	if result.Exact != nil {
		exact := result.Exact
		record.Exact = &ExactRecord{Bytes: exact.Bytes, SizeBytes: &exact.Bytes, ModifiedAt: InstantPtr(exact.ModifiedAt)}
		if result.Kind == observation.KindFile {
			record.Exact.SizeBytes = exact.SizeBytes
			record.Exact.AllocatedBytes = &exact.Bytes
		}
	}
	if result.Stats != nil {
		stats := result.Stats
		record.Stats = &StatsRecord{Count: stats.Count, Bytes: stats.Bytes, ModifiedAt: InstantPtr(stats.ModifiedAt), LeftOut: LeftOut{UnsizedFiles: stats.UnsizedFiles, UnmeasuredEntries: stats.UnmeasuredEntries}}
		record.Stats.SizeBytes = observation.Known(stats.Bytes, stats.Count-stats.UnsizedFiles, stats.UnsizedFiles)
		if result.Kind == observation.KindDirectory {
			// Each file a directory counts has its space on disk (du).
			record.Stats.SizeBytes = stats.SizeBytes
			record.Stats.AllocatedBytes = observation.Known(stats.Bytes, stats.Count, stats.UnmeasuredEntries)
		}
	}

	return record
}
