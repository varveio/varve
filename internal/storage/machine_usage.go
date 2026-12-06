// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// UsageMount is one Filesystem of a machine where the machine's usage report
// places it: Path is the component path where it starts in the machine's
// tree, "" for the tree's root. Registrations are its own registered paths,
// as the Filesystem's own usage report reads them.
type UsageMount struct {
	Filesystem    FilesystemRecord
	Handle        *InventoryHandleRecord
	Path          string
	Registrations []Registration
}

// ID is the mounted Filesystem's storage ID.
func (mount UsageMount) ID() extid.StorageID {
	return filesystemStorageID(mount.Filesystem.ID)
}

// KeyPrefix is where the mounted Filesystem's keys start in the combined
// run: "" for the root, else its path and "/".
func (mount UsageMount) KeyPrefix() string {
	return directoryPrefix(mount.Path)
}

// MountOmission is a reason a usage report leaves out a recorded Filesystem.
type MountOmission string

const (
	// MountNoInventory means the Filesystem has no inventory in use.
	MountNoInventory MountOmission = "no_inventory"
	// MountNamesOnly means the inventory has names without file lengths.
	MountNamesOnly MountOmission = "names_only"
	// MountSamePlace means another usable Filesystem owns the same place.
	MountSamePlace MountOmission = "same_place"
)

// UncountedMount is a Filesystem a machine's usage report could not count, and
// why.
type UncountedMount struct {
	Mount  UsageMount
	Reason MountOmission
}

// placeInTree places each Filesystem where it starts in the machine's tree:
// the machine's Filesystem at "/" is its root, and every other one starts at
// its place relative to that root, in its Data spelling, else as the machine
// shows it; with no Filesystem at "/", relative to the machine's "/". A
// Filesystem without a place is not in the tree. A tie on one path is kept
// for CountMounts, the Filesystem placed as the machine shows it first.
func placeInTree(filesystems []FilesystemRecord, machine storagepath.Machine) []UsageMount {
	spellings := []string{"/"}
	root, relative, found := machine.Resolve("/")
	hasRoot := found && relative == ""
	if hasRoot {
		spellings = machine.Spellings(root, "")
		slices.Reverse(spellings)
	}

	type placed struct {
		mount     UsageMount
		asMachine bool
	}
	var tree []placed
	for index, filesystem := range filesystems {
		if hasRoot && index == root {
			tree = append(tree, placed{mount: UsageMount{Filesystem: filesystem}, asMachine: true})
			continue
		}
		place := machine.Place(index)
		if place == "" {
			continue
		}
		for at, spelling := range spellings {
			if start, ok := storagepath.MachineRelative(spelling, place); ok {
				tree = append(tree, placed{mount: UsageMount{Filesystem: filesystem, Path: start}, asMachine: at == len(spellings)-1})
				break
			}
		}
	}
	slices.SortStableFunc(tree, func(left, right placed) int {
		if order := strings.Compare(left.mount.Path, right.mount.Path); order != 0 {
			return order
		}
		if left.asMachine != right.asMachine {
			if left.asMachine {
				return -1
			}
			return 1
		}
		return cmp.Compare(left.mount.ID().String(), right.mount.ID().String())
	})

	mounts := make([]UsageMount, len(tree))
	for index, item := range tree {
		mounts[index] = item.mount
	}

	return mounts
}

// takingPart keeps the mounts at or below path and those that hold it.
func takingPart(mounts []UsageMount, path string) []UsageMount {
	var kept []UsageMount
	for _, mount := range mounts {
		if componentWithin(mount.Path, path) || componentWithin(path, mount.Path) {
			kept = append(kept, mount)
		}
	}

	return kept
}

// CountMounts decides which of a machine's mounts, in placeInTree's order,
// its usage report counts, given reasons[i], why mount i has no usable listing,
// or "" when it has one. A mount without one is uncounted for that reason;
// of the usable mounts at one place the first counts and the others are
// same_place. It returns the indexes of the counted mounts.
func CountMounts(mounts []UsageMount, reasons []MountOmission) ([]int, []UncountedMount) {
	var counted []int
	var uncounted []UncountedMount
	for index, mount := range mounts {
		switch {
		case reasons[index] != "":
			uncounted = append(uncounted, UncountedMount{Mount: mount, Reason: reasons[index]})
		case len(counted) > 0 && mounts[counted[len(counted)-1]].Path == mount.Path:
			uncounted = append(uncounted, UncountedMount{Mount: mount, Reason: MountSamePlace})
		default:
			counted = append(counted, index)
		}
	}

	return counted, uncounted
}

// componentWithin reports whether the component path lies at or below base,
// "" for the root.
func componentWithin(path, base string) bool {
	return base == "" || path == base || strings.HasPrefix(path, base+"/")
}

// MountedRegistrations places the registered paths of the mounts a machine's
// usage report counts where each starts. A registration at or below the place
// of a deeper mount is that mount's to give, so the containing Filesystem's
// is left out; a mounted root is governed by nothing above it.
func MountedRegistrations(mounts []UsageMount) []Registration {
	var registrations []Registration
	for _, mount := range mounts {
		for _, row := range mount.Registrations {
			row.Path = joinComponents(mount.Path, row.Path)
			if Shadowed(mounts, mount.Path, row.Path) {
				continue
			}
			row.MountedRoot = mount.Path != "" && row.Path == mount.Path
			registrations = append(registrations, row)
		}
	}

	return registrations
}

// Shadowed reports whether path lies at or below the place of a mount
// deeper than place, which owns it: there the mount at place contributes
// nothing.
func Shadowed(mounts []UsageMount, place, path string) bool {
	for _, other := range mounts {
		if len(other.Path) > len(place) && componentWithin(other.Path, place) && componentWithin(path, other.Path) {
			return true
		}
	}

	return false
}

// joinComponents joins two component paths, either "" for a root.
func joinComponents(base, rest string) string {
	switch {
	case base == "":
		return rest
	case rest == "":
		return base
	}

	return base + "/" + rest
}

// MachineUsageInput identifies an inventory at its place in the machine tree.
type MachineUsageInput struct {
	StorageID   extid.StorageID
	InventoryID extid.Payload
	Path        string
	ObservedAt  time.Time
}

// MachineUsageRead carries the mounted scan and the placements it read.
// Reached includes unshadowed listings with no rows. Contributors indexes
// the listings with rows in scope, or all Reached listings for an empty scan.
type MachineUsageRead struct {
	Result        usage.Result
	Registrations []Registration
	Reached       []int
	Contributors  []int
	Reference     int
	UnreadEntries int64
	Uncounted     []UncountedMount
}

// MachineUsageSummary is a combined summary with its listing provenance.
// Its panels' keys are relative to the machine's tree (AbsolutePath).
type MachineUsageSummary struct {
	Summary
	Inputs    []MachineUsageInput
	Reference extid.StorageID
	Uncounted []UncountedMount
	tree      machineUsageTree
}

// AbsolutePath maps a root-relative panel key to its machine address.
func (summary MachineUsageSummary) AbsolutePath(key string) string {
	return summary.tree.absolutePath(key)
}

// ErrNoUsableInventory is a machine usage report source's refusal when no
// mount it was given has a usable inventory; SummarizeMachine answers it
// as INVENTORY_REQUIRED about the machine.
var ErrNoUsableInventory = errors.New("no mount has a usable inventory")

type machineUsageSource interface {
	MachineUsage(context.Context, []UsageMount, usage.Request, func(string) string) (MachineUsageRead, error)
}

// SummarizeMachine counts the selected machine's inventory tree at path,
// with the panels and filters query asks for in the same read.
func (s *Service) SummarizeMachine(ctx context.Context, id extid.MachineID, path string, query UsageQuery) (MachineUsageSummary, error) {
	if err := query.validate(); err != nil {
		return MachineUsageSummary{}, err
	}
	scope, valid := storagepath.MachineScopePath(path)
	if !valid {
		return MachineUsageSummary{}, apierr.New(apierr.CodeInvalidPath, "invalid absolute machine path", map[string]any{"path": path})
	}
	source, ok := s.usages.(machineUsageSource)
	if !ok {
		return MachineUsageSummary{}, apierr.New(apierr.CodeUnavailable, "machine usage report producer is unavailable", nil)
	}

	operationCtx, cancel := context.WithTimeout(ctx, UsageTimeout)
	defer cancel()
	summary, err := s.summarizeMachine(operationCtx, source, id, scope, query)
	if ctx.Err() != nil {
		return MachineUsageSummary{}, ctx.Err()
	}
	if operationCtx.Err() != nil {
		return MachineUsageSummary{}, apierr.New(apierr.CodeUnavailable, "machine usage report exceeded its time limit", nil)
	}

	return summary, err
}

func (s *Service) summarizeMachine(ctx context.Context, source machineUsageSource, id extid.MachineID, absolute string, query UsageQuery) (MachineUsageSummary, error) {
	tree, err := s.machineUsageTree(ctx, id)
	if err != nil {
		return MachineUsageSummary{}, err
	}
	path := tree.relativePath(absolute)
	mounts := takingPart(tree.mounts, path)
	for i := range mounts {
		mount := &mounts[i]
		mount.Handle, err = s.inventoryHandle(ctx, mount.ID())
		if err != nil {
			return MachineUsageSummary{}, err
		}
		if mount.Handle == nil {
			continue
		}
		mount.Registrations, err = s.repository.ListUsageRegistrations(ctx, mount.ID())
		if err != nil {
			return MachineUsageSummary{}, err
		}
	}

	input := usage.Request{
		Scope:              directoryPrefix(path),
		Components:         true,
		FilesystemMeasures: true,
		Ranking:            usage.RankByAllocation,
	}
	// The source places each mount's registrations itself.
	query.apply(&input, path)
	read, err := source.MachineUsage(ctx, mounts, input, tree.absolutePath)
	if errors.Is(err, ErrNoUsableInventory) {
		return MachineUsageSummary{}, InventoryRequired(id.Owner(), ReasonNoInventory, "machine usage report requires an attached inventory of one of its Filesystems")
	}
	if err != nil {
		return MachineUsageSummary{}, err
	}

	reference := mounts[read.Reference]
	summary := MachineUsageSummary{Reference: reference.ID(), Uncounted: read.Uncounted}
	for _, i := range read.Contributors {
		mount := mounts[i]
		summary.Inputs = append(summary.Inputs, MachineUsageInput{
			StorageID:   mount.ID(),
			InventoryID: *mount.Handle.InventoryID,
			Path:        tree.absolutePath(mount.Path),
			ObservedAt:  listingFinishedAt(mount.Handle),
		})
	}

	result := read.Result
	scoped := filePatternMeasure(result.Scoped, true)
	panels := UsagePanels{Result: result}
	if requested := result.RequestedTree; requested != nil {
		result.Scope = input.Scope
		result.Direct = requested.Direct
		result.Children = requested.Children
		result.Heaviest = requested.Heaviest
	}
	if !query.Filter.IsEmpty() {
		result.Scoped = result.Total
	}
	if err := panels.addTags(nil, true); err != nil {
		return MachineUsageSummary{}, err
	}
	children := result.Children
	result.Children = childrenToDepth(children, query.Depth)
	summary.Summary = inventorySummary(path, reference.Handle, result, true)
	summary.UnreadEntries = read.UnreadEntries
	if err := s.machineUsageCoverage(ctx, &summary, mounts, read.Contributors); err != nil {
		return MachineUsageSummary{}, err
	}

	if result.UncertainBoundary || result.UncountedEntries > 0 {
		summary.Truncated, summary.UnreadEntriesOnly = true, nil
	}
	summary.Kind, summary.Entry, err = s.machineUsageTarget(ctx, path, scoped, mounts, read.Reached)
	if err != nil {
		return MachineUsageSummary{}, err
	}
	if query.Largest {
		input.Registrations = read.Registrations
		summary.Largest, err = summaryLargest(summary.Summary, result.Scoped, result.Heaviest, children, input, nil)
		if err != nil {
			return MachineUsageSummary{}, err
		}
	}
	summary.absolutePaths(tree)
	summary.Panels, summary.tree = panels, tree
	return summary, nil
}

// machineUsageTree places recorded Filesystems in the boot volume's
// component tree when there is one, and otherwise under "/".
type machineUsageTree struct {
	machine storagepath.Machine
	root    string
	mounts  []UsageMount
}

func (s *Service) machineUsageTree(ctx context.Context, id extid.MachineID) (machineUsageTree, error) {
	all, err := s.repository.ListFilesystems(ctx)
	if err != nil {
		return machineUsageTree{}, err
	}

	var filesystems []FilesystemRecord
	var places []storagepath.MachineFilesystem
	for _, filesystem := range all {
		if filesystem.Machine.ID != id.Payload {
			continue
		}
		place := MachineFilesystemFromLocator(filesystem.CurrentLocator, storagepath.NativeWindows, filesystem.BootVolumeGroup)
		if scope, ok := storagepath.MachineScopePath(place.Root); ok {
			place.Root = scope
		}
		filesystems = append(filesystems, filesystem)
		places = append(places, place)
	}

	machine := storagepath.NewMachine(places)
	root := "/"
	if index, relative, ok := machine.Resolve("/"); ok && relative == "" {
		root = machine.Place(index)
	}

	return machineUsageTree{machine: machine, root: root, mounts: placeInTree(filesystems, machine)}, nil
}

func (tree machineUsageTree) relativePath(absolute string) string {
	if rest, ok := storagepath.MachineRelative(tree.root, tree.machine.DataSpelling(absolute)); ok {
		return rest
	}

	return strings.TrimPrefix(absolute, "/")
}

// absolutePath chooses the machine's firmlink spelling when it leads back
// to the same relative key. Otherwise it uses the recorded Data spelling
// for keys whose root-relative spelling would name a different place.
func (tree machineUsageTree) absolutePath(relative string) string {
	absolute := "/" + relative
	if tree.root == "/" || relative == "" {
		return absolute
	}
	data := tree.root + absolute
	if spelling, ok := tree.machine.MachineSpelling(data); ok && tree.relativePath(spelling) == relative {
		return spelling
	}
	if tree.relativePath(absolute) == relative {
		return absolute
	}

	return data
}

func (s *Service) machineUsageCoverage(ctx context.Context, summary *MachineUsageSummary, mounts []UsageMount, contributors []int) error {
	reader, ok := s.repository.(usageInventoryRecordReader)
	if !ok {
		return apierr.New(apierr.CodeUnavailable, "inventory record reader unavailable", nil)
	}

	summary.Truncated = summary.UnreadEntries > 0
	seen := make(map[extid.Payload]bool)
	var unreadOnly int64
	allShortfallsCounted := true
	for _, i := range contributors {
		id := *mounts[i].Handle.InventoryID
		if seen[id] {
			continue
		}
		seen[id] = true

		// A listing of one prefix lists a part of its Filesystem, so what
		// it leaves out is no count of unread entries, whatever coverage
		// the listing has of its own folder.
		if mounts[i].Handle.ScopePrefix != "" {
			summary.Truncated = true
			allShortfallsCounted = false
		}

		record, err := reader.GetInventoryRecord(ctx, id)
		if err != nil {
			return err
		}
		if record.Result == nil || record.Result.Coverage != InventoryCoverageFull {
			summary.Truncated = true
			if record.Result == nil || record.Result.UnreadEntriesOnly == nil {
				allShortfallsCounted = false
			} else {
				unreadOnly += *record.Result.UnreadEntriesOnly
			}
		}
	}
	if allShortfallsCounted && unreadOnly > 0 && unreadOnly == summary.UnreadEntries {
		summary.UnreadEntriesOnly = &unreadOnly
	}

	return nil
}

func (s *Service) machineUsageTarget(ctx context.Context, path string, scoped SummaryMeasure, mounts []UsageMount, reached []int) (*EntryKind, *EntryExact, error) {
	if path == "" || scoped.Files > 0 {
		return new(EntryKindDirectory), nil, nil
	}
	for _, index := range reached {
		if mounts[index].Path != path && componentWithin(mounts[index].Path, path) {
			return new(EntryKindDirectory), nil, nil
		}
	}
	for _, index := range reached {
		mount := mounts[index]
		if relative, ok := storagepath.MachineRelative("/"+mount.Path, "/"+path); ok {
			return s.usageTarget(ctx, mount.ID(), relative, *mount.Handle, scoped)
		}
	}

	return nil, nil, nil
}

// absolutePaths writes the combined tree's root-relative keys as machine paths.
func (summary *MachineUsageSummary) absolutePaths(tree machineUsageTree) {
	summary.Path = tree.absolutePath(summary.Path)
	absoluteSummaryChildren(summary.Children, tree)
	for i := range summary.Registered {
		summary.Registered[i].Path = tree.absolutePath(summary.Registered[i].Path)
	}
	for i := range summary.Largest {
		summary.Largest[i].Path = tree.absolutePath(summary.Largest[i].Path)
	}
}

func absoluteSummaryChildren(children []SummaryChild, tree machineUsageTree) {
	for i := range children {
		children[i].Path = tree.absolutePath(children[i].Path)
		absoluteSummaryChildren(children[i].Children, tree)
	}
}
