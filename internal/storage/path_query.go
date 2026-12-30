// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/usage"
)

// OwnContentsTag is the tag Varve writes on the db and inventories folders
// of its home. A request may not set it, so the folder that holds a row
// carrying it is Varve's home, and every row at or under that folder is
// one of Varve's own paths.
const OwnContentsTag = contentsTag

// CheckReadKey refuses a key a request reads or filters by when it is
// outside the key grammar, as pathcond.CheckReadKey does.
func CheckReadKey(key string) error {
	return pathcond.CheckReadKey(key)
}

// PathAndAbove is path and every path above it in its storage, nearest
// first and the root last, by the above rule of the storage's kind.
func PathAndAbove(id extid.StorageID, path string) []string {
	return ancestorPathList(id.Owner(), path)
}

// SummaryMeasure is a count of files and their two sizes, each a sum of
// what is known beside the count of what it leaves out: UnsizedFiles the
// files of no known length, UnmeasuredEntries the entries of no known space
// on disk. AllocatedBytes is nil where the storage has no space on disk, or
// where none of the entries counted has a known one.
type SummaryMeasure struct {
	Files             int64
	SizeBytes         int64
	AllocatedBytes    *int64
	UnsizedFiles      int64
	UnmeasuredEntries int64
}

// KnownSize is SizeBytes, nil where files were counted and the length of
// none of them is known.
func (measure SummaryMeasure) KnownSize() *int64 {
	if measure.UnsizedFiles > 0 && measure.UnsizedFiles == measure.Files {
		return nil
	}
	return &measure.SizeBytes
}

// GroupInventory is a Bucket's inventory in use, as grouping reads it from
// the record in the query's snapshot: its handle, the Bucket's pricing
// settings, and the stored own totals of every matching path, by path
// (inventory analyze, AnalyzeInventory), nil when they are not counted for the
// inventory in use and the paths registered now. Pricing is the rate card
// they are priced by. Own are those of the members of every group, the
// summary's and each unfiltered key's, and of the paths inside them: a
// path's own totals are the same in every group that counts it.
//
// A Filesystem's inventory in use has no stored totals: grouping reads
// it, which partitions it among Paths, the paths registered in the query's
// snapshot, every possible owner of a file, and gives Own the figures of
// Matches, the members and the paths inside them, through Binding.
//
// Holders are, of a Bucket whose figures are counted, the matching paths
// that have no own totals, each with the nearest registered path above
// it that has them (GroupOwn.Holder).
type GroupInventory struct {
	Handle  InventoryHandleRecord
	Binding RefreshBinding
	Paths   []string
	Matches []string
	Bucket  *BucketRecord
	Pricing *objprice.Prices
	Own     map[string]*GroupOwn
	Holders map[string]string
}

// GroupOwn is one registered path's stored own totals: the objects it is
// the nearest registered path of. Truncated says the listing they were
// counted from left something out, Observed is the end of that listing,
// Classes their split by storage class with the minimum each was counted
// at, and Listed says the listing has an object or file at or below the
// path.
// Uncounted is a path of a Bucket whose stored totals are not counted
// for the inventory in use and the paths registered now, or whose
// registration could not count its own, which adds nothing. Holder is,
// for the second, the nearest registered path above it that has own
// totals, whose own files hold its files; nil for the first.
type GroupOwn struct {
	SummaryMeasure
	Modified  *time.Time
	Truncated bool
	Observed  *time.Time
	// FromReport is a figure read from a store's own report.
	FromReport bool
	Classes    []usage.OwnClass
	Listed     bool
	Uncounted  bool
	Holder     *string
	// OutsideScope keeps the listing time for the partition exceptions
	// while recording that the listing of a Filesystem contributes no
	// figure for this path.
	OutsideScope bool
	// KnownAllocatedBytes is the space on disk of the entries that have
	// it, kept when AllocatedBytes is nil because one entry lacks it. A
	// group ranks the path by it.
	KnownAllocatedBytes int64
}

// GroupMember is one matching registered path as grouping reads it, with
// its effective value of each group key, nil for none, in the order of the
// query's keys.
type GroupMember struct {
	StorageID    extid.StorageID
	Path         string
	RegisteredAt time.Time
	Observation  *ObservationRecord
	Own          *GroupOwn
	Values       []*string
	// Attributes are its values of the query's attribute keys, in their
	// order: a float64, string or bool, nil for a key it does not carry.
	Attributes []any
	// Remote is a path of a remote or imported Filesystem, whose size is its
	// length: its listings record no space on disk.
	Remote bool

	// InventoryID is the inventory Own was read from, nil when it was read
	// from none.
	InventoryID *extid.Payload
	// Unlisted is a path the list does not show: it adds its figures as
	// any member does, and is counted as no path, in no count of paths.
	Unlisted bool
	// Inside is a registered path the filter does not match, inside one
	// it does, on the partition basis: it adds its own totals, which it
	// has from the inventory in use, under its own values of the keys, and
	// is Unlisted, with no attributes and nothing to add otherwise.
	// InsideOf are the sets it is inside, by key, "" the summary's: in the
	// group of any other it adds nothing.
	Inside   bool
	InsideOf []string
	// Deferred is an automatic registration the list shows whose objects
	// count where the manual registration above it counts them: it counts
	// as a path and adds nothing, and is inside a match, as a member of
	// its own, when that registration's objects count in one.
	Deferred bool
	// Automatic is an automatic registration: the count that made it read
	// what the inventory holds there, so that the inventory is never
	// silent on it. AsFolder is one a query that leaves them out takes as a
	// folder that is not registered: it adds the own totals it has, where
	// they count, and counts in no count of paths.
	Automatic bool
	AsFolder  bool
}
