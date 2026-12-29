// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// Refresher coordinates synchronous storage observation publication.
type Refresher struct {
	repository RefreshRepository
	resolver   RefreshResolver
	paths      RefreshSupport
	now        func() time.Time

	// patchTurn serializes client refresh patch applications so one patch is
	// applied at a time while others wait within their 30-minute deadline.
	patchTurn chan struct{}

	// patchAllowance bounds a client refresh patch completion from DropOff.Open
	// until publication begins; defaults to defaultPatchAllowance (30 minutes).
	patchAllowance time.Duration

	// onPatchTurnWait is an optional test hook called before blocking on
	// patchTurn.
	onPatchTurnWait func()
}

// RefreshSupport is what a Refresher asks of the service whose registered
// paths it refreshes (*Service): that a Filesystem of this machine is
// reachable before a live read, and still on the same volume before the
// read publishes, and the snapshot of a Bucket's stored figures that the count
// of a new version keeps exact. Placement, CheckListingRead, and ScanFileLimit
// state what the server may read itself and its Bucket scan bound.
type RefreshSupport interface {
	CheckReachable(ctx context.Context, id extid.StorageID) (ReachableRoot, error)
	RecheckReachable(ctx context.Context, first ReachableRoot) error
	UpdatableFiguresSource(ctx context.Context, id extid.StorageID) (*FiguresSource, error)
	Placement() Placement
	CheckListingRead(ctx context.Context, location string) error
	ScanFileLimit() int64
}

var _ RefreshSupport = (*Service)(nil)

// NewRefresher creates the storage refresh operation. resolver, which
// binds every read's observer, and paths, the service whose registered
// paths it refreshes, are required.
func NewRefresher(repository RefreshRepository, resolver RefreshResolver, paths RefreshSupport, now func() time.Time) *Refresher {
	if now == nil {
		now = time.Now
	}
	return &Refresher{
		repository:     repository,
		resolver:       resolver,
		paths:          paths,
		now:            now,
		patchTurn:      make(chan struct{}, 1),
		patchAllowance: defaultPatchAllowance,
	}
}

// SetPatchAllowance sets the time limit for a client patch completion from
// opening the drop-off until publication begins. For tests.
func (service *Refresher) SetPatchAllowance(allowance time.Duration) {
	service.patchAllowance = allowance
}

// SetOnPatchTurnWait sets a hook invoked just before blocking on the patch
// application turn. For tests.
func (service *Refresher) SetOnPatchTurnWait(hook func()) {
	service.onPatchTurnWait = hook
}

// Now is the time by the clock that stamps when a read began and ended.
func (service *Refresher) Now() time.Time {
	return service.now()
}

// Placement reports where this host reads storage from.
func (service *Refresher) Placement() Placement {
	return service.paths.Placement()
}

// CheckListingRead reports whether this host may read the listing at location.
func (service *Refresher) CheckListingRead(ctx context.Context, location string) error {
	return service.paths.CheckListingRead(ctx, location)
}

// refreshSourceKind is where one refresh reads its evidence.
type refreshSourceKind uint8

const (
	refreshSourceLive refreshSourceKind = iota + 1
	refreshSourceInventory
)

// refreshSource is the evidence source selected before allocation. handle is
// the captured attached run for refreshSourceInventory.
type refreshSource struct {
	kind   refreshSourceKind
	handle InventoryHandleRecord
}

// resolveSource binds the selected source's observer.
func (service *Refresher) resolveSource(ctx context.Context, id extid.StorageID, binding RefreshBinding, source refreshSource) (observation.MultiSource, error) {
	if source.kind == refreshSourceInventory {
		return service.resolver.ResolveInventory(ctx, id, binding, source.handle)
	}
	return service.resolver.Resolve(ctx, id, binding)
}

// ObservationOf is the observation a refresh publishes for what an
// observer found at one path. Its times are Instants.
func ObservationOf(result observation.Result) ObservationRecord {
	return observationRecord(result)
}

func observationRecord(result observation.Result) ObservationRecord {
	observedAt := Instant(result.ObservedAt)
	record := ObservationRecord{
		Kind:                  result.Kind,
		Coverage:              result.Coverage,
		UnreadEntriesOnly:     result.UnreadEntriesOnly,
		ObservedAt:            observedAt,
		CurrentThroughAt:      ComputeCurrentThrough(observedAt, false),
		PermissionDeniedCount: result.Exclusions.PermissionDenied,
		NestedMountCount:      result.Exclusions.NestedMount,
		SymlinkCount:          result.Exclusions.Symlink,
		BudgetCount:           result.Exclusions.Budget,
		IOErrorCount:          result.Exclusions.IOError,
	}
	if !result.StartedAt.IsZero() {
		record.ObservedFrom = InstantPtr(&result.StartedAt)
	}
	if result.Exact != nil {
		exact := result.Exact
		record.Exact = &ExactRecord{Bytes: exact.Bytes, SizeBytes: &exact.Bytes, ModifiedAt: InstantPtr(exact.ModifiedAt)}
		if result.Kind == observation.KindFile {
			record.Exact.SizeBytes = exact.SizeBytes
			if exact.AllocationUnavailable {
				record.Exact.AllocatedBytes = nil
				record.Exact.Bytes = ShownBytes(exact.SizeBytes, nil)
			} else {
				record.Exact.AllocatedBytes = &exact.Bytes
			}
		}
	}
	if result.Stats != nil {
		stats := result.Stats
		record.Stats = &StatsRecord{Count: stats.Count, Bytes: stats.Bytes, ModifiedAt: InstantPtr(stats.ModifiedAt), LeftOut: LeftOut{UnsizedFiles: stats.UnsizedFiles, UnmeasuredEntries: stats.UnmeasuredEntries}}
		record.Stats.SizeBytes = observation.Known(stats.Bytes, stats.Count-stats.UnsizedFiles, stats.UnsizedFiles)
		if result.Kind == observation.KindDirectory {
			record.Stats.SizeBytes = stats.SizeBytes
			if stats.AllocationUnavailable {
				record.Stats.AllocatedBytes = nil
				record.Stats.Bytes = ShownBytes(stats.SizeBytes, nil)
			} else {
				// Each file a directory counts has its space on disk (du).
				record.Stats.AllocatedBytes = observation.Known(stats.Bytes, stats.Count, stats.UnmeasuredEntries)
			}
		}
	}

	return record
}
