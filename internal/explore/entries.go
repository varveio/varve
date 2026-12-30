// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// EntryKind is what one listed entry is.
type EntryKind string

// The kinds in the order a sort by kind follows.
const (
	EntryKindFile            EntryKind = "file"
	EntryKindDirectory       EntryKind = "directory"
	EntryKindSymlink         EntryKind = "symlink"
	EntryKindOther           EntryKind = "other"
	EntryKindObject          EntryKind = "object"
	EntryKindPrefix          EntryKind = "prefix"
	EntryKindObjectAndPrefix EntryKind = "object_and_prefix"
)

// EntriesRequest asks for one page of the entries of one level. Limit is
// at least 1. MaxDuration bounds a live read of the level or a Bucket key
// lookup for an invalid level. Zero is no bound. Anonymous reads a Bucket live
// without credentials, for this request alone. A nil Source chooses as
// ListEntries says. An automatic registration is an entry that is not
// registered, in its answer and in every order, unless IncludeAutomatic.
type EntriesRequest struct {
	publicCursorKey []byte
	entryCursorKey  []byte
	cursorURI       string

	IncludeAutomatic bool

	Source      *storage.EntrySource
	Sort        EntrySort
	Descending  bool
	Limit       int
	Cursor      *string
	MaxDuration time.Duration
	Anonymous   bool
}

// Entry is one file, folder, object or key prefix directly inside the
// listed level. Key is the entry's path as bytes, without a Filesystem
// folder's trailing "/"; Path is that path when it is one every operation
// accepts, and nil otherwise (a name that is not UTF-8). Name is its own
// name: the last component, or the rest of the key after the level.
type Entry struct {
	inventoryDirectory *storage.FilesystemInventoryDirectory

	// Cost estimates the row's known inventory objects at the page's rates.
	Cost *objprice.Estimate
	// ObjectsAtMinimum counts priced objects billed at their class minimum.
	ObjectsAtMinimum int64

	Key  []byte
	Path *string
	Name []byte
	Kind EntryKind

	// Exact is the file or object itself; nil for any other kind.
	Exact *EntryExact

	// Subtree is what an inventory counted at or under a folder or prefix;
	// nil when none did.
	Subtree *EntrySubtree

	// SubtreeMultiNameLimit marks a folder total omitted because the read
	// exceeded its limit on files with several names.
	SubtreeMultiNameLimit bool

	// NotSized marks a key prefix whose totals the page left out, as
	// summing them would read too much (BucketChild.NotSized).
	NotSized bool

	// Issue is why the listing could not read the entry or go below it.
	Issue *storage.EntryIssue

	// LinkTarget is the bytes a symbolic link holds, when the listing
	// recorded them. The link is never followed.
	LinkTarget []byte

	// Registration is the registered path at Path, or nil; Tags are the
	// tags set on it and on the paths above it, in the same storage.
	Registration *storage.PathRecord
	Tags         []storage.TagRecord

	// hiddenAutomatic marks an entry whose path is an automatic
	// registration the request leaves out: Registration is nil.
	hiddenAutomatic bool
}

// EntryExact is the file or object at one address. A figure the listing
// did not record is nil.
type EntryExact struct {
	SizeBytes      *int64
	AllocatedBytes *int64
	ModifiedAt     *time.Time
}

// EntrySubtree is what was counted at or under one address. A figure the
// listing did not record is nil.
type EntrySubtree struct {
	Files          int64
	SizeBytes      *int64
	AllocatedBytes *int64
	ModifiedAt     *time.Time
	storage.LeftOut
}

// EntryPage is one page of a level's entries and where they were read.
// A level whose live read the budget stopped before its end is Truncated,
// with no items, no total and no cursor. ObservedAt is when the read ended:
// now for a live read, the end of the inventory's listing for one from it,
// and zero when the inventory recorded no such time.
type EntryPage struct {
	// NestedMountCount reports the count for the listed scope when known.
	NestedMountCount *int64

	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	// Pricing gives the rates used for this inventory page's estimates.
	Pricing *objprice.Prices

	Items       []Entry
	Total       *int64
	NextCursor  *string
	Source      storage.EntrySource
	InventoryID *extid.Payload
	ObservedAt  time.Time
	// FromReport is Summary.FromReport.
	FromReport bool
	Truncated  bool

	// UnreadEntries is what the page's unread_entries warning counts: the
	// entries the listing left out, apart from Truncated, which only a
	// budget sets. It is set in unreadOfPage alone, so that what it counts
	// can change in one place.
	UnreadEntries int64

	// ExcludedBelow reports a coverage shortfall under the level due to
	// a listing exclusion, an unresolved mount boundary, or an
	// inventory that may lack entries it does not count. The rows are
	// kept.
	ExcludedBelow bool
}

// OmittedAutomatic counts the page items whose automatic registration the
// request left out (EntriesRequest.IncludeAutomatic).
func (p EntryPage) OmittedAutomatic() int64 {
	var count int64
	for _, item := range p.Items {
		if item.hiddenAutomatic {
			count++
		}
	}
	return count
}

// UnknownLengths counts page items with an unknown exact or subtree length.
func (p EntryPage) UnknownLengths() int64 {
	var count int64
	for _, item := range p.Items {
		if (item.Exact != nil && item.Exact.SizeBytes == nil) || (item.Subtree != nil && item.Subtree.SizeBytes == nil) {
			count++
		}
	}
	return count
}

// level is one whole level as a source read it.
type level struct {
	nestedMountCount *int64
	liveMountCount   int64
	entries          []Entry
	observedAt       time.Time
	truncated        bool
	unreadEntries    int64
	// folderUnread is how many unread entries bear on the level, when the
	// inventory records each one's place (FolderUnreadEntries).
	folderUnread  *int64
	excludedBelow bool
}

// ListEntries lists one level of a storage: the files and folders directly
// inside a Filesystem folder, or the objects and key prefixes directly under
// a Bucket prefix. Without a source the inventory in use serves the listing
// when there is one, and otherwise the storage is read live; a cursor
// continues with the source that issued it. A live read of a storage whose
// live listing is off is INVENTORY_REQUIRED. The whole level is read and
// ordered before the page is cut, and a read cut short by MaxDuration
// returns a truncated page with no entries; a read from an inventory has no
// such bound. A Bucket level from its inventory in ascending name order is
// the exception: only its page is read (bucketNamePage), and any other
// order of a level too large to sum whole is SORT_READ_LIMIT
// (InventoryReader.ListSortableLevel). It never follows a symbolic link
// and writes nothing.
func (s *Service) ListEntries(ctx context.Context, id extid.StorageID, path string, request EntriesRequest) (EntryPage, error) {
	request.entryCursorKey = s.entryCursorKey[:]
	page, err := s.listEntries(ctx, id, path, request)
	if request.Cursor == nil && errors.Is(err, ErrInventoryMoved) {
		// The inventory moved to a later version between the read of its
		// handle and the read of the page: a first page is read again,
		// whole, at the version in use now.
		return s.listEntries(ctx, id, path, request)
	}
	return page, err
}

// ErrInventoryMoved marks a read refused because the inventory it was to
// read moved to another version during the read: what was matched against
// one version is never joined to another's rows.
var ErrInventoryMoved = errors.New("the inventory in use moved to another version")

func (s *Service) listEntries(ctx context.Context, id extid.StorageID, path string, request EntriesRequest) (EntryPage, error) {
	if err := storage.ValidatePath(id, path); err != nil {
		return EntryPage{}, invalidEntriesPath(path)
	}
	if storagepath.IsBucketObject(id.Type, path) {
		// No page of a key is ever issued: a cursor given with one was
		// issued for its key prefix, which the path no longer names
		// (ResolvePath).
		if request.Cursor != nil {
			return EntryPage{}, invalidEntryCursor()
		}
		return EntryPage{}, s.bucketObjectEntriesError(ctx, id, path, request)
	}
	handle, err := s.inventoryHandle(ctx, id)
	if err != nil {
		return EntryPage{}, storage.MapStorageNotFound(id, err)
	}
	position, source, err := entryPosition(id, path, request, handle)
	if err != nil {
		return EntryPage{}, err
	}

	var aboveScope bool
	if source == storage.EntrySourceInventory {
		child, err := storage.InventoryScopeChild(id, *handle, path)
		if err != nil {
			return EntryPage{}, err
		}
		aboveScope = child != ""
		if aboveScope && request.Cursor != nil {
			return EntryPage{}, invalidEntryCursor()
		}
	}

	var read level
	var bucket *storage.BucketRecord
	var cost *storageCost
	if id.Type == extid.Bucket {
		record, err := s.entriesBucket(ctx, id)
		if err != nil {
			return EntryPage{}, err
		}
		if source == storage.EntrySourceLive {
			if err := s.checkLiveBucket(id, record); err != nil {
				return EntryPage{}, err
			}
		}
		if source == storage.EntrySourceInventory {
			record.HierarchicalNamespace = handle.HierarchicalNamespace // of the listing read
		}
		bucket = &record
		cost, err = bucketContentsCost(record)
		if err != nil {
			return EntryPage{}, err
		}
		if err := position.usePricing(cost); err != nil {
			return EntryPage{}, err
		}
	}

	byName := request.Sort == EntrySortName || request.Sort == ""
	namesFirst := bucket != nil && source == storage.EntrySourceInventory && (aboveScope || byName && !request.Descending)
	if !namesFirst && position.token != "" {
		return EntryPage{}, invalidEntryCursor()
	}

	held := &cachedInventoryLevel{}
	pageTotals := !aboveScope && s.bucketSource != nil && source == storage.EntrySourceInventory && id.Type == extid.Filesystem && byName
	if source == storage.EntrySourceLive && bucket != nil {
		read, err = s.bucketLevel(ctx, id, *bucket, path, request.MaxDuration, nil, request.Anonymous, cost)
	} else if source == storage.EntrySourceLive {
		read, err = s.liveFilesystemLevel(ctx, id, path, request.MaxDuration)
	} else if !namesFirst {
		held, err = s.inventoryFolderLevel(ctx, id, path, handle, bucket, cost, pageTotals)
		read = held.read
	}
	if err != nil {
		return EntryPage{}, entryPathError(path, err)
	}

	page := EntryPage{NestedMountCount: read.nestedMountCount, Source: source, ObservedAt: read.observedAt, Truncated: read.truncated, ExcludedBelow: read.excludedBelow, Items: []Entry{}}
	if source == storage.EntrySourceInventory {
		page.InventoryID = handle.InventoryID
		page.ObservedAt, page.FromReport = handle.FinishedAt(), handle.FromReport
	} else if page.ObservedAt.IsZero() {
		page.ObservedAt = storage.Instant(s.now())
	}
	if source == storage.EntrySourceLive && id.Type == extid.Filesystem && (read.liveMountCount > 0 || read.mountCountKnown()) {
		page.NestedMountCount = &read.liveMountCount
	}
	page.UnreadEntries = unreadOfPage(read)
	switch {
	case source == storage.EntrySourceInventory && handle.UnreadEntriesOnly != nil && read.folderUnread != nil:
		// The inventory's only shortfall is its unread entries, and it
		// records where each lies: the page counts those that bear on
		// the folder, and is complete when none does.
		page.UnreadEntries = *read.folderUnread
		if !page.Truncated && !page.ExcludedBelow && page.UnreadEntries > 0 {
			page.UnreadEntriesOnly = read.folderUnread
		}
	case source == storage.EntrySourceInventory && !page.Truncated && !page.ExcludedBelow &&
		handle.UnreadEntriesOnly != nil && *handle.UnreadEntriesOnly == page.UnreadEntries:
		page.UnreadEntriesOnly = handle.UnreadEntriesOnly
	}
	if cost != nil {
		page.Pricing = cost.prices
	}
	if read.truncated {
		return page, nil
	}

	if namesFirst {
		page.Items, page.NextCursor, page.Total, page.UnreadEntries, page.ExcludedBelow, err = s.bucketNamePage(ctx, id, *bucket, path, *handle, request, position, cost)
		if err != nil {
			return EntryPage{}, entryPathError(path, err)
		}
		if page.UnreadEntries > 0 && !page.ExcludedBelow && handle.UnreadEntriesOnly != nil && *handle.UnreadEntriesOnly == page.UnreadEntries {
			page.UnreadEntriesOnly = handle.UnreadEntriesOnly
		}
		if aboveScope {
			page.markAboveScope()
		}
		return page, nil
	}

	var sortTags storage.TagSortIndex
	joinBeforeSort := request.Sort == EntrySortRegistered || request.Sort == EntrySortTags
	if joinBeforeSort {
		read.entries = slices.Clone(read.entries) // the held level has no registration
		tags, err := s.joinRegistrations(ctx, id, read.entries, request.IncludeAutomatic)
		if err != nil {
			return EntryPage{}, err
		}
		if request.Sort == EntrySortTags {
			sortTags = storage.IndexSortTags(tags)
		}
	}

	order := request.Sort
	if order == EntrySortSize && source == storage.EntrySourceInventory && id.Type == extid.Filesystem {
		filesystem, err := s.entriesFilesystem(ctx, id)
		if err != nil {
			return EntryPage{}, err
		}
		if filesystem.IsRemote() {
			order = EntrySortFileSize
		}
	}
	var ordered []orderedEntry
	if source == storage.EntrySourceInventory && (order == EntrySortSize || order == EntrySortFileSize || order == EntrySortModified) {
		ordered = s.heldOrder(held, id, order, request.Descending)
	} else {
		ordered = sortEntries(read.entries, id, order, request.Descending, sortTags)
	}
	items, next, err := cutPage(ordered, position, request, id, path, source, handle)
	if err != nil {
		return EntryPage{}, err
	}
	if pageTotals {
		if err := s.totalPageDirectories(ctx, id, path, *handle, items); err != nil {
			return EntryPage{}, entryPathError(path, err)
		}
	}
	if !joinBeforeSort {
		if _, err := s.joinRegistrations(ctx, id, items, request.IncludeAutomatic); err != nil {
			return EntryPage{}, err
		}
	}
	total := int64(len(read.entries))
	page.Items, page.Total, page.NextCursor = items, &total, next

	if aboveScope {
		page.markAboveScope()
	}

	return page, nil
}

// markAboveScope marks a page of a level above the prefix of an imported
// listing of one prefix: the listing has only a part of what is under it,
// so the page has no total and no cursor.
func (page *EntryPage) markAboveScope() {
	page.ExcludedBelow = true
	page.UnreadEntriesOnly = nil
	page.Total = nil
	page.NextCursor = nil
}

// mountCountKnown reports whether a live Filesystem level can rule out
// additional boundaries among missing or unclassifiable entries.
func (read level) mountCountKnown() bool {
	return !read.truncated && !read.excludedBelow && read.unreadEntries == 0 &&
		!slices.ContainsFunc(read.entries, func(entry Entry) bool {
			return entry.Issue != nil && *entry.Issue == storage.EntryIssueError
		})
}

// unreadOfPage is the one place the unread_entries warning is counted. The
// inventory readers report how many entries the whole listing could not
// read, which a page carries unless the inventory records where each lies
// (folderUnread); whether the warning counts the page's or the level's is
// open (correction 2).
func unreadOfPage(read level) int64 {
	return read.unreadEntries
}

// validateEntriesPath refuses a path no level can be listed at: one that
// is not a path of the storage, and a Bucket key that is not empty and does
// not end in "/", which is no prefix to list one level under.
func validateEntriesPath(id extid.StorageID, path string) error {
	if err := storage.ValidatePath(id, path); err != nil {
		return invalidEntriesPath(path)
	}
	if storagepath.IsBucketObject(id.Type, path) {
		return invalidEntriesPath(path)
	}

	return nil
}

// bucketObjectEntriesError preserves the path refusal even when the selected
// source cannot be read. An exact lookup can only add evidence to it.
func (s *Service) bucketObjectEntriesError(ctx context.Context, id extid.StorageID, path string, request EntriesRequest) error {
	refusal := invalidEntriesPath(path)
	if s.bucketSource == nil {
		return refusal
	}

	ctx, cancel := childrenMaterializationContext(ctx, request.MaxDuration)
	defer cancel()

	handle, err := s.inventoryHandle(ctx, id)
	if err != nil {
		return refusal
	}
	_, source, err := entryPosition(id, path, request, handle)
	if err != nil {
		return refusal
	}

	bucket, err := s.entriesBucket(ctx, id)
	if err != nil || (source == storage.EntrySourceLive && s.checkLiveBucket(id, bucket) != nil) || ctx.Err() != nil {
		return refusal
	}
	if source == storage.EntrySourceLive {
		handle = nil
	} else if err := storage.CheckInventoryScope(id, *handle, path); err != nil {
		return err
	}
	present, err := s.bucketSource.BucketObjectPresent(ctx, id, bucket, path, handle, request.Anonymous)
	if ctx.Err() != nil {
		return refusal
	}
	if present {
		return entryPathError(path, storage.NotAFolder())
	}
	if handle != nil && errors.Is(err, ErrNotInInventory) {
		return entryPathError(path, apierr.Wrap(apierr.CodeInvalidPath, refusal.Message(), nil, err))
	}
	return refusal
}

func invalidEntriesPath(path string) *apierr.Error {
	return apierr.New(apierr.CodeInvalidPath, "the path is not a folder or key prefix that can be listed", map[string]any{"path": path})
}

// ErrNotInInventory marks a lister's refusal of a path absent from its inventory.
var ErrNotInInventory = errors.New("path is not in the inventory")

// entryPathError names the listed path in a lister's refusal of it: a path
// that is not there, is not a folder, lies past a symbolic link or another
// device, or cannot be opened is INVALID_PATH. Any other failure is the
// lister's own.
func entryPathError(path string, err error) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	switch failure.Code() {
	case apierr.CodeInvalidPath, apierr.CodeNotAContainer, apierr.CodeNoMeaningfulResult:
		details := map[string]any{"path": path}
		switch reason := failure.Details()["reason"]; {
		case reason == storage.ReasonNotAFolder, reason == storage.ReasonNestedMount:
			details["reason"] = reason
		case errors.Is(err, ErrNotInInventory):
			details["reason"] = "not_in_inventory"
		}
		return apierr.Wrap(apierr.CodeInvalidPath, failure.Message(), details, err)
	}

	return err
}

// entrySource chooses where a listing reads: the source asked for, else
// the cursor's, else the inventory in use when there is one, else live.
// Inventory with none in use is INVENTORY_REQUIRED.
func entrySource(id extid.StorageID, asked *storage.EntrySource, handle *storage.InventoryHandleRecord) (storage.EntrySource, error) {
	source := storage.EntrySourceLive
	if handle != nil {
		source = storage.EntrySourceInventory
	}
	if asked != nil {
		source = *asked
	}
	if source == storage.EntrySourceInventory && handle == nil {
		return "", storage.InventoryRequired(id.Owner(), storage.ReasonNoInventory, "no inventory is in use for this storage")
	}

	return source, nil
}

// liveFilesystemLevel reads one level of a reachable local Filesystem.
func (s *Service) liveFilesystemLevel(ctx context.Context, id extid.StorageID, path string, budget time.Duration) (level, error) {
	levelCtx, cancel := childrenMaterializationContext(ctx, budget)
	defer cancel()

	root, _, err := s.openLiveFilesystem(levelCtx, id)
	if stop, checkErr := levelEnded(ctx, levelCtx, err); stop || checkErr != nil {
		if root != nil {
			root.Close()
		}
		return level{truncated: stop}, checkErr
	}
	defer root.Close()

	if s.children == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	// A live read of a folder is one page that reads it to its end.
	read := func(ctx context.Context, cursor *string) (storage.FilesystemContentsResult, error) {
		return s.children.ListFilesystemChildren(ctx, root, storage.FilesystemContentsRequest{ID: id, Scope: path, Limit: math.MaxInt32, Cursor: cursor})
	}
	return filesystemLevel(ctx, levelCtx, id, path, read)
}

// checkLiveReachable is the reachability check of a live read of
// filesystem, made as the read is admitted. It opens the place of this
// record, the place the read lists, and no other. A record read without a
// marker expected reads the expectation again, so a marker written since
// is required, as an unmount after that write exposes a folder without it.
func (s *Service) checkLiveReachable(ctx context.Context, id extid.StorageID, filesystem storage.FilesystemRecord, readTop func(context.Context, string) (storage.TopMarker, error)) error {
	checked := filesystem
	if !checked.MarkerExpected {
		current, err := s.entriesFilesystem(ctx, id)
		if err != nil {
			return err
		}
		checked.MarkerExpected = current.MarkerExpected
	}

	return storage.CheckLiveReachable(ctx, checked, readTop)
}

// totalPageDirectories resolves the raw directory rows retained while listing
// the level. cutPage owns items, so the cached rows stay unmeasured.
func (s *Service) totalPageDirectories(ctx context.Context, id extid.StorageID, path string, handle storage.InventoryHandleRecord, items []Entry) error {
	var selected []storage.FilesystemInventoryDirectory
	for _, item := range items {
		if item.inventoryDirectory != nil {
			selected = append(selected, *item.inventoryDirectory)
		}
	}
	if len(selected) == 0 {
		return nil
	}

	filesystem, err := s.entriesFilesystem(ctx, id)
	if err != nil {
		return err
	}
	dirs, err := s.bucketSource.TotalFilesystemInventoryDirectories(ctx, id, filesystem, handle, path, selected)
	if err != nil {
		return err
	}
	if len(dirs) != len(selected) {
		return apierr.New(apierr.CodeInternal, "the inventory reader returned the wrong number of directories", nil)
	}

	at := 0
	for i, item := range items {
		if item.inventoryDirectory != nil {
			items[i].setDirectoryTotals(dirs[at])
			items[i].inventoryDirectory = nil
			at++
		}
	}
	return nil
}

type inventoryFolderKey struct {
	deferTotals bool
	pricing     string
	storage     extid.StorageID
	inventory   string
	manifest    string
	path        string
}

// cachedInventoryLevel is a level as it was read, which nothing changes, and
// the last order it was asked in by size or time (heldOrder).
type cachedInventoryLevel struct {
	key  inventoryFolderKey
	read level

	field      EntrySort
	descending bool
	ordered    []orderedEntry
}

// heldOrder is held's entries ordered by a field of the level alone, no
// registration's: the order they were last put in when it is the one asked,
// so that the pages of one walk sort the level once.
func (s *Service) heldOrder(held *cachedInventoryLevel, id extid.StorageID, field EntrySort, descending bool) []orderedEntry {
	cache := &s.inventoryFolder
	cache.mu.Lock()
	ordered, same := held.ordered, held.field == field && held.descending == descending
	cache.mu.Unlock()
	if same {
		return ordered
	}

	ordered = sortEntries(held.read.entries, id, field, descending, nil)
	cache.mu.Lock()
	held.field, held.descending, held.ordered = field, descending, ordered
	cache.mu.Unlock()
	return ordered
}

// Each version of a published inventory is immutable, and selecting
// another inventory or version changes the key. The stored level is
// read-only and has no registration data. A level held is checked again
// (CheckInventoryListing) before it is served, and reads nothing else.
func (s *Service) inventoryFolderLevel(ctx context.Context, id extid.StorageID, path string, handle *storage.InventoryHandleRecord, bucket *storage.BucketRecord, cost *storageCost, deferTotals bool) (*cachedInventoryLevel, error) {
	key := inventoryFolderKey{deferTotals: deferTotals, storage: id, inventory: inventoryIdentity(handle), manifest: handle.ManifestSHA256, path: path, pricing: cost.identity()}
	cache := &s.inventoryFolder
	cache.mu.Lock()
	last := cache.last
	cache.mu.Unlock()
	if last != nil && last.key == key {
		if s.bucketSource != nil {
			if err := s.bucketSource.CheckInventoryListing(ctx, id, *handle); err != nil {
				cache.mu.Lock()
				if cache.last == last {
					cache.last = nil
				}
				cache.mu.Unlock()
				return &cachedInventoryLevel{}, err
			}
		}
		return last, ctx.Err()
	}

	held := &cachedInventoryLevel{key: key}
	var err error
	if bucket == nil {
		held.read, err = s.readInventoryLevel(ctx, id, path, *handle, storage.FilesystemContentsRequest{DeferTotals: deferTotals})
	} else {
		held.read, err = s.sortableBucketLevel(ctx, id, *bucket, path, *handle, cost)
	}
	if err == nil && !held.read.truncated {
		cache.mu.Lock()
		if ctx.Err() == nil {
			cache.last = held
		}
		cache.mu.Unlock()
	}
	return held, err
}

// sortableBucketLevel reads a whole Bucket level from the version of its
// inventory handle names, or refuses one too large to sort
// (InventoryReader.ListSortableLevel). A child prefix has the totals the
// record holds for that version (knownPrefixes) where they have every figure
// an order needs, and every other one, and one that a sum gives the
// estimate of, is summed.
func (s *Service) sortableBucketLevel(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, path string, handle storage.InventoryHandleRecord, cost *storageCost) (level, error) {
	if s.bucketSource == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no reader of a Bucket is available", nil)
	}
	known := recordedPrefixes{}
	read := known.reader(s, id, path, handle, cost)
	stored := func(ctx context.Context, paths []string) (map[string]int64, error) {
		files, err := read(ctx, paths)
		maps.DeleteFunc(files, func(path string, _ int64) bool { return !known[path].orderable() })
		return files, err
	}
	listed, err := s.bucketSource.ListSortableLevel(ctx, bucket, BucketChildrenRequest{ID: id, Scope: path, Limit: childrenSortPageSize, Handle: &handle, RawKeys: true, Classes: cost.split(), Stored: stored})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return level{}, ctxErr
	}
	if err != nil {
		return level{}, err
	}

	result := level{observedAt: storage.Instant(listed.ObservedAt), unreadEntries: listed.UnreadEntries, excludedBelow: listed.Incomplete}
	if result.entries, err = bucketEntries(id, path, listed.Items, cost); err != nil {
		return level{}, err
	}
	known.fill(result.entries)
	return result, nil
}

// inventoryLevel reads one level of a Filesystem from the version of its
// inventory that handle names, never from the storage. A version that is
// gone is ErrInventoryMoved. A request's budget bounds a live read only, so
// this read has none.
func (s *Service) inventoryLevel(ctx context.Context, id extid.StorageID, path string, handle storage.InventoryHandleRecord) (level, error) {
	return s.readInventoryLevel(ctx, id, path, handle, storage.FilesystemContentsRequest{OneVersion: true})
}

func (s *Service) readInventoryLevel(ctx context.Context, id extid.StorageID, path string, handle storage.InventoryHandleRecord, request storage.FilesystemContentsRequest) (level, error) {
	if id.Type == extid.Bucket {
		bucket, err := s.entriesBucket(ctx, id)
		if err != nil {
			return level{}, err
		}
		return s.bucketLevel(ctx, id, bucket, path, 0, &handle, false, nil)
	}

	filesystem, err := s.entriesFilesystem(ctx, id)
	if err != nil {
		return level{}, err
	}
	if s.bucketSource == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no reader of a Filesystem's inventory is available", nil)
	}

	read := func(ctx context.Context, cursor *string) (storage.FilesystemContentsResult, error) {
		request.ID, request.Scope, request.Limit, request.Cursor = id, path, childrenSortPageSize, cursor
		return s.bucketSource.ListFilesystemInventoryChildren(ctx, filesystem, handle, request)
	}
	return filesystemLevel(ctx, ctx, id, path, read)
}

func (s *Service) entriesFilesystem(ctx context.Context, id extid.StorageID) (storage.FilesystemRecord, error) {
	filesystem, err := s.store.GetFilesystemByID(ctx, id.Payload)
	if errors.Is(err, storage.ErrFilesystemNotFound) {
		return storage.FilesystemRecord{}, storage.MapStorageNotFound(id, storage.ErrStorageNotFound)
	}

	return filesystem, err
}

func (s *Service) entriesBucket(ctx context.Context, id extid.StorageID) (storage.BucketRecord, error) {
	bucket, err := s.store.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, storage.ErrBucketNotFound) {
		return storage.BucketRecord{}, storage.MapStorageNotFound(id, storage.ErrStorageNotFound)
	}

	return bucket, err
}

// filesystemLevel reads every page of a Filesystem folder within levelCtx.
// The caller context distinguishes cancellation from the read budget.
func filesystemLevel(ctx, levelCtx context.Context, id extid.StorageID, path string, read func(context.Context, *string) (storage.FilesystemContentsResult, error)) (level, error) {
	result := level{}
	var cursor *string
	for {
		listed, err := read(levelCtx, cursor)
		if stop, err := levelEnded(ctx, levelCtx, err); stop || err != nil {
			return level{truncated: stop}, err
		}
		result.observedAt = storage.Instant(listed.ObservedAt)
		result.unreadEntries = listed.UnreadEntries
		result.folderUnread = listed.FolderUnreadEntries
		result.excludedBelow = result.excludedBelow || listed.ExcludedBelow
		if cursor == nil {
			result.nestedMountCount = listed.NestedMountCount
		}
		if listed.Truncated {
			result.truncated = true
			return result, nil
		}
		for _, listedEntry := range listed.Items {
			entry, err := filesystemEntry(id, path, listedEntry)
			if err != nil {
				return level{}, err
			}
			if entry.Issue != nil && *entry.Issue == storage.EntryIssueNestedMount {
				result.liveMountCount++
			}
			result.entries = append(result.entries, entry)
		}

		if listed.NextCursor == nil {
			return result, nil
		}
		if *listed.NextCursor == "" || (cursor != nil && *listed.NextCursor == *cursor) {
			return level{}, apierr.New(apierr.CodeInternal, "the inventory reader repeated a page", nil)
		}
		cursor = listed.NextCursor
	}
}

// bucketLevel reads every page of a Bucket prefix within budget: live when
// handle is nil, without credentials when anonymous, and otherwise from the
// inventory handle names, the one the listing selected, so that its rows
// are of the inventory the page names. Every key is kept as the reader's
// bytes, UTF-8 or not.
func (s *Service) bucketLevel(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, path string, budget time.Duration, handle *storage.InventoryHandleRecord, anonymous bool, cost *storageCost) (level, error) {
	if s.bucketSource == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no reader of a Bucket is available", nil)
	}
	live := handle == nil
	want := storage.EntrySourceInventory
	if live {
		want = storage.EntrySourceLive
	}

	levelCtx, cancel := childrenMaterializationContext(ctx, budget)
	defer cancel()

	result := level{}
	split := cost.split()
	var cursor *string
	for {
		listed, err := s.bucketSource.ListBucketChildren(levelCtx, bucket, BucketChildrenRequest{ID: id, Scope: path, Limit: childrenSortPageSize, Cursor: cursor, Live: live, Anonymous: anonymous, Handle: handle, RawKeys: true, Classes: split})
		if stop, err := levelEnded(ctx, levelCtx, err); stop || err != nil {
			return level{truncated: stop}, err
		}
		if listed.Source != want {
			return level{}, apierr.New(apierr.CodeInternal, "the Bucket reader served another source than the one chosen", nil)
		}
		result.observedAt = storage.Instant(listed.ObservedAt)
		result.unreadEntries = listed.UnreadEntries
		result.excludedBelow = result.excludedBelow || listed.Incomplete
		if listed.Truncated {
			result.truncated = true
			return result, nil
		}
		entries, err := bucketEntries(id, path, listed.Items, cost)
		if err != nil {
			return level{}, err
		}
		result.entries = append(result.entries, entries...)

		if listed.NextCursor == nil {
			return result, nil
		}
		if *listed.NextCursor == "" || (cursor != nil && *listed.NextCursor == *cursor) {
			return level{}, apierr.New(apierr.CodeInternal, "the Bucket reader repeated a page", nil)
		}
		cursor = listed.NextCursor
	}
}

// levelEnded tells a read the caller gave up on, which is the caller's
// error, from one the budget ended, which stops the level as truncated.
func levelEnded(ctx, levelCtx context.Context, err error) (bool, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if errors.Is(levelCtx.Err(), context.DeadlineExceeded) {
		return true, nil
	}

	return false, err
}

// filesystemEntry preserves each recorded figure independently, including a
// folder's file count when the inventory records no file lengths.
func filesystemEntry(id extid.StorageID, scope string, listed storage.FilesystemEntry) (Entry, error) {
	key := []byte(strings.TrimSuffix(string(listed.Key), "/"))
	name, err := entryName(key, directoryPrefix(scope))
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{inventoryDirectory: listed.Directory, Key: key, Name: name, Kind: filesystemEntryKind(listed.Kind), Issue: listed.Issue}
	if path := string(key); storagepath.Valid(id, path) && path != "" {
		entry.Path = &path
	}
	if listed.LinkTarget != nil {
		entry.LinkTarget = append([]byte(nil), *listed.LinkTarget...)
	}

	if entry.Kind == EntryKindFile {
		entry.Exact = &EntryExact{SizeBytes: listed.Length, AllocatedBytes: listed.Size, ModifiedAt: listedTime(listed.LastModified)}
	}
	entry.setDirectoryTotals(listed)
	return entry, nil
}

// setDirectoryTotals sets a directory's subtree from its totals, which
// count its own blocks with its entries'.
func (entry *Entry) setDirectoryTotals(listed storage.FilesystemEntry) {
	entry.SubtreeMultiNameLimit = listed.SubtreeMultiNameLimit
	if stats := listed.Stats; entry.Kind == EntryKindDirectory && stats != nil && entry.Issue == nil {
		entry.Subtree = &EntrySubtree{Files: stats.Count, SizeBytes: listed.SubtreeLength, AllocatedBytes: stats.Bytes, ModifiedAt: listedTime(stats.ModifiedAt), LeftOut: stats.LeftOut}
	}
}

// entryName is an entry's own name, the rest of its key after the level's.
// A key outside the level, or the level itself, is a reader's fault.
func entryName(key []byte, levelKey string) ([]byte, error) {
	if len(key) <= len(levelKey) || !bytes.HasPrefix(key, []byte(levelKey)) {
		return nil, apierr.New(apierr.CodeInternal, "the reader listed an entry outside the level", nil)
	}

	return key[len(levelKey):], nil
}

func filesystemEntryKind(kind string) EntryKind {
	switch kind {
	case "file":
		return EntryKindFile
	case "dir", "":
		return EntryKindDirectory
	case "symlink":
		return EntryKindSymlink
	case "hardlink", "other":
		return EntryKindOther
	default:
		return EntryKindOther
	}
}

// bucketEntries are the entries of a Bucket level at scope that children
// are, each priced by cost when there is one.
func bucketEntries(id extid.StorageID, scope string, children []BucketChild, cost *storageCost) ([]Entry, error) {
	entries := make([]Entry, 0, len(children))
	for _, child := range children {
		entry, err := bucketEntry(id, scope, child)
		if err != nil {
			return nil, err
		}
		if cost != nil {
			entry.Cost, entry.ObjectsAtMinimum = cost.row(child.Classes)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// bucketEntry is one listed object or key prefix. Its figures are lengths;
// a Bucket has no space on disk. A prefix that is also an object is one
// entry with both: a reader gives it as a prefix row with the object's
// figures, or as a navigable object row with the prefix's totals.
func bucketEntry(id extid.StorageID, scope string, child BucketChild) (Entry, error) {
	key := []byte(child.Path)
	name, err := entryName(key, scope)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{Key: key, Name: name, Kind: EntryKindObject, NotSized: child.NotSized}
	if utf8.Valid(key) && storagepath.Valid(id, child.Path) {
		path := child.Path
		entry.Path = &path
	}
	if child.ExactBytes != nil || child.Type == EntryKindObject {
		entry.Exact = &EntryExact{SizeBytes: child.ExactBytes, ModifiedAt: listedTime(child.ExactModifiedAt)}
	}
	if child.Type == EntryKindPrefix || child.Navigable {
		entry.Kind = EntryKindPrefix
		if entry.Exact != nil {
			entry.Kind = EntryKindObjectAndPrefix
		}
		if stats := child.ListingStats; stats != nil {
			entry.Subtree = &EntrySubtree{Files: stats.Count, SizeBytes: stats.Bytes, ModifiedAt: listedTime(stats.ModifiedAt), LeftOut: stats.LeftOut}
		}
	}

	return entry, nil
}

// joinRegistrations projects exact registrations and effective tags onto
// addressable entries and returns the direct tags used for sorting. Bucket
// ancestor paths follow the registered tag inheritance rule, even for a
// listing of a partial key prefix.
func (s *Service) joinRegistrations(ctx context.Context, id extid.StorageID, items []Entry, includeAutomatic bool) ([]storage.TagRecord, error) {
	paths := make([]string, 0, len(items))
	tagPaths := make(map[string]bool)
	for _, item := range items {
		if item.Path == nil {
			continue
		}
		paths = append(paths, *item.Path)
		for _, path := range storage.PathAndAbove(id, *item.Path) {
			tagPaths[path] = true
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}

	records, err := s.store.ListRegistrationsForPaths(ctx, id, paths)
	if err != nil {
		return nil, storage.MapStorageNotFound(id, err)
	}
	tags, err := s.store.ListTagsForPaths(ctx, id.Owner(), slices.Collect(maps.Keys(tagPaths)))
	if err != nil {
		return nil, storage.MapStorageNotFound(id, err)
	}

	registered := make(map[string]*storage.PathRecord, len(records))
	for index := range records {
		record := &records[index]
		registered[record.Path] = record
	}
	direct := make(map[string][]storage.TagRecord)
	for _, tag := range tags {
		direct[tag.Path] = append(direct[tag.Path], tag)
	}

	for index := range items {
		item := &items[index]
		if item.Path == nil {
			continue
		}
		item.Registration = registered[*item.Path]
		// Unless asked, a build's registrations change no entry (pathcond.RegistrationMethod).
		if item.Registration != nil && item.Registration.RegistrationMethod.Automatic() && !includeAutomatic {
			item.Registration, item.hiddenAutomatic = nil, true
		}
		for _, path := range storage.PathAndAbove(id, *item.Path) {
			item.Tags = append(item.Tags, direct[path]...)
		}
	}

	return tags, nil
}
