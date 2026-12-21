// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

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
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storagepath"
)

// EntrySource is where a listing of entries is read from.
type EntrySource string

const (
	// EntrySourceLive reads the storage itself.
	EntrySourceLive EntrySource = "live"
	// EntrySourceInventory reads the inventory in use.
	EntrySourceInventory EntrySource = "inventory"
)

// EntryIssue records why a filesystem listing skipped an entry or its contents.
type EntryIssue string

// Issues reported by filesystem readers.
const (
	EntryIssueError       EntryIssue = "entry_error"
	EntryIssueNestedMount EntryIssue = "nested_mount"

	// EntryIssuePermissionDenied and EntryIssueIOError mark a folder the
	// listing recorded it could not read for that class of reason.
	EntryIssuePermissionDenied EntryIssue = "permission_denied"
	EntryIssueIOError          EntryIssue = "io_error"
)

// ListingStats holds the recursive totals a reader observed for a directory or prefix.
// Bytes sums the values the listing records, and LeftOut counts what it
// leaves out (reconcile.Known).
type ListingStats struct {
	Count      int64      `json:"count"`
	Bytes      *int64     `json:"bytes"`
	ModifiedAt *time.Time `json:"modified_at"`
	LeftOut    `json:"-"`
}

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

	Source      *EntrySource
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
	inventoryDirectory *FilesystemInventoryDirectory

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
	Issue *EntryIssue

	// LinkTarget is the bytes a symbolic link holds, when the listing
	// recorded them. The link is never followed.
	LinkTarget []byte

	// Registration is the registered path at Path, or nil; Tags are the
	// tags set on it and on the paths above it, in the same storage.
	Registration *PathRecord
	Tags         []TagRecord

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
	LeftOut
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
	Source      EntrySource
	InventoryID *extid.Payload
	ObservedAt  time.Time
	Truncated   bool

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
// (BucketLevelSortChecker). It never follows a symbolic link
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
	if err := validatePath(id, path); err != nil {
		return EntryPage{}, invalidEntriesPath(path)
	}
	if bucketObjectPath(id, path) {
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
		return EntryPage{}, mapStorageNotFound(id, err)
	}
	position, source, err := entryPosition(id, path, request, handle)
	if err != nil {
		return EntryPage{}, err
	}

	var aboveScope bool
	if source == EntrySourceInventory {
		child, err := InventoryScopeChild(id, *handle, path)
		if err != nil {
			return EntryPage{}, err
		}
		aboveScope = child != ""
		if aboveScope && request.Cursor != nil {
			return EntryPage{}, invalidEntryCursor()
		}
	}

	var read level
	var bucket *BucketRecord
	var cost *storageCost
	if id.Type == extid.Bucket {
		record, err := s.entriesBucket(ctx, id)
		if err != nil {
			return EntryPage{}, err
		}
		if source == EntrySourceLive && !record.LiveListing {
			return EntryPage{}, LiveListingOff(id)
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
	namesFirst := bucket != nil && source == EntrySourceInventory && (aboveScope || byName && !request.Descending)
	if !namesFirst && position.token != "" {
		return EntryPage{}, invalidEntryCursor()
	}
	checker, canCheck := s.bucketSource.(BucketLevelSortChecker)
	if bucket != nil && source == EntrySourceInventory && !namesFirst && canCheck {
		if err := checker.CheckLevelSortable(ctx, *bucket, id, *handle, path); err != nil {
			return EntryPage{}, entryPathError(path, err)
		}
	}

	reader, canTotalPage := s.bucketSource.(filesystemPageTotals)
	pageTotals := !aboveScope && canTotalPage && source == EntrySourceInventory && id.Type == extid.Filesystem && byName
	if source == EntrySourceLive && bucket != nil {
		read, err = s.bucketLevel(ctx, id, *bucket, path, request.MaxDuration, nil, request.Anonymous, cost)
	} else if source == EntrySourceLive {
		read, err = s.liveFilesystemLevel(ctx, id, path, request.MaxDuration)
	} else if !namesFirst {
		read, err = s.inventoryFolderLevel(ctx, id, path, handle, bucket, cost, pageTotals)
		read.entries = slices.Clone(read.entries)
	}
	if err != nil {
		return EntryPage{}, entryPathError(path, err)
	}

	page := EntryPage{NestedMountCount: read.nestedMountCount, Source: source, ObservedAt: read.observedAt, Truncated: read.truncated, ExcludedBelow: read.excludedBelow, Items: []Entry{}}
	if source == EntrySourceInventory {
		page.InventoryID = handle.InventoryID
		page.ObservedAt = listingFinishedAt(handle)
	} else if page.ObservedAt.IsZero() {
		page.ObservedAt = Instant(s.now())
	}
	if source == EntrySourceLive && id.Type == extid.Filesystem && (read.liveMountCount > 0 || read.mountCountKnown()) {
		page.NestedMountCount = &read.liveMountCount
	}
	page.UnreadEntries = unreadOfPage(read)
	switch {
	case source == EntrySourceInventory && handle.UnreadEntriesOnly != nil && read.folderUnread != nil:
		// The inventory's only shortfall is its unread entries, and it
		// records where each lies: the page counts those that bear on
		// the folder, and is complete when none does.
		page.UnreadEntries = *read.folderUnread
		if !page.Truncated && !page.ExcludedBelow && page.UnreadEntries > 0 {
			page.UnreadEntriesOnly = read.folderUnread
		}
	case source == EntrySourceInventory && !page.Truncated && !page.ExcludedBelow &&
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

	var sortTags TagSortIndex
	joinBeforeSort := request.Sort == EntrySortRegistered || request.Sort == EntrySortTags
	if joinBeforeSort {
		tags, err := s.joinRegistrations(ctx, id, read.entries, request.IncludeAutomatic)
		if err != nil {
			return EntryPage{}, err
		}
		if request.Sort == EntrySortTags {
			sortTags = IndexSortTags(tags)
		}
	}

	ordered := sortEntries(read.entries, id, request.Sort, request.Descending, sortTags)
	items, next, err := cutPage(ordered, position, request, id, path, source, handle)
	if err != nil {
		return EntryPage{}, err
	}
	if pageTotals {
		if err := s.totalPageDirectories(ctx, reader, id, path, *handle, items); err != nil {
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
			return entry.Issue != nil && *entry.Issue == EntryIssueError
		})
}

// listingFinishedAt is when the listing of the inventory in use ended, as
// its record holds it, and zero when the record holds none. It is never
// the inventory's publication, which comes later.
func listingFinishedAt(handle *InventoryHandleRecord) time.Time {
	if handle.ListingFinishedAt == nil {
		return time.Time{}
	}

	return handle.ListingFinishedAt.UTC()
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
	if err := validatePath(id, path); err != nil {
		return invalidEntriesPath(path)
	}
	if bucketObjectPath(id, path) {
		return invalidEntriesPath(path)
	}

	return nil
}

func bucketObjectPath(id extid.StorageID, path string) bool {
	return id.Type == extid.Bucket && path != "" && !strings.HasSuffix(path, "/")
}

type bucketObjectReader interface {
	BucketObjectPresent(context.Context, extid.StorageID, BucketRecord, string, *InventoryHandleRecord, bool) (bool, error)
}

// bucketObjectEntriesError preserves the path refusal even when the selected
// source cannot be read. An exact lookup can only add evidence to it.
func (s *Service) bucketObjectEntriesError(ctx context.Context, id extid.StorageID, path string, request EntriesRequest) error {
	refusal := invalidEntriesPath(path)
	reader, ok := s.bucketSource.(bucketObjectReader)
	if !ok {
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
	if err != nil || (source == EntrySourceLive && !bucket.LiveListing) || ctx.Err() != nil {
		return refusal
	}
	if source == EntrySourceLive {
		handle = nil
	} else if err := CheckInventoryScope(id, *handle, path); err != nil {
		return err
	}
	present, err := reader.BucketObjectPresent(ctx, id, bucket, path, handle, request.Anonymous)
	if ctx.Err() != nil {
		return refusal
	}
	if present {
		return entryPathError(path, NotAFolder())
	}
	if handle != nil && errors.Is(err, ErrNotInInventory) {
		return entryPathError(path, apierr.Wrap(apierr.CodeInvalidPath, refusal.Message(), nil, err))
	}
	return refusal
}

func invalidEntriesPath(path string) *apierr.Error {
	return apierr.New(apierr.CodeInvalidPath, "the path is not a folder or key prefix that can be listed", map[string]any{"path": path})
}

// NotAFolder reports a lister's refusal when the selected path is a file
// or object and has no contents to list.
func NotAFolder() error {
	return apierr.New(apierr.CodeNotAContainer, "selected path is not a container", map[string]any{"reason": "not_a_folder"})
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
		if failure.Code() == apierr.CodeNotAContainer && failure.Details()["reason"] == "not_a_folder" {
			details["reason"] = "not_a_folder"
		} else if errors.Is(err, ErrNotInInventory) {
			details["reason"] = "not_in_inventory"
		}
		return apierr.Wrap(apierr.CodeInvalidPath, failure.Message(), details, err)
	}

	return err
}

// entrySource chooses where a listing reads: the source asked for, else
// the cursor's, else the inventory in use when there is one, else live.
// Inventory with none in use is INVENTORY_REQUIRED.
func entrySource(id extid.StorageID, asked *EntrySource, handle *InventoryHandleRecord) (EntrySource, error) {
	source := EntrySourceLive
	if handle != nil {
		source = EntrySourceInventory
	}
	if asked != nil {
		source = *asked
	}
	if source == EntrySourceInventory && handle == nil {
		return "", InventoryRequired(id.Owner(), ReasonNoInventory, "no inventory is in use for this storage")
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
	read := func(ctx context.Context, cursor *string) (FilesystemContentsResult, error) {
		return s.children.ListFilesystemChildren(ctx, root, FilesystemContentsRequest{ID: id, Scope: path, Limit: math.MaxInt32, Cursor: cursor})
	}
	return filesystemLevel(ctx, levelCtx, id, path, read)
}

// checkLiveReachable is the reachability check of a live read of
// filesystem, made as the read is admitted. It opens the place of this
// record, the place the read lists, and no other. A record read without a
// marker expected reads the expectation again, so a marker written since
// is required, as an unmount after that write exposes a folder without it.
func (s *Service) checkLiveReachable(ctx context.Context, id extid.StorageID, filesystem FilesystemRecord, readTop func(context.Context, string) (TopMarker, error)) error {
	checked := filesystem
	if !checked.MarkerExpected {
		current, err := s.entriesFilesystem(ctx, id)
		if err != nil {
			return err
		}
		checked.MarkerExpected = current.MarkerExpected
	}

	directory, err := locatorDirectory(checked.CurrentLocator)
	if err != nil {
		return err
	}
	if checked.MarkerExpected {
		_, err := checkReachableTop(ctx, checked, directory, readTop)
		return err
	}

	// An unmarked Filesystem still has to be mounted at its recorded root.
	top, err := readTop(ctx, directory)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, mounts.ErrNoLookup):
		return nil
	case errors.Is(err, ErrDirectoryUnreachable):
		return errNotReachable(checked, TopMarker{Marker: markerPath(directory)}, UnreachableNotAMount)
	case err != nil:
		return errReadTop(directory, err)
	case !top.Top():
		return errNotReachable(checked, top, UnreachableNotAMount)
	}

	return nil
}

type filesystemPageTotals interface {
	TotalFilesystemInventoryDirectories(context.Context, extid.StorageID, FilesystemRecord, InventoryHandleRecord, string, []FilesystemInventoryDirectory) ([]FilesystemEntry, error)
}

// totalPageDirectories resolves the raw directory rows retained while listing
// the level. cutPage owns items, so the cached rows stay unmeasured.
func (s *Service) totalPageDirectories(ctx context.Context, reader filesystemPageTotals, id extid.StorageID, path string, handle InventoryHandleRecord, items []Entry) error {
	var selected []FilesystemInventoryDirectory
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
	dirs, err := reader.TotalFilesystemInventoryDirectories(ctx, id, filesystem, handle, path, selected)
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

type cachedInventoryLevel struct {
	key  inventoryFolderKey
	read level
}

type inventoryListingChecker interface {
	CheckInventoryListing(context.Context, extid.StorageID, InventoryHandleRecord) error
}

// Each version of a published inventory is immutable, and selecting
// another inventory or version changes the key. The stored level is
// read-only and has no registration data.
func (s *Service) inventoryFolderLevel(ctx context.Context, id extid.StorageID, path string, handle *InventoryHandleRecord, bucket *BucketRecord, cost *storageCost, deferTotals bool) (level, error) {
	key := inventoryFolderKey{deferTotals: deferTotals, storage: id, inventory: inventoryIdentity(handle), manifest: handle.ManifestSHA256, path: path, pricing: cost.identity()}
	cache := &s.inventoryFolder
	cache.mu.Lock()
	last := cache.last
	cache.mu.Unlock()
	if last != nil && last.key == key {
		if checker, ok := s.bucketSource.(inventoryListingChecker); ok {
			if err := checker.CheckInventoryListing(ctx, id, *handle); err != nil {
				cache.mu.Lock()
				if cache.last == last {
					cache.last = nil
				}
				cache.mu.Unlock()
				return level{}, err
			}
		}
		return last.read, ctx.Err()
	}

	var read level
	var err error
	if bucket == nil {
		read, err = s.readInventoryLevel(ctx, id, path, *handle, deferTotals)
	} else {
		read, err = s.bucketLevel(ctx, id, *bucket, path, 0, handle, false, cost)
	}
	if err == nil && !read.truncated {
		cache.mu.Lock()
		if ctx.Err() == nil {
			cache.last = &cachedInventoryLevel{key: key, read: read}
		}
		cache.mu.Unlock()
	}
	return read, err
}

// inventoryLevel reads one level from the inventory in use, never from
// the storage. A request's budget bounds a live read only, so this read has
// none.
func (s *Service) inventoryLevel(ctx context.Context, id extid.StorageID, path string, handle InventoryHandleRecord) (level, error) {
	return s.readInventoryLevel(ctx, id, path, handle, false)
}

func (s *Service) readInventoryLevel(ctx context.Context, id extid.StorageID, path string, handle InventoryHandleRecord, deferTotals bool) (level, error) {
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
	source := s.filesystemInventorySource()
	if source == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no reader of a Filesystem's inventory is available", nil)
	}

	read := func(ctx context.Context, cursor *string) (FilesystemContentsResult, error) {
		return source.ListFilesystemInventoryChildren(ctx, filesystem, handle, FilesystemContentsRequest{ID: id, Scope: path, Limit: childrenSortPageSize, Cursor: cursor, DeferTotals: deferTotals})
	}
	return filesystemLevel(ctx, ctx, id, path, read)
}

func (s *Service) entriesFilesystem(ctx context.Context, id extid.StorageID) (FilesystemRecord, error) {
	filesystem, err := s.repository.GetFilesystemByID(ctx, id.Payload)
	if errors.Is(err, ErrFilesystemNotFound) {
		return FilesystemRecord{}, mapStorageNotFound(id, ErrStorageNotFound)
	}

	return filesystem, err
}

func (s *Service) entriesBucket(ctx context.Context, id extid.StorageID) (BucketRecord, error) {
	bucket, err := s.repository.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, ErrBucketNotFound) {
		return BucketRecord{}, mapStorageNotFound(id, ErrStorageNotFound)
	}

	return bucket, err
}

// filesystemLevel reads every page of a Filesystem folder within levelCtx.
// The caller context distinguishes cancellation from the read budget.
func filesystemLevel(ctx, levelCtx context.Context, id extid.StorageID, path string, read func(context.Context, *string) (FilesystemContentsResult, error)) (level, error) {
	result := level{}
	var cursor *string
	for {
		listed, err := read(levelCtx, cursor)
		if stop, err := levelEnded(ctx, levelCtx, err); stop || err != nil {
			return level{truncated: stop}, err
		}
		result.observedAt = Instant(listed.ObservedAt)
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
			if entry.Issue != nil && *entry.Issue == EntryIssueNestedMount {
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
func (s *Service) bucketLevel(ctx context.Context, id extid.StorageID, bucket BucketRecord, path string, budget time.Duration, handle *InventoryHandleRecord, anonymous bool, cost *storageCost) (level, error) {
	if s.bucketSource == nil {
		return level{}, apierr.New(apierr.CodeUnavailable, "no reader of a Bucket is available", nil)
	}
	live := handle == nil
	want := EntrySourceInventory
	if live {
		want = EntrySourceLive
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
		result.observedAt = Instant(listed.ObservedAt)
		result.unreadEntries = listed.UnreadEntries
		result.excludedBelow = result.excludedBelow || listed.Incomplete
		if listed.Truncated {
			result.truncated = true
			return result, nil
		}
		for _, child := range listed.Items {
			entry, err := bucketEntry(id, path, child)
			if err != nil {
				return level{}, err
			}
			if cost != nil {
				entry.Cost, entry.ObjectsAtMinimum = cost.row(child.Classes)
			}
			result.entries = append(result.entries, entry)
		}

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
func filesystemEntry(id extid.StorageID, scope string, listed FilesystemEntry) (Entry, error) {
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
func (entry *Entry) setDirectoryTotals(listed FilesystemEntry) {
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
	default:
		return EntryKindOther
	}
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
func (s *Service) joinRegistrations(ctx context.Context, id extid.StorageID, items []Entry, includeAutomatic bool) ([]TagRecord, error) {
	paths := make([]string, 0, len(items))
	tagPaths := make(map[string]bool)
	for _, item := range items {
		if item.Path == nil {
			continue
		}
		paths = append(paths, *item.Path)
		for _, path := range PathAndAbove(id, *item.Path) {
			tagPaths[path] = true
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}

	records, err := s.repository.ListRegistrationsForPaths(ctx, id, paths)
	if err != nil {
		return nil, mapStorageNotFound(id, err)
	}
	tags, err := s.repository.ListTagsForPaths(ctx, id.Owner(), slices.Collect(maps.Keys(tagPaths)))
	if err != nil {
		return nil, mapStorageNotFound(id, err)
	}

	registered := make(map[string]*PathRecord, len(records))
	for index := range records {
		record := &records[index]
		registered[record.Path] = record
	}
	direct := make(map[string][]TagRecord)
	for _, tag := range tags {
		direct[tag.Path] = append(direct[tag.Path], tag)
	}

	for index := range items {
		item := &items[index]
		if item.Path == nil {
			continue
		}
		item.Registration = registered[*item.Path]
		if item.Registration != nil && item.Registration.RegistrationMethod.Automatic() && !includeAutomatic {
			item.Registration, item.hiddenAutomatic = nil, true
		}
		for _, path := range PathAndAbove(id, *item.Path) {
			item.Tags = append(item.Tags, direct[path]...)
		}
	}

	return tags, nil
}
