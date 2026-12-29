// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// ReadGroupOwn partitions the inventory in use of a Filesystem among the
// paths registered when the query read the record (GroupInventory.Paths):
// each file once, to its nearest registered path, and its figures to that
// path when it is among selection.Matches. A Bucket's grouped figures are
// the ones an inventory analysis stored, and no grouped query reads its
// listing. Every matching figure is truncated when the inventory left
// something out, as a usage report of a path from it is
// (explore.Service.Summarize). A local listing is opened afresh, which
// checks every part. A failure for the index limit is marked so
// (markIndexLimit).
func (source *listingSource) ReadGroupOwn(ctx context.Context, id extid.StorageID, selection storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	return admitted(ctx, source.limits, func(ctx context.Context) (map[string]*storage.GroupOwn, error) {
		own, err := source.readGroupOwn(ctx, id, selection)
		return own, markIndexLimit(err)
	})
}

func (source *listingSource) readGroupOwn(ctx context.Context, id extid.StorageID, selection storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	if id.Type != extid.Filesystem {
		return nil, apierr.New(apierr.CodeInternal, "a grouped query reads the inventory of a Filesystem alone", nil)
	}
	binding, err := bindingInventorySource(selection.Binding)
	if err != nil {
		return nil, err
	}
	lease, err := source.inventories.acquire(ctx, binding, id, selection.Handle)
	if err != nil {
		return nil, err
	}
	defer lease.release()

	// The lease may hold a later version than the query read (acquire):
	// its handle has that version's coverage and end.
	selection.Handle = lease.handle
	opened := lease.listing
	if !RemoteLocation(lease.handle.Location) {
		opened, err = reopenSwathListing(ctx, lease.handle, binding, lease.entry.cache, source.limits.recordedReads())
		if err != nil {
			return nil, source.inventories.admissionError(ctx, lease.handle, err)
		}
		defer opened.Close()
	}
	return source.walkGroupInventory(ctx, id, selection, binding, opened, selection.Handle.Coverage != storage.InventoryCoverageFull)
}

func (source *listingSource) walkGroupInventory(ctx context.Context, id extid.StorageID, selection storage.GroupInventory, binding inventorySource, opened *swathListing, leftOut bool) (map[string]*storage.GroupOwn, error) {
	inventory, err := source.listingInventory(opened)
	if err != nil {
		return nil, err
	}
	defer inventory.Close()

	metadata := opened.dataset.Metadata()
	bounds, err := measureBounds(ctx, inventory, metadata, nil, nil)
	if err != nil {
		return nil, err
	}
	namesOnly := id.Type == extid.Filesystem && collectedTier(metadata) == namesTier
	tree := storage.IsTreeSchema(metadata.SchemaID)
	manifest := selection.Handle.ScopePrefix
	if id.Type == extid.Filesystem {
		manifest = inventorySourcePrefix(binding, selection.Handle, metadata)
	}
	for {
		own, err := groupListingWith(ctx, id, selection, inventory, bounds, manifest, manifestRootAllocatedBytes(metadata), unreadEntries(metadata), leftOut, namesOnly, tree, source.limits.linkedFileLimit())
		if err != nil || bounds == nil {
			return own, err
		}
		again, err := bounds.Settle(ctx)
		if err != nil || !again {
			return own, err
		}
	}
}

// groupListing sums each matching registration's own entries of inventory.
// A figure is truncated where the listing could not read an entry it would
// own, and everywhere when leftOut, the inventory having left something out.
// Its newest time is nil when an entry it counts has none.
func groupListing(ctx context.Context, id extid.StorageID, selection storage.GroupInventory, inventory swathsource.Inventory, bounds *usage.Bounds, manifest string, rootAllocated *int64, unread int64, leftOut, namesOnly bool, linkedFiles int) (map[string]*storage.GroupOwn, error) {
	return groupListingWith(ctx, id, selection, inventory, bounds, manifest, rootAllocated, unread, leftOut, namesOnly, false, linkedFiles)
}

func groupListingWith(ctx context.Context, id extid.StorageID, selection storage.GroupInventory, inventory swathsource.Inventory, bounds *usage.Bounds, manifest string, rootAllocated *int64, unread int64, leftOut, namesOnly, tree bool, linkedFiles int) (map[string]*storage.GroupOwn, error) {
	own := make(map[string]*storage.GroupOwn, len(selection.Paths))
	for _, path := range selection.Paths {
		own[path] = nil
	}
	for _, path := range selection.Matches {
		child, scopeErr := storage.InventoryScopeChild(id, selection.Handle, path)
		figure := &storage.GroupOwn{
			Observed: selection.Handle.ListingFinishedAt, FromReport: selection.Handle.FromReport, Truncated: child != "", OutsideScope: scopeErr != nil,
		}
		if id.Type == extid.Filesystem && !tree {
			figure.AllocatedBytes = new(int64)
		}
		own[path] = figure
	}

	if id.Type == extid.Filesystem && !tree && manifest == "" && selection.Handle.ScopePrefix != "" {
		// The folder is present even without a row for its own allocation.
		root := listing.Entry{Key: []byte(directoryKey(selection.Handle.ScopePrefix)), Kind: listing.KindDir}
		path, _ := markListed(id, own, root)
		if figure := own[path]; figure != nil {
			figure.UnmeasuredEntries++
		}
	}

	undated := map[*storage.GroupOwn]bool{}
	measured := map[*storage.GroupOwn]int64{}

	if id.Type == extid.Filesystem && !tree && selection.Handle.ScopePrefix == "" {
		// The whole Filesystem root has no listing row. A recorded zero
		// is measured, and nil leaves one unmeasured entry.
		root := listing.Entry{Kind: listing.KindDir, AllocatedBytes: rootAllocated}
		if err := addGroupEntry(own[""], undated, measured, root); err != nil {
			return nil, err
		}
	}

	matches := slices.Sorted(slices.Values(selection.Matches))
	links := map[[2]uint64]groupLinkClaim{}
	owners := groupOwners{id: id, own: own}
	var kept []listing.Entry
	scanScope := manifest
	if id.Type == extid.Filesystem {
		scanScope = directoryKey(scanScope)
	}
	summary, err := inventory.Walk(ctx, listing.WalkRequest{Prefix: []byte(scanScope)}, func(batch listing.WalkBatch) error {
		entries := batch.Entries
		if bounds != nil {
			kept = bounds.Keep(entries, kept[:0])
			entries = kept
		}
		for _, entry := range entries {
			entry.Key = translateInventoryKey(manifest, selection.Handle.ScopePrefix, entry.Key)
			path, registered := owners.mark(entry)
			figure := own[path]
			if bounds.Uncertain(entry) {
				entry.AllocatedBytes = nil
				for _, ancestor := range storage.PathAndAbove(id, groupEntryPath(id, entry.Key)) {
					if registered := own[ancestor]; registered != nil {
						registered.Truncated = true
					}
				}
			}
			if id.Type == extid.Filesystem && !namesOnly && !tree && !usage.Identified(entry) {
				// As the usage report and a refresh: an entry the listing
				// cannot identify, a symbolic link without its link count
				// as a file, is in no figure and leaves its owner a lower
				// bound.
				if figure != nil {
					figure.Truncated = true
				}
				continue
			}
			// An entry of several names with a device and an inode, its
			// space on disk recorded or not, is counted once.
			if !tree && (linkedFile(entry) || (!namesOnly && entry.Kind != listing.KindDir && entry.Kind != listing.KindHardlink && entry.Links != nil && *entry.Links > 1 && entry.Device != nil && entry.Inode != nil)) {
				key := [2]uint64{*entry.Device, *entry.Inode}
				prior, seen := links[key]
				if !seen && len(links) >= linkedFiles {
					return multiNameLimit(id, selection.Handle.InventoryID)
				}
				depth := 0
				if registered {
					depth = usage.OwnerDepth(path)
				}
				prior.keep(figure, depth, entry, seen)
				links[key] = prior
				continue
			}
			if err := addGroupEntry(figure, undated, measured, entry); err != nil {
				return err
			}
		}
		for _, gap := range batch.Unread {
			path := groupEntryPath(id, translateInventoryKey(manifest, selection.Handle.ScopePrefix, gap.Key))
			for _, ancestor := range storage.PathAndAbove(id, path) {
				if figure := own[ancestor]; figure != nil {
					figure.Truncated = true
				}
			}
			// A directory the listing could not enter also hides every owner below it.
			for _, registered := range matchesBelow(id, matches, path) {
				own[registered].Truncated = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, claim := range links {
		if err := addGroupEntry(claim.figure, undated, measured, claim.entry); err != nil {
			return nil, err
		}
	}
	for figure := range undated {
		figure.Modified = nil
	}
	for _, figure := range own {
		if figure != nil && figure.AllocatedBytes != nil {
			figure.AllocatedBytes = observation.Known(*figure.AllocatedBytes, measured[figure], figure.UnmeasuredEntries)
		}
	}
	// A filtered listing can report unread entries in its manifest even when
	// the walk supplies no unlocated count. Bound every match if a gap lacks a key.
	unlocated := unread > summary.Unread
	if count := summary.Evidence.Unlocated; count != nil {
		unlocated = *count > 0
	}
	for _, path := range selection.Matches {
		figure := own[path]
		if unlocated || leftOut {
			figure.Truncated = true
		}
		if figure.Observed == nil {
			figure.Observed = summary.Evidence.Finished
		}
	}
	return own, nil
}

// matchesBelow are the paths of sorted, in byte order, strictly below
// parent: a run of them, found by search, so that a listing of many gaps
// beside many registered paths reads only those below each.
func matchesBelow(id extid.StorageID, sorted []string, parent string) []string {
	prefix, ok := storagepath.ChildPrefix(id.Type, parent)
	if !ok {
		return nil
	}
	start, _ := slices.BinarySearch(sorted, prefix)
	end := start
	for end < len(sorted) && strings.HasPrefix(sorted[end], prefix) {
		end++
	}
	return slices.DeleteFunc(slices.Clone(sorted[start:end]), func(path string) bool { return path == parent })
}

func groupEntryPath(id extid.StorageID, key []byte) string {
	if id.Type == extid.Filesystem {
		return strings.TrimSuffix(string(key), "/")
	}
	return string(key)
}

// markListed marks every matching ancestor as listed and returns the nearest
// registration, which may be outside the query matches.
func markListed(id extid.StorageID, own map[string]*storage.GroupOwn, entry listing.Entry) (owner string, registered bool) {
	for _, path := range storage.PathAndAbove(id, groupEntryPath(id, entry.Key)) {
		figure, exists := own[path]
		if exists && !registered {
			owner, registered = path, true
		}
		if figure != nil {
			figure.Listed = true
		}
	}
	return owner, registered
}

// groupOwners answers markListed for a walk in key order. Every name below
// one parent shares that parent's ancestors, so their owner and listed marks
// are worked out once per parent, not once per name.
type groupOwners struct {
	id         extid.StorageID
	own        map[string]*storage.GroupOwn
	parent     string
	seen       bool
	owner      string
	registered bool
}

func (owners *groupOwners) mark(entry listing.Entry) (owner string, registered bool) {
	path := groupEntryPath(owners.id, entry.Key)
	ancestors := storage.AncestorsFor(owners.id.Type, path)
	ancestors.Next() // the path itself
	if figure, exists := owners.own[path]; exists {
		owner, registered = path, true
		if figure != nil {
			figure.Listed = true
		}
	}
	parent, ok := ancestors.Next()
	if !ok {
		return owner, registered
	}
	if !owners.seen || parent != owners.parent {
		owners.parent, owners.seen = parent, true
		owners.owner, owners.registered = "", false
		for ancestor := parent; ok; ancestor, ok = ancestors.Next() {
			figure, exists := owners.own[ancestor]
			if exists && !owners.registered {
				owners.owner, owners.registered = ancestor, true
			}
			if figure != nil {
				figure.Listed = true
			}
		}
	}
	if registered {
		return owner, registered
	}
	return owners.owner, owners.registered
}

type groupLinkClaim struct {
	figure *storage.GroupOwn
	depth  int
	entry  listing.Entry
}

// keep picks the owner independently of batch order. Missing size, space
// on disk or time on any name makes that fact unknown for the credited
// file.
func (claim *groupLinkClaim) keep(figure *storage.GroupOwn, depth int, entry listing.Entry, seen bool) {
	missingSize := entry.Size == nil || (seen && claim.entry.Size == nil)
	missingAllocation := entry.AllocatedBytes == nil || (seen && claim.entry.AllocatedBytes == nil)
	missingTime := recordableTime(entry.LastModified) == nil || (seen && claim.entry.LastModified == nil)
	if !seen || usage.PreferOwner(depth, entry.Key, claim.depth, claim.entry.Key) {
		*claim = groupLinkClaim{figure: figure, depth: depth, entry: keptEntry(entry)}
	}
	if missingSize {
		claim.entry.Size = nil
	}
	if missingAllocation {
		claim.entry.AllocatedBytes = nil
	}
	if missingTime {
		claim.entry.LastModified = nil
	}
}

// addGroupEntry adds an entry to its owner's figure. A file or object
// without a time joins undated, whose newest time is then unknown;
// measured counts the entries with their space on disk, a zero included.
func addGroupEntry(figure *storage.GroupOwn, undated map[*storage.GroupOwn]bool, measured map[*storage.GroupOwn]int64, entry listing.Entry) error {
	if figure == nil {
		return nil
	}

	if entry.AllocatedBytes != nil {
		if err := addGroupBytes(&figure.KnownAllocatedBytes, *entry.AllocatedBytes); err != nil {
			return err
		}
	}
	if figure.AllocatedBytes != nil {
		if entry.AllocatedBytes == nil {
			figure.UnmeasuredEntries++
		} else {
			if err := addGroupBytes(figure.AllocatedBytes, *entry.AllocatedBytes); err != nil {
				return err
			}
			measured[figure]++
		}
	}

	if entry.Kind != listing.KindFile && entry.Kind != listing.KindObject {
		if entry.Kind == listing.KindUnknown {
			figure.Truncated = true
		}
		return nil
	}
	figure.Files++
	if entry.Size == nil {
		figure.UnsizedFiles++
	} else if err := addGroupBytes(&figure.SizeBytes, *entry.Size); err != nil {
		return err
	}
	modified := recordableTime(entry.LastModified)
	if modified == nil {
		undated[figure] = true
	} else if figure.Modified == nil || modified.After(*figure.Modified) {
		figure.Modified = modified
	}
	return nil
}

func addGroupBytes(total *int64, value int64) error {
	if value < 0 || *total > math.MaxInt64-value {
		return apierr.New(apierr.CodeInternal, "a group's inventory byte total is out of range", nil)
	}
	*total += value
	return nil
}
