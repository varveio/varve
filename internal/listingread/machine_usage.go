// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// MachineUsage combines selected inventory leases, in one read admitted
// (Options.Admit). The machine path is used only to scope their recorded
// keys.
func (source *listingSource) MachineUsage(ctx context.Context, mounts []explore.UsageMount, request usage.Request, panelPath func(string) string) (explore.MachineUsageRead, error) {
	return admitted(ctx, source.limits, func(ctx context.Context) (explore.MachineUsageRead, error) {
		return source.machineUsage(ctx, mounts, request, panelPath)
	})
}

// machineUsage is MachineUsage, admitted.
func (source *listingSource) machineUsage(ctx context.Context, mounts []explore.UsageMount, request usage.Request, panelPath func(string) string) (explore.MachineUsageRead, error) {
	listings := make([]usageListing, len(mounts))
	defer func() {
		for _, listing := range listings {
			if listing.close != nil {
				listing.close()
			}
		}
	}()

	reasons := make([]explore.MountOmission, len(mounts))
	for i, mount := range mounts {
		if mount.Handle == nil {
			reasons[i] = explore.MountNoInventory
			continue
		}
		listing, err := source.openMountListing(ctx, mount)
		if err != nil {
			return explore.MachineUsageRead{}, usageFailure(ctx, err)
		}
		listings[i] = listing
		if listing.namesOnly {
			reasons[i] = explore.MountNamesOnly
		}
	}
	selected, uncounted := explore.CountMounts(mounts, reasons)
	if len(selected) == 0 {
		return explore.MachineUsageRead{}, explore.ErrNoUsableInventory
	}

	counted := make([]explore.UsageMount, len(selected))
	for i, index := range selected {
		counted[i] = mounts[index]
	}
	path := strings.TrimSuffix(request.Scope, "/")
	var placed []usage.Mount
	var read []usageListing
	var reached []int
	for _, index := range selected {
		mount := mounts[index]
		if explore.Shadowed(counted, mount.Path, path) {
			continue
		}
		if mount.Handle.InventoryID == nil || mount.Handle.ListingFinishedAt == nil || mount.Handle.ListingFinishedAt.IsZero() {
			return explore.MachineUsageRead{}, apierr.New(apierr.CodeUnavailable, "machine usage report inventory lacks its recorded identity or listing finish", nil)
		}

		listing := listings[index]
		placed = append(placed, usage.Mount{
			Path: mount.KeyPrefix(), Objects: listing.run.Objects,
			RootAllocatedBytes: listing.run.RootAllocatedBytes, BelowRoot: listing.run.BelowRoot,
		})
		read = append(read, listing)
		reached = append(reached, index)
	}

	request.Registrations = explore.MountedRegistrations(counted)
	result, contributors, reference, err := source.computeMounted(ctx, placed, read, mounts, reached, request, panelPath)
	if err != nil {
		return explore.MachineUsageRead{}, usageFailure(ctx, err)
	}

	var unread int64
	seen := make(map[extid.Payload]bool)
	for _, i := range contributors {
		id := *mounts[i].Handle.InventoryID
		if !seen[id] {
			unread += listings[i].run.UnreadEntries
			seen[id] = true
		}
	}

	return explore.MachineUsageRead{
		Result:        result,
		Registrations: request.Registrations,
		Reached:       reached,
		Contributors:  contributors,
		Reference:     reference,
		UnreadEntries: unread,
		Uncounted:     uncounted,
	}, nil
}

func (source *listingSource) openMountListing(ctx context.Context, mount explore.UsageMount) (usageListing, error) {
	inventory, err := filesystemInventorySource(mount.Filesystem.CurrentLocator, mount.Filesystem.OnRecordMachine)
	if err != nil {
		return usageListing{}, err
	}

	return source.openUsageListing(ctx, inventory, mount.ID(), *mount.Handle, usage.Request{FilesystemMeasures: true})
}

// computeMounted counts the scope first relative to the oldest placed
// listing, then from the oldest actual contributor if the time changes.
func (source *listingSource) computeMounted(ctx context.Context, placed []usage.Mount, read []usageListing, mounts []explore.UsageMount, reached []int, request usage.Request, panelPath func(string) string) (usage.Result, []int, int, error) {
	objects := &mountedUsageScan{MountedObjects: usage.Mounted(placed), panelPath: panelPath}
	// The machine's root entry is of no listing, and no figure counts it,
	// unless a Filesystem there lists it.
	run := usage.Run{Objects: objects, BelowRoot: true}
	for _, mount := range placed {
		if mount.Path == "" {
			run.RootAllocatedBytes, run.BelowRoot = mount.RootAllocatedBytes, mount.BelowRoot
			break
		}
	}

	first := oldestListing(mounts, reached)
	request.Reference = *mounts[first].Handle.ListingFinishedAt
	result, err := source.computeUsage(ctx, run, request, read)
	if err != nil {
		return usage.Result{}, nil, 0, err
	}

	var contributors []int
	for i, yielded := range objects.requested {
		if yielded {
			contributors = append(contributors, reached[i])
		}
	}
	if len(contributors) == 0 {
		contributors = reached
	}
	reference := oldestListing(mounts, contributors)
	finish := *mounts[reference].Handle.ListingFinishedAt
	if !finish.Equal(request.Reference) {
		request.Reference = finish
		result, err = source.computeUsage(ctx, run, request, read)
	}

	return result, contributors, reference, err
}

// mountedUsageScan retains the first successful scan's contributors.
// A collapsed rescan can omit rows at the original scope.
type mountedUsageScan struct {
	*usage.MountedObjects
	requested []bool
	panelPath func(string) string
}

var _ usage.PanelPathResolver = (*mountedUsageScan)(nil)

// PanelPath maps a mounted key to the bytes used to rank panel rows.
func (scan *mountedUsageScan) PanelPath(key string) string {
	return scan.panelPath(key)
}

func (scan *mountedUsageScan) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(usage.Batch) error) error {
	err := scan.MountedObjects.ScanBatches(ctx, prefix, workers, fn)
	if err == nil && scan.requested == nil {
		scan.requested = scan.Yielded()
	}

	return err
}

func oldestListing(mounts []explore.UsageMount, considered []int) int {
	oldest := considered[0]
	for _, i := range considered[1:] {
		left, right := mounts[i], mounts[oldest]
		finish, earliest := left.Handle.ListingFinishedAt, right.Handle.ListingFinishedAt
		// One selected inventory per Filesystem, so different candidates
		// cannot tie on storage ID.
		if finish.Before(*earliest) || finish.Equal(*earliest) && left.ID().String() < right.ID().String() {
			oldest = i
		}
	}

	return oldest
}
