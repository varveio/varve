// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// ReadGroupOwn partitions the pinned listing among the registrations captured
// with its handle. Each file belongs to the most specific registration
// holding one of its names, even when that registration did not match the query.
// Every matching figure is truncated when the inventory left something out,
// as the usage report of a path from it is (storage.Service.Summarize). A
// failure for the index limit is marked so (markIndexLimit).
func (source *listingSource) ReadGroupOwn(ctx context.Context, id extid.StorageID, selection storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	own, err := source.readGroupOwn(ctx, id, selection)
	return own, markIndexLimit(err)
}

func (source *listingSource) readGroupOwn(ctx context.Context, id extid.StorageID, selection storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	binding, err := bindingInventorySource(selection.Binding)
	if err != nil {
		return nil, err
	}
	lease, err := source.inventories.acquire(ctx, binding, id, selection.Handle)
	if err != nil {
		return nil, err
	}
	defer lease.release()

	coverage, err := source.inventoryGroupCoverage(ctx, selection.Handle)
	if err != nil {
		return nil, err
	}

	// Serialize fills per lease entry, without holding the browser lock.
	groups := &lease.entry.groups
	groups.mu.Lock()
	defer groups.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	handle := lease.handle
	parts, stable := groupPartStats(handle, lease.listing.dataset.Metadata())
	// A local inventory is opened afresh, which checks every part even on
	// a hit, and a miss walks that opening: the leased dataset may retain
	// descriptors to replaced parts. A remote one is read through the
	// lease, whose manifest acquire just proved and whose pins refuse a
	// replaced part at the read that touches it.
	opened := lease.listing
	if !remoteLocation(handle.Location) {
		opened, err = reopenSwathListing(ctx, handle, binding, lease.entry.cache)
		if err != nil {
			groups.own = nil
			return nil, source.inventories.admissionError(ctx, handle, err)
		}
		defer opened.Close()
	}

	key := inventoryGroupKey{handle.InventoryID, handle.ListingFinishedAt, coverage, selection.Paths, selection.Pricing.ClassMinimums()}
	if stable && reflect.DeepEqual(groups.key, key) && sameGroupParts(groups.parts, parts) {
		if own := copyGroupMatches(groups.own, selection.Matches); own != nil {
			after, ok := groupPartStats(handle, opened.dataset.Metadata())
			if ok && sameGroupParts(parts, after) {
				return own, nil
			}
		}
	}

	groups.own = nil
	own, err := source.walkGroupInventory(ctx, id, selection, binding, opened, coverage != storage.InventoryCoverageFull)
	if err == nil && stable {
		after, ok := groupPartStats(handle, opened.dataset.Metadata())
		if ok && sameGroupParts(parts, after) {
			key.paths = slices.Clone(key.paths)
			key.id = copyGroupValue(key.id)
			key.finished = copyGroupValue(key.finished)
			groups.key, groups.parts, groups.own = key, parts, own
			return copyGroupMatches(own, selection.Matches), nil
		}
	}
	return own, err
}

// A cache belongs to one location, manifest and sealed snapshot through its
// inventory entry. The mutex protects its one result and serializes fills.
type inventoryGroupCache struct {
	mu    sync.Mutex
	key   inventoryGroupKey
	parts []fs.FileInfo
	own   map[string]*storage.GroupOwn
}

type inventoryGroupKey struct {
	id       *extid.Payload
	finished *time.Time
	coverage storage.InventoryCoverage
	paths    []string
	minimums map[string]int64
}

func groupPartStats(handle storage.InventoryHandleRecord, metadata reader.Metadata) ([]fs.FileInfo, bool) {
	if remoteLocation(handle.Location) {
		// The entry's pins hold every part at the version it was admitted.
		return nil, len(handle.Snapshot) != 0
	}
	root, err := os.OpenRoot(handle.Location)
	if err != nil {
		return nil, false
	}
	defer root.Close()

	files := metadata.Manifest.Files()
	parts := make([]fs.FileInfo, 0, len(files))
	for _, part := range files {
		info, err := root.Lstat(filepath.FromSlash(part.Path))
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, info) {
			return nil, false
		}
		parts = append(parts, info)
	}
	return parts, true
}

func sameGroupParts(first, second []fs.FileInfo) bool {
	return slices.EqualFunc(first, second, func(a, b fs.FileInfo) bool {
		return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
	})
}

func copyGroupMatches(own map[string]*storage.GroupOwn, matches []string) map[string]*storage.GroupOwn {
	if own == nil {
		return nil
	}
	result := make(map[string]*storage.GroupOwn, len(matches))
	for _, path := range matches {
		if own[path] == nil {
			return nil
		}
		figure := *own[path]
		figure.Classes = maps.Clone(figure.Classes)
		figure.AllocatedBytes = copyGroupValue(figure.AllocatedBytes)
		figure.Modified = copyGroupValue(figure.Modified)
		figure.Observed = copyGroupValue(figure.Observed)
		result[path] = &figure
	}
	return result
}

func copyGroupValue[T any](value *T) *T {
	if value == nil {
		return nil
	}
	return new(*value)
}

func (source *listingSource) walkGroupInventory(ctx context.Context, id extid.StorageID, selection storage.GroupInventory, binding inventorySource, opened *swathListing, leftOut bool) (map[string]*storage.GroupOwn, error) {
	inventory, err := source.openInventory(opened.dataset)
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
	manifest := selection.Handle.ScopePrefix
	if id.Type == extid.Filesystem {
		manifest = inventorySourcePrefix(binding, selection.Handle, metadata)
	}
	for {
		own, err := groupListing(ctx, id, selection, inventory, bounds, manifest, manifestRootAllocatedBytes(metadata), unreadEntries(metadata), leftOut, namesOnly)
		if err != nil || bounds == nil {
			return own, err
		}
		again, err := bounds.Settle(ctx)
		if err != nil || !again {
			return own, err
		}
	}
}

// inventoryRecordReader reads the record of an inventory in use.
type inventoryRecordReader interface {
	GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error)
}

// inventoryGroupCoverage reads the current coverage, or zero when unknown.
func (source *listingSource) inventoryGroupCoverage(ctx context.Context, handle storage.InventoryHandleRecord) (storage.InventoryCoverage, error) {
	if handle.InventoryID == nil {
		return "", nil
	}
	reader, ok := source.inventories.handles.(inventoryRecordReader)
	if !ok {
		return "", apierr.New(apierr.CodeUnavailable, "inventory record reader unavailable", nil)
	}

	record, err := reader.GetInventoryRecord(ctx, *handle.InventoryID)
	if err != nil || record.Result == nil {
		return "", err
	}
	return record.Result.Coverage, nil
}

// groupListing sums each matching registration's own entries of inventory.
// A figure is truncated where the listing could not read an entry it would
// own, and everywhere when leftOut, the inventory having left something out.
// Its newest time is nil when an entry it counts has none.
func groupListing(ctx context.Context, id extid.StorageID, selection storage.GroupInventory, inventory swathsource.Inventory, bounds *usage.Bounds, manifest string, rootAllocated *int64, unread int64, leftOut, namesOnly bool) (map[string]*storage.GroupOwn, error) {
	own := make(map[string]*storage.GroupOwn, len(selection.Paths))
	for _, path := range selection.Paths {
		own[path] = nil
	}
	for _, path := range selection.Matches {
		child, scopeErr := storage.InventoryScopeChild(id, selection.Handle, path)
		figure := &storage.GroupOwn{
			Observed: selection.Handle.ListingFinishedAt, Truncated: child != "", OutsideScope: scopeErr != nil,
		}
		if id.Type == extid.Filesystem {
			figure.AllocatedBytes = new(int64)
		}
		if id.Type == extid.Bucket {
			figure.Classes = map[string]usage.ClassGroup{}
		}
		own[path] = figure
	}

	if id.Type == extid.Filesystem && manifest == "" && selection.Handle.ScopePrefix != "" {
		// The folder is present even without a row for its own allocation.
		root := listing.Entry{Key: []byte(directoryKey(selection.Handle.ScopePrefix)), Kind: listing.KindDir}
		path, _ := markListed(id, own, root)
		if figure := own[path]; figure != nil {
			figure.UnmeasuredEntries++
		}
	}

	minimums := selection.Pricing.ClassMinimums()
	undated := map[*storage.GroupOwn]bool{}
	measured := map[*storage.GroupOwn]int64{}

	if id.Type == extid.Filesystem && selection.Handle.ScopePrefix == "" {
		// The whole Filesystem root has no listing row. A recorded zero
		// is measured, and nil leaves one unmeasured entry.
		root := listing.Entry{Kind: listing.KindDir, AllocatedBytes: rootAllocated}
		if err := addGroupEntry(own[""], minimums, undated, measured, root); err != nil {
			return nil, err
		}
	}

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
			measuredFile := entry.Kind == listing.KindFile && !namesOnly
			if id.Type == extid.Filesystem && !namesOnly && !usage.Identified(entry) {
				// As the usage report and a refresh: an entry the listing
				// cannot identify, a symbolic link without its link count
				// as a file, is in no figure and leaves its owner a lower
				// bound.
				if figure != nil {
					figure.Truncated = true
				}
				continue
			}
			if linkedFile(entry) || (measuredFile && *entry.Links > 1) {
				key := [2]uint64{*entry.Device, *entry.Inode}
				prior, seen := links[key]
				if !seen && len(links) >= maxLinkedFiles {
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
			if err := addGroupEntry(figure, minimums, undated, measured, entry); err != nil {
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
			for _, registered := range selection.Matches {
				if registered != path && groupBelow(id, registered, path) {
					own[registered].Truncated = true
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, claim := range links {
		if err := addGroupEntry(claim.figure, minimums, undated, measured, claim.entry); err != nil {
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

func groupBelow(id extid.StorageID, path, parent string) bool {
	if parent == "" {
		return true
	}
	if id.Type == extid.Filesystem {
		return strings.HasPrefix(path, parent+"/")
	}
	return strings.HasSuffix(parent, "/") && strings.HasPrefix(path, parent)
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

// keep picks the owner independently of batch order. Missing size or time
// on any name makes that fact unknown for the credited file.
func (claim *groupLinkClaim) keep(figure *storage.GroupOwn, depth int, entry listing.Entry, seen bool) {
	missingSize := entry.Size == nil || (seen && claim.entry.Size == nil)
	missingTime := recordableTime(entry.LastModified) == nil || (seen && claim.entry.LastModified == nil)
	if !seen || usage.PreferOwner(depth, entry.Key, claim.depth, claim.entry.Key) {
		*claim = groupLinkClaim{figure: figure, depth: depth, entry: keptEntry(entry)}
	}
	if missingSize {
		claim.entry.Size = nil
	}
	if missingTime {
		claim.entry.LastModified = nil
	}
}

// addGroupEntry adds an entry to its owner's figure. A file or object
// without a time joins undated, whose newest time is then unknown;
// measured counts the entries with their space on disk, a zero included.
func addGroupEntry(figure *storage.GroupOwn, minimums map[string]int64, undated map[*storage.GroupOwn]bool, measured map[*storage.GroupOwn]int64, entry listing.Entry) error {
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
	if entry.Size != nil && figure.Classes != nil {
		label := storageClass(entry.StorageClass)
		class := figure.Classes[label]
		class.Label = label
		class.Objects++
		class.Bytes += *entry.Size
		if err := addGroupBytes(&class.Billable, max(*entry.Size, minimums[label])); err != nil {
			return err
		}
		if *entry.Size < minimums[label] {
			class.AtMinimum++
		}
		figure.Classes[label] = class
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
