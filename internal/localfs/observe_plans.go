// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
)

// treeLister is what a refresh asks of the tree it observes: the live
// Filesystem, or an inventory presented as that tree (inventoryTree).
type treeLister interface {
	Lookup(ctx context.Context, key []byte) (listing.LookupResult, error)
	Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error)
}

// listedRoot is what a refresh knows of the Filesystem root, which no
// lister hands on an entry for: its device, which decides whether a
// directory is on another one, and its own blocks. Either is nil when
// unknown: no directory is then on the root's device, and the root's own
// blocks are in no total.
type listedRoot struct {
	device    *uint64
	allocated *int64
}

// refreshPlans is one refresh's captured registered paths: the addressed
// path first, then the paths under it.
type refreshPlans struct {
	reachedEnd bool
	rootDevice *uint64
	boundaries DirectoryStops
	plans      []refreshPlan
	// tally sums the walk's entries for every directory plan on the root's
	// device, one prefix per directory key; nil until a walk starts.
	tally          *du.Tally
	maxLinkedFiles int
	// entries counts every entry tallied, the addressed directory's own
	// included; charged counts those the entry limit counts, the entries
	// below the addressed path.
	entries int64
	charged int64
	// indexes finds a plan by its path, to mark the plans the walk reached.
	indexes map[string]int
	// folders is, under a limit of the request, every folder the walk met,
	// by key, and what the walk knows of it. It is nil without one: the
	// tally's own stop counts no folder over budget.
	folders map[string]folderState
	// metAs is, under a limit, the identity of each folder the walk met as
	// its entry carried it, when it carried one whole.
	metAs map[string]folderIdentity

	// counted is the batch the tally is fed, reused between batches.
	counted []listing.Entry
}

// folderState is what a limited walk knows of a folder it met.
type folderState uint8

const (
	// folderMet is a folder the walk met and had not entered.
	folderMet folderState = iota
	// folderEntered is a folder the walk entered, or went past as unread.
	folderEntered
	// folderEmpty is a folder the walk met that holds nothing: whether or
	// not the walk entered it, it left nothing out.
	folderEmpty
)

// folderIdentity is a folder's device, inode and space on disk as a walk
// handed on its entry: what tells the folder the walk met from another
// put at its path since.
type folderIdentity struct {
	device    uint64
	inode     uint64
	allocated int64
}

// identityOf is a folder entry's identity, false when it lacks a part.
func identityOf(entry listing.Entry) (folderIdentity, bool) {
	if entry.Device == nil || entry.Inode == nil || entry.AllocatedBytes == nil {
		return folderIdentity{}, false
	}
	return folderIdentity{device: *entry.Device, inode: *entry.Inode, allocated: *entry.AllocatedBytes}, true
}

// refreshPlan is one registered path's observation as it is gathered.
type refreshPlan struct {
	path        string
	key         string
	kind        observation.Kind
	exact       *observation.Exact
	meaningful  bool
	otherDevice bool
	blocked     bool
	// unresolved is whether the plan's lookup could not say what is at
	// its path, for any reason (listing.LookupUnknown), or found an entry
	// of unknown kind: a strict capture walks nothing above it
	// (unreachedUnder).
	unresolved bool
	// walked is whether the walk handed on the plan's own entry.
	walked bool
	// allocated is a directory's own blocks from its lookup, or the root's
	// from what the refresh knows of it; nil when unknown.
	allocated *int64
	coverage  planCoverage
}

// planCoverage is whether a plan's observation is truncated, and why.
type planCoverage struct {
	unread         int64
	otherShortfall bool
	truncated      bool
	exclusions     observation.Exclusions

	// placed is how many places the inventory records at, under or above
	// the plan's path, when it records each that bears on it
	// (refreshPlans.located); nil otherwise.
	placed *int64
}

func newRefreshPlans(target observation.Target, paths []string) (*refreshPlans, error) {
	if len(paths) == 0 || paths[0] != target.Path {
		return nil, errors.New("localfs: captured targets must begin with the addressed prefix")
	}

	refresh := &refreshPlans{plans: make([]refreshPlan, len(paths)), indexes: make(map[string]int, len(paths))}
	for index, path := range paths {
		if err := validateCanonicalPath(path); err != nil {
			return nil, err
		}
		if index > 0 && !containsPath(target.Path, path) {
			return nil, errors.New("localfs: captured target is outside the addressed prefix")
		}
		refresh.plans[index] = refreshPlan{path: path, key: directoryKey(path)}
		refresh.indexes[path] = index
	}

	return refresh, nil
}

// lookUp decides each plan's kind by a lookup of its path, the root's
// being its directory. When the addressed path itself was not reached, no
// walk runs, so every directory below it is truncated.
func (refresh *refreshPlans) lookUp(ctx context.Context, lister treeLister, root listedRoot) error {
	refresh.rootDevice = root.device
	var unreached error
	for index := range refresh.plans {
		plan := &refresh.plans[index]
		if plan.path == "" {
			plan.kind, plan.meaningful = observation.KindDirectory, true
			if root.allocated != nil {
				allocated := *root.allocated
				plan.allocated = &allocated
			}
			continue
		}

		found, err := lister.Lookup(ctx, []byte(plan.path))
		if err != nil {
			return err
		}
		plan.observe(found, root.device)
		if index == 0 && !plan.meaningful {
			unreached = found.Reason
		}
	}

	if !refresh.plans[0].meaningful && !refresh.plans[0].blocked {
		refresh.unread(refresh.plans[0].key, unreached)
	}

	return nil
}

// cascadeAbsence publishes absent every plan below one whose lookup found
// what cannot hold descendants. Only a lookup of the live tree proves that:
// a refresh from an inventory never runs it, and publishes no absence.
func (refresh *refreshPlans) cascadeAbsence() {
	for _, plan := range refresh.plans {
		if !plan.meaningful || !cascadesAbsence(plan.kind) {
			continue
		}
		for index := range refresh.plans {
			if refresh.plans[index].path != plan.path && containsPath(plan.path, refresh.plans[index].path) {
				refresh.plans[index].setAbsent()
			}
		}
	}
}

// observe records what a lookup found at the plan's path. A path the
// lookup did not reach stays unpublished, with why as a diagnostic. A
// directory's device must be known before the walk can enter it.
func (plan *refreshPlan) observe(found listing.LookupResult, rootDevice *uint64) {
	switch found.State {
	case listing.LookupAbsent:
		plan.setAbsent()
		return
	case listing.LookupUnknown:
		plan.unresolved = true
		// A path the listing left out by design, as its own output, is not
		// reached either: the inventory proves nothing there.
		plan.blocked = errors.Is(found.Reason, listing.ErrOtherDevice) || errors.Is(found.Reason, errInventoryUnresolved) ||
			errors.Is(found.Reason, errInventoryExcluded)
		plan.coverage.exclude(found.Reason, true)
		return
	}

	entry := found.Entry
	plan.meaningful = true
	switch {
	case entry.Kind == listing.KindFile && entry.AllocatedBytes != nil:
		plan.kind = observation.KindFile
		plan.exact = &observation.Exact{Bytes: *entry.AllocatedBytes, SizeBytes: entry.Size, ModifiedAt: entry.LastModified}
	case entry.Kind == listing.KindDir:
		plan.kind = observation.KindDirectory
		plan.otherDevice = !sameDevice(entry.Device, rootDevice)
		if plan.otherDevice {
			plan.coverage.exclude(deviceStop(entry.Device, rootDevice), false)
		} else if entry.AllocatedBytes != nil {
			allocated := *entry.AllocatedBytes
			plan.allocated = &allocated
		}
	case entry.Kind == listing.KindSymlink:
		plan.kind = observation.KindSymlink
		plan.coverage.exclusions.Symlink = 1
	case entry.Kind == listing.KindOther, entry.Kind == listing.KindHardlink:
		plan.kind = observation.KindOther
	default:
		plan.meaningful = false
		plan.blocked = entry.Kind == listing.KindUnknown
		plan.unresolved = true
		plan.coverage.exclusions.IOError = 1
	}
}

// sameDevice reports whether an entry's device is known to be the root's.
func sameDevice(device, rootDevice *uint64) bool {
	return device != nil && rootDevice != nil && *device == *rootDevice
}

func (plan *refreshPlan) setAbsent() {
	*plan = refreshPlan{path: plan.path, key: plan.key, kind: observation.KindAbsent, meaningful: true}
}

// walkable reports whether the addressed path is a directory the walk
// may enter: one on the root's device.
func (refresh *refreshPlans) walkable() bool {
	addressed := refresh.plans[0]
	return addressed.meaningful && addressed.kind == observation.KindDirectory && !addressed.otherDevice
}

// containsPath reports whether path is scope or lies below it, component
// by component.
func containsPath(scope, path string) bool {
	return scope == "" || path == scope || strings.HasPrefix(path, scope+"/")
}

func cascadesAbsence(kind observation.Kind) bool {
	return kind == observation.KindAbsent || kind == observation.KindFile || kind == observation.KindSymlink || kind == observation.KindOther
}

func validateCanonicalPath(path string) error {
	if utf8.ValidString(path) && !strings.ContainsRune(path, '\x00') && !strings.HasPrefix(path, "/") && !strings.HasSuffix(path, "/") && !strings.Contains(path, "//") {
		if path == "" {
			return nil
		}
		valid := true
		for _, component := range strings.Split(path, "/") {
			if component == "" || component == "." || component == ".." {
				valid = false
				break
			}
		}
		if valid {
			return nil
		}
	}

	return apierr.New(apierr.CodeInvalidPath, "prefix is not canonical", nil)
}
