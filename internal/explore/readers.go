// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// BucketChild is one immediate Bucket child, from a live listing or an
// attached inventory, before sparse path state joins.
type BucketChild struct {
	Path            string
	Type            EntryKind
	Navigable       bool
	ExactBytes      *int64
	ExactModifiedAt *time.Time

	// ListingStats is a grouped prefix's recursive totals when the producer
	// read them as listing evidence; nil otherwise.
	ListingStats *storage.ListingStats

	// NotSized marks a prefix whose totals a page with BoundedSums left
	// out, as summing them would read too much.
	NotSized bool

	// Classes are the row's objects by storage class and size band, as
	// the request's ClassSplit asks: a prefix's objects, the ones
	// ListingStats counts, or an object row's own object. Nil when the
	// request asks for none, the page is listed live, the objects were not
	// counted or not all read, or one has no size or a sum overflows.
	Classes []ClassBand
}

// ClassSplit asks an inventory-served page for each row's objects by
// storage class and size band (BucketChild.Classes). SizeBounds are positive
// and ascending: band i holds the sizes below SizeBounds[i] and not below
// SizeBounds[i-1], and the last band the sizes not below the last bound.
type ClassSplit struct {
	SizeBounds []int64

	// Pricing names the price line the rows are priced at. An inventory
	// cursor keeps it, and a continuation under another price line, or
	// none, is refused as a cursor that no longer matches.
	Pricing string
}

// ClassBand is a row's objects of one storage class whose sizes lie in one
// band of its ClassSplit.
type ClassBand struct {
	// Class is the objects' storage class, "" for objects with none.
	Class string

	// Below is the band's exclusive upper size bound, 0 for the last band,
	// which has none.
	Below int64

	Objects int64
	Bytes   int64
}

// BucketChildrenRequest constrains one shallow Bucket listing.
type BucketChildrenRequest struct {
	ID          extid.StorageID
	Scope       string
	Limit       int
	Cursor      *string
	MaxDuration time.Duration

	// Live asks for the provider's listing even when an inventory is
	// attached or the Bucket's live listing is off.
	Live bool

	// Anonymous reads a live page without credentials, whatever the
	// server's environment holds.
	Anonymous bool

	// Classes asks an inventory-served page to split each row's objects
	// by storage class and size band; nil asks for no split.
	Classes *ClassSplit

	// Handle, when set, is the inventory handle an inventory-served page
	// reads, in place of the one the reader would look up, so that the
	// caller's handle and the page's rows are of one inventory.
	Handle *storage.InventoryHandleRecord

	// RawKeys keeps an inventory row whose key is not UTF-8 or holds a NUL,
	// for a caller that carries keys as bytes; without it such a row is
	// skipped.
	RawKeys bool

	// BoundedSums sums an inventory page's child prefixes only where that
	// is cheap, so that the page answers quickly however large the level
	// is: a prefix that holds too many objects, or that the page's time
	// for counts and sums does not reach, is NotSized, with no totals.
	BoundedSums bool

	// Stored, when set, reports those of paths, child prefixes of the
	// level, whose totals the caller has from the record, by the count of
	// files those totals give: a page with BoundedSums, and
	// ListSortableLevel, read nothing under them.
	Stored func(ctx context.Context, paths []string) (map[string]int64, error)
}

// BucketChildrenResult is one completed or time-limited shallow Bucket listing.
type BucketChildrenResult struct {
	Items      []BucketChild
	Total      *int64
	NextCursor *string
	Truncated  bool
	ObservedAt time.Time

	// UnreadEntries counts the entries an inventory's listing may lack,
	// where it knows how many, and Incomplete says it may lack entries it
	// does not count, as a listing that stopped early does: its counts
	// are then lower bounds.
	UnreadEntries int64
	Incomplete    bool

	// Source names the producer that served the page.
	Source storage.EntrySource
}

// BucketChildrenSource lists immediate Bucket rows without changing sparse
// path state.
type BucketChildrenSource interface {
	ListBucketChildren(context.Context, storage.BucketRecord, BucketChildrenRequest) (BucketChildrenResult, error)
}

// FilesystemInventoryChildrenSource lists a Filesystem's contents from its
// attached inventory, without reading the tree.
type FilesystemInventoryChildrenSource interface {
	ListFilesystemInventoryChildren(context.Context, storage.FilesystemRecord, storage.InventoryHandleRecord, storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error)
}

// InventoryReader is what an explore service reads levels, keys and grouped
// totals of inventories, and a Bucket's levels live, through (Readers.Buckets):
// the levels of a listing of entries and the checks made before one is read
// or served again, a key of a Bucket a path resolves to, the own totals of
// the Filesystems a grouped query reads, and where a public GCS Bucket is
// kept.
type InventoryReader interface {
	BucketChildrenSource
	FilesystemInventoryChildrenSource

	// TotalFilesystemInventoryDirectories measures together the
	// directories of one page of a Filesystem's inventory level, whose
	// totals the level was listed without.
	TotalFilesystemInventoryDirectories(ctx context.Context, id extid.StorageID, filesystem storage.FilesystemRecord, handle storage.InventoryHandleRecord, path string, directories []storage.FilesystemInventoryDirectory) ([]storage.FilesystemEntry, error)

	// ListSortableLevel reads the whole Bucket level request asks for from
	// the version of its inventory request.Handle names, which it reads
	// alone (ErrInventoryMoved), for an order that needs every entry's
	// figures: as the pages of ListBucketChildren joined, with Limit
	// entries of the level read, and summed, at once. Before it sums any
	// child prefix it refuses, with SORT_READ_LIMIT, a level that has too
	// many entries to order, or holds too many objects for every one of its
	// child prefixes to be summed. It sums no prefix that Stored, when set,
	// reports the caller has the totals of.
	ListSortableLevel(ctx context.Context, bucket storage.BucketRecord, request BucketChildrenRequest) (BucketChildrenResult, error)

	// CheckInventoryListing checks again, before a level cached from the
	// listing handle names is served, that the listing is still the one
	// handle names and one the reader reads.
	CheckInventoryListing(ctx context.Context, id extid.StorageID, handle storage.InventoryHandleRecord) error

	// BucketObjectPresent looks up one exact key of a Bucket, in its
	// inventory when handle is not nil and else live, anonymously with
	// anonymous. A confirmed miss of an inventory is ErrNotInInventory.
	BucketObjectPresent(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle *storage.InventoryHandleRecord, anonymous bool) (bool, error)

	// InventoryBucketFolder looks up one key of a Bucket in the version of
	// its inventory handle names (KeyInInventory), with one lookup, and
	// with folder a page of one entry under key+"/". A version no longer
	// readable is ErrInventoryMoved.
	InventoryBucketFolder(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle storage.InventoryHandleRecord, folder bool) (KeyInInventory, error)

	// ReadGroupOwn reads the inventory in use of the Filesystem id into
	// the own totals of the members of selection and the paths inside
	// them (storage.GroupInventory.Own).
	ReadGroupOwn(ctx context.Context, id extid.StorageID, selection storage.GroupInventory) (map[string]*storage.GroupOwn, error)

	// PublicGCSLocation reads where a public GCS Bucket is kept, with the
	// unsigned binding it is listed with, for the prices of a level of it
	// read live. The caller bounds it with ctx.
	PublicGCSLocation(ctx context.Context, bucket storage.BucketRecord) (storage.BucketLocation, error)
}
