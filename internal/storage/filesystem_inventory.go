// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// FilesystemInventoryDirectory keeps the listing fields needed to total a
// selected directory and to recognize an empty mount point.
type FilesystemInventoryDirectory struct {
	Key            []byte
	Device         *uint64
	AllocatedBytes *int64
}

// FilesystemEntry is one entry of a Filesystem's contents, live or from its
// inventory, as a contents row: the listing's key bytes (relative to the
// root, a directory's ending in "/"), its kind as swath lists it (empty only
// for a directory listed without its own row), and its nullable size (space
// on disk), st_mtime and link target.
type FilesystemEntry struct {
	// Directory is retained only when the inventory read deferred its totals.
	Directory *FilesystemInventoryDirectory
	Key       []byte
	Kind      string

	// Size is the space the entry takes on disk, nil when the listing
	// recorded none.
	Size *int64

	// Length is a file's length, nil when the listing recorded none.
	Length       *int64
	LastModified *time.Time
	LinkTarget   *[]byte

	// Stats is a directory's files beneath it, from the inventory: their
	// count, and their bytes or nil when they were not summed or a file has
	// no size. Nil when the directory was not counted.
	Stats *ListingStats

	// SubtreeLength is the sum of the lengths of a directory's files
	// beneath it, a hard-linked file once; nil when Stats is nil, a file
	// has no length, or a file was left out of the count.
	SubtreeLength *int64

	// SubtreeMultiNameLimit marks a folder total omitted because the read
	// exceeded its limit on files with several names.
	SubtreeMultiNameLimit bool

	// Issue is why a live entry is not navigable: a directory on another
	// device than the root, or a directory whose metadata could not be
	// read. Nil otherwise.
	Issue *EntryIssue
}

// FilesystemContentsRequest constrains one contents page of a Filesystem,
// read from its tree or its attached inventory. Scope is the directory's
// canonical path.
type FilesystemContentsRequest struct {
	// DeferTotals lists the level before selecting the folders to measure.
	DeferTotals bool
	ID          extid.StorageID
	Scope       string
	Limit       int
	Cursor      *string
	MaxDuration time.Duration
}

// FilesystemContentsResult is one contents page.
type FilesystemContentsResult struct {
	// NestedMountCount reports the count for the listed scope when known.
	NestedMountCount *int64

	Items      []FilesystemEntry
	Total      *int64
	NextCursor *string
	Truncated  bool
	ObservedAt time.Time

	// UnreadEntries is how many entries an inventory could not read; they
	// and anything under them are missing from every page.
	UnreadEntries int64

	// FolderUnreadEntries is how many of them lie at, under or above the
	// listed folder, when the inventory records the place of each that
	// bears on it; nil when it does not, and then any of UnreadEntries may.
	FolderUnreadEntries *int64

	// ExcludedBelow reports a coverage shortfall under the directory due
	// to a listing exclusion or an unresolved mount boundary. The rows
	// are kept and the level's coverage is truncated.
	ExcludedBelow bool
}

// FilesystemInventoryChildrenSource lists a Filesystem's contents from its
// attached inventory, without reading the tree.
type FilesystemInventoryChildrenSource interface {
	ListFilesystemInventoryChildren(context.Context, FilesystemRecord, InventoryHandleRecord, FilesystemContentsRequest) (FilesystemContentsResult, error)
}

// filesystemInventorySource is the inventory producer the Bucket children
// source also serves, or nil.
func (s *Service) filesystemInventorySource() FilesystemInventoryChildrenSource {
	source, _ := s.bucketSource.(FilesystemInventoryChildrenSource)
	return source
}
