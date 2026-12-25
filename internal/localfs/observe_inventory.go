// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// Inventory is a Filesystem inventory a refresh may read in place of the
// tree. The caller has admitted it as a listing of the whole Filesystem,
// kept to its root's filesystem (one_file_system), that reached the end of
// its scope and read each entry's stat.
type Inventory struct {
	// MaxLinkedFiles limits distinct hard-linked files tracked by a refresh.
	// Zero uses the tally's default limit.
	MaxLinkedFiles int

	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	// RootAllocatedBytes is the manifest's allocation for the root itself.
	RootAllocatedBytes *int64

	// Lister reads the opened inventory. The caller closes it.
	Lister swathsource.Lister

	// Excluded are the keys the listing left out by design, such as its own
	// output folder: a directory's key ends in "/" and stands for its
	// subtree. They are not part of the listed tree: a path at or inside one
	// is not reached, and nothing that holds one is truncated for it.
	Excluded []string

	// Unreadable is how many entries the listing could not read. A listing
	// does not say which: a directory it could not open keeps its own row,
	// unmarked, with no rows below it. So when it is not 0, every path the
	// refresh finds something at, a file as a directory, is truncated with
	// it as its io_error count, exact for the root and, on any other path,
	// entries unread somewhere in the listing, not necessarily there;
	// unless Gaps.
	Unreadable int64

	// Gaps, when not nil, says which of the inventory's Unreadable entries
	// bear on a path, as a listing that records their places, or a version
	// holding a refreshed range that records places, records them. Then
	// only a path it reports a gap for is truncated for them, with the
	// number of places that bear on it as its io_error count, or
	// Unreadable where it reads a key whose entries are counted alone;
	// every other path has the coverage its own entries give it.
	Gaps GapReader

	// Read says that a live read of the paths observed wrote them into the
	// inventory, with each place it could not read (Gaps). Each counts by its
	// reason, as that read counted it.
	Read bool

	// ListedAt is when the listing was published. Every observation is
	// started and observed then.
	ListedAt time.Time

	// OpenRootDevice opens the root on this server and returns its device,
	// or nil when that is not known. RootDevice calls it only when the
	// listing shows no device for the root. It is nil when the root is not
	// this server's to open.
	OpenRootDevice func(context.Context) *uint64
}

// RootDevice is the device of the root, for which the listing has no row,
// that a refresh from the inventory compares each listed directory's with,
// to stop where a live walk stops. The listing's own comes first, since a
// listing of another machine's tree, or one whose device numbers have
// changed since, is compared with the devices it recorded: that of a
// directory it entered (InventoryRootDevice). A file directly in the root
// does not show it, since it may be mounted from another device. When the
// listing shows none, as when its root holds only files and empty
// directories, it is OpenRootDevice's, so that an empty directory on the
// root's device is a plain directory; nil without it.
func (inventory Inventory) RootDevice(ctx context.Context) (*uint64, error) {
	device, err := InventoryRootDevice(ctx, inventory.Lister)
	if err != nil || device != nil {
		return device, err
	}

	if inventory.OpenRootDevice == nil {
		return nil, nil
	}
	return inventory.OpenRootDevice(ctx), nil
}

// ObserveInventory observes the addressed Prefix and every captured
// registered path under it from an inventory, by the rules ObserveMany
// applies to the tree: the same lookups, walk, du tally, exclusion counters
// and results, run over the inventory presented as that tree
// (inventoryTree). It takes no entry or time limit: an inventory is read
// whole. The tally's limit on hard-linked files stops it as it stops a live
// walk, with every directory truncated.
//
// It differs from ObserveMany in what only the tree can say:
//
//   - It publishes nothing absent. A path the listing does not hold is not
//     reached, whatever the reason: the listing may spell it otherwise, may
//     be of another machine's tree at the same root, or may be damaged. No
//     path is made absent for lying below a file either.
//   - The root's own blocks come from the manifest. When they are missing,
//     the root's space on disk is unknown. Missing root allocation alone
//     does not truncate coverage.
//   - The root's device, which decides where the walk stops, is the device
//     of a directory the listing entered, or else the root's as this server
//     opens it (Inventory.RootDevice). Without either, no directory is
//     known to be on the root's device, and every directory truncates
//     coverage for its unknown device.
//   - Entries the listing could not read have no place in it, so they
//     truncate every directory it measures (Inventory.Unreadable), where a
//     live walk truncates only the paths that hold what it could not read.
//     An inventory that records where each lies truncates only the paths
//     a recorded place bears on (Inventory.Gaps); the places its walk
//     hands on are counted that way, never as a live walk's.
//
// A read of the inventory that fails is returned as the reader's error and
// publishes nothing.
func ObserveInventory(ctx context.Context, inventory Inventory, target observation.Target, paths []string, producerVersion string) ([]observation.TargetResult, error) {
	if ctx == nil || inventory.Lister == nil {
		return nil, errors.New("localfs: invalid inventory")
	}
	refresh, err := newRefreshPlans(target, paths)
	if err != nil {
		return nil, err
	}

	device, err := inventory.RootDevice(ctx)
	if err != nil {
		return nil, err
	}
	tree := &inventoryTree{inventory: inventory.Lister, rootDevice: device, excluded: inventory.Excluded}

	allocation := usage.RootAllocation(inventory.RootAllocatedBytes)
	root := listedRoot{device: device}
	if allocation.Recorded() {
		root.allocated = &allocation.Bytes
	}

	refresh.maxLinkedFiles = inventory.MaxLinkedFiles
	err = refresh.lookUp(ctx, tree, root)
	if err == nil {
		err = refresh.sum(ctx, tree, 0)
	}
	var failure *inventoryReadError
	if errors.As(err, &failure) {
		return nil, failure.err
	}
	if err := refresh.stop(ctx, ctx, err); err != nil {
		return nil, err
	}
	if inventory.Gaps != nil {
		if err := refresh.located(inventory.Gaps, inventory.Unreadable, inventory.Read); err != nil {
			return nil, err
		}
	} else {
		refresh.unlocated(inventory.Unreadable)
	}

	// An inventory observation can only qualify with its settled run-wide
	// count, or as the live read written into it did.
	refresh.reachedEnd = refresh.reachedEnd && inventory.Read
	results := refresh.results(inventory.ListedAt, inventory.ListedAt, producerVersion)
	for i := range results {
		result := &results[i].Result
		coverage := refresh.plans[i].coverage
		if err != nil || result.Coverage != observation.CoverageTruncated || coverage.otherShortfall || coverage.unread != 0 {
			continue
		}
		switch {
		case result.Exclusions.IOError == inventory.Unreadable:
			result.UnreadEntriesOnly = inventory.UnreadEntriesOnly
		case inventory.UnreadEntriesOnly != nil && coverage.placed != nil && result.Exclusions.IOError == *coverage.placed:
			// The inventory's only shortfall is its unread entries, and
			// it records each that bears on the path.
			result.UnreadEntriesOnly = coverage.placed
		}
	}
	if root := results[0].Result.Stats; results[0].Path == "" && root != nil && !allocation.Recorded() {
		root.UnmeasuredEntries++
	}
	return results, nil
}

// unlocated truncates every plan the listing found something at, a file's
// as a directory's, for entries it could not read and did not place,
// counting them as I/O errors: the listing does not say where they are,
// nor why.
func (refresh *refreshPlans) unlocated(entries int64) {
	if entries <= 0 {
		return
	}

	for index := range refresh.plans {
		plan := &refresh.plans[index]
		if plan.meaningful && plan.kind != observation.KindAbsent {
			plan.coverage.truncated = true
			plan.coverage.exclusions.IOError += entries
		}
	}
}

// GapReader answers which places an inventory's reads could not read
// bear on a key (view.Inventory.Gaps): with subtree, what is at or under
// a directory's key, ending in "/", or the whole inventory's for an empty
// key; without, an entry's key alone.
type GapReader interface {
	Gaps(key []byte, subtree bool) (view.Gaps, error)
}

// located truncates every plan the listing found something at, a file's
// as a directory's, for which gaps reports a place, or a key it cannot
// place (view.Gaps.Unlocated). A plan whose places are each recorded
// counts them as its I/O errors, one entry each; one that reads a key it
// cannot place counts all of entries, as unlocated does.
// The answer is range-aware: a place leaves out only keys of the range
// that records it, so a later read that restated a key below it proves
// that key. A range that recorded only a count of places truncates what
// it holds even when they were all nested mounts
// (view.Gaps.UnlocatedOtherDevice): it records no key of a mount, so a
// later read that clipped it cannot show the mount still stands. Every
// other plan keeps the coverage its own entries give it. With read, each place
// counts as Inventory.Read says, entries or not.
func (refresh *refreshPlans) located(gaps GapReader, entries int64, read bool) error {
	if entries <= 0 && !read {
		return nil
	}

	for index := range refresh.plans {
		plan := &refresh.plans[index]
		if !plan.meaningful || plan.kind == observation.KindAbsent {
			continue
		}
		key, subtree := []byte(plan.path), false
		if plan.kind == observation.KindDirectory {
			key, subtree = []byte(directoryKey(plan.path)), true
		}
		found, err := gaps.Gaps(key, subtree)
		if err != nil {
			return err
		}
		switch {
		case read && !found.Unlocated && !found.UnlocatedOtherDevice:
			for _, place := range found.Unread {
				plan.coverage.exclude(place.Reason, false)
			}
		case len(found.Unread) > 0 || found.Unlocated || found.UnlocatedOtherDevice:
			plan.coverage.truncated = true
			count := entries
			if !found.Unlocated && !found.UnlocatedOtherDevice {
				count = int64(len(found.Unread))
				plan.coverage.placed = &count
			}
			plan.coverage.exclusions.IOError += count
		}
	}
	return nil
}

// inventoryRootPage is how many entries directly in the root one read of
// InventoryRootDevice asks for.
const inventoryRootPage = 1000

// InventoryRootDevice is the device of the root, for which an inventory has
// no row, as a refresh from it, browsing and the usage report take it: that of a
// directory holding an entry. A listing kept to its
// root's filesystem entered a directory only because it is on the root's
// device, so any such directory carries it, and one directly in the root
// exists whenever any does. It is nil when the listing entered no
// directory, or recorded no device for those it entered.
func InventoryRootDevice(ctx context.Context, inventory swathsource.Lister) (*uint64, error) {
	request := listing.PageRequest{Limit: inventoryRootPage}
	for {
		page, err := inventory.Page(ctx, request)
		if err != nil {
			return nil, err
		}

		for _, entry := range page.Entries {
			if entry.Kind != listing.KindDir || entry.Device == nil {
				continue
			}

			held, err := inventory.Page(ctx, listing.PageRequest{Prefix: entry.Key, Limit: 1})
			if err != nil {
				return nil, err
			}
			if len(held.Entries) > 0 {
				device := *entry.Device
				return &device, nil
			}
		}

		if page.Next == "" {
			return nil, nil
		}
		request.Token = page.Next
	}
}

var (
	// errInventoryOtherDevice is why an inventory's walk goes no further
	// than a directory on another device, and why a path below one is not
	// reached, as on the live tree.
	errInventoryOtherDevice = fmt.Errorf("%w: the listing shows the directory on another device than the root", listing.ErrOtherDevice)

	// errInventoryExcluded is why a path the listing left out by design is
	// not observed. Only that path's own unpublished plan counts it.
	errInventoryExcluded = errors.New("localfs: the listing left the path out by design")

	// errInventoryLacks is why a path the listing does not hold is not
	// observed: an inventory proves no absence.
	errInventoryLacks = errors.New("localfs: the listing does not hold the path")

	// errInventoryUnresolved is why an entry whose kind the listing did not
	// read truncates the paths that hold it: it may be a directory.
	errInventoryUnresolved = errors.New("localfs: the listing did not read the entry's kind")
)

// inventoryReadError carries a failed read of an inventory past the walk's
// rule that a listing-class error is a directory it could not open: over an
// inventory it is the dataset that could not be read.
type inventoryReadError struct {
	err error
}

func (failure *inventoryReadError) Error() string {
	return failure.err.Error()
}

// inventoryTree presents an inventory as the tree a live refresh observes.
// It stops where a live walk stops, at a directory on another device, which
// it hands on with the reason and passes without anything below it; a path
// below one is not reached. What the listing left out by design is not part
// of the tree: a path at or inside it is not reached, and the walk reports
// nothing for it, as swath's coverage calls such a listing complete. An
// entry of a kind the listing did not read is unread. It never answers that
// a path is absent.
type inventoryTree struct {
	inventory  swathsource.Lister
	rootDevice *uint64
	excluded   []string
}

// Lookup says what the listing has at key, a canonical path: present with
// its entry, or not reached with the reason.
func (tree *inventoryTree) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	reason, err := tree.crossesDevice(ctx, key)
	if err != nil {
		return listing.LookupResult{}, err
	}
	if reason != nil {
		return listing.LookupResult{Reason: reason}, nil
	}
	if tree.excludes(string(key)) {
		return listing.LookupResult{Reason: errInventoryExcluded}, nil
	}

	found, err := tree.inventory.Lookup(ctx, key)
	if err != nil {
		return listing.LookupResult{}, err
	}
	if found.State == listing.LookupPresent {
		return found, nil
	}

	unreached := listing.LookupResult{Reason: found.Reason, Evidence: found.Evidence}
	if found.State == listing.LookupAbsent || found.Reason == nil {
		unreached.Reason = errInventoryLacks
	}
	return unreached, nil
}

// excludes reports whether path is, or lies inside, a key the listing left
// out by design.
func (tree *inventoryTree) excludes(path string) bool {
	for _, excluded := range tree.excluded {
		if path == excluded || strings.HasSuffix(excluded, "/") && strings.HasPrefix(path+"/", excluded) {
			return true
		}
	}

	return false
}

// crossesDevice reports why an ancestor blocks lookup, if one does.
func (tree *inventoryTree) crossesDevice(ctx context.Context, key []byte) (reason error, err error) {
	for index, character := range key {
		if character != '/' {
			continue
		}

		found, err := tree.inventory.Lookup(ctx, key[:index+1])
		if err != nil {
			return nil, err
		}
		if found.State != listing.LookupPresent {
			return nil, nil
		}
		entry := found.Entry
		if entry.Kind == listing.KindUnknown {
			return errInventoryUnresolved, nil
		}
		if entry.Kind == listing.KindDir && !sameDevice(entry.Device, tree.rootDevice) {
			return deviceStop(entry.Device, tree.rootDevice), nil
		}
	}

	return nil, nil
}

// Walk hands emit the listing's entries at or under the request's prefix in
// key order, which puts a directory's row before the rows below it. It
// hands on none of the places a partial refresh recorded that the walk
// meets: the inventory's count of its unread entries truncates the paths
// they bear on (Inventory.Gaps), not each place as a live walk's
// would.
func (tree *inventoryTree) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	request.Workers = 1

	var emitErr error
	summary, err := tree.inventory.Walk(ctx, request, func(batch listing.WalkBatch) error {
		if len(batch.Entries) == 0 {
			return nil
		}
		batch.Unread = nil
		emitErr = emit(batch)
		return emitErr
	})
	if err != nil && emitErr == nil {
		return summary, &inventoryReadError{err: err}
	}
	return summary, err
}

// DirectoryStops holds directories, or entries of unknown kind, that a
// walk must not enter.
type DirectoryStops map[string]bool

// Add records a directory boundary without saving the entry's other facts.
func (stops *DirectoryStops) Add(key string) {
	if *stops == nil {
		*stops = make(DirectoryStops)
	}
	(*stops)[directoryKey(strings.TrimSuffix(key, "/"))] = true
}

// HasAncestor reports whether a previously recorded boundary strictly contains key.
func (stops DirectoryStops) HasAncestor(key string) bool {
	for len(stops) != 0 && key != "" {
		key = parentKey(key)
		if stops[key] {
			return true
		}
	}
	return false
}
