// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"math"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// Each of these is a guard that failed: why a saved figure is not settled
// from the rows a refresh replaced, and is measured again from the new
// version instead.
var (
	// errSavedElsewhere: the saved figure is not a directory's figure of the
	// version being replaced, or does not count every row that version
	// holds under it (countsEveryRow).
	errSavedElsewhere = errors.New("the saved figure is not a whole one from the version replaced")

	// errRowsIncomplete: a row replaced or replacing lacks its length, time
	// or space on disk, or cannot be told from another name of its file.
	errRowsIncomplete = errors.New("a replaced row lacks a figure or its identity")

	// errRowsLinked: a row replaced or replacing, other than a directory's,
	// has more than one link.
	errRowsLinked = errors.New("a replaced row is one of several names of its file")

	// errRowsOffDevice: a row replaced or replacing is not on the listing
	// root's device: a nested mount, or a device that changed.
	errRowsOffDevice = errors.New("a replaced row is not on the listing root's device")

	// errFigureInconsistent: the saved figure is smaller than what the
	// replaced rows add to it, or the sum overflows.
	errFigureInconsistent = errors.New("the saved figure does not hold the replaced rows")

	// errNothingMeasured: a space on disk that leaves entries out would
	// add none that has one, which the rows' sums cannot tell from a
	// directory's own blocks of zero.
	errNothingMeasured = errors.New("the settled space on disk may hold no measured entry")

	// errNewestRemoved: the replaced rows may have held the saved figure's
	// newest file, and the rows replacing them are older.
	errNewestRemoved = errors.New("the newest file may have been among the replaced rows")

	// errPrefixEmptied: a Bucket prefix's figure would hold no object
	// under it, so its kind changes.
	errPrefixEmptied = errors.New("the prefix holds no object under it after the refresh")
)

// errEntryChanged declines a version in which an entry the read found has
// another figure than the read's, or which has a row where the read found
// nothing: it changed between the read's lookup of it and the walk that
// wrote its row (versionMeasure.sameEntries).
var errEntryChanged = errors.New("an entry changed between its lookup and the walk")

// savedAtVersion is the first guard: saved is the figure of a directory
// or of a Bucket prefix that belongs to version, the version being
// replaced: a refresh of a folder or prefix wrote it into that version, or
// a read of the inventory read it there (ObservationRecord.FromVersion).
func savedAtVersion(saved *storage.ObservationRecord, version storage.InventoryVersion) bool {
	if saved == nil {
		return false
	}
	belongs, ok := saved.FromVersion()
	return ok &&
		belongs == version &&
		(saved.Kind == observation.KindDirectory || saved.Kind == observation.KindPrefix || saved.Kind == observation.KindObjectAndPrefix) &&
		saved.Stats != nil
}

// unreadGaps is what settling by a listing's rows needs to know of the
// entries the listing could not read: swath's local lister records how
// many there are and not where (unreadEntries), and a partial refreshed
// range records where (listingUnread).
type unreadGaps struct {
	// entries is how many there are in the new version. A reader of the
	// listing truncates each path it measures that they may bear on, and
	// counts them as its I/O errors (localfs.Inventory.Unreadable).
	entries int64

	// unreadOnly is whether the saved inventory totals counted every row
	// and the new version reports the same unread count, as exactly and
	// as located as the version replaced: a figure that counts them is
	// then the same in both versions.
	unreadOnly bool

	// changed is whether the new version records its unread entries
	// otherwise than the version replaced: another count, one located
	// where the other is not, or one whose reader asks where they lie
	// where the other's does not (recordsPlaces), which reads the same
	// rows with other coverage. The inventory's own coverage is then
	// judged again (versionMeasure.totals), and no figure is carried.
	changed bool
}

// gapsOf compares the listing's unread entries across versions with the
// record's unread-only count. The latter is set only when the inventory
// tally finished and the unplaced entries alone truncated coverage.
func gapsOf(replaced, next reader.Metadata, savedUnreadOnly *int64) unreadGaps {
	was, is := versionUnread(replaced), versionUnread(next)
	same := was.count == is.count && was.counted && is.counted && was.located == is.located &&
		recordsPlaces(replaced) == recordsPlaces(next)
	return unreadGaps{
		entries:    is.count,
		unreadOnly: is.count > 0 && savedUnreadOnly != nil && *savedUnreadOnly == is.count && same,
		changed:    !same,
	}
}

// carriesFigures reports whether untouched figures may be carried to the
// new version. When there are unplaced entries, the saved inventory totals
// must account for all listed rows and the unread count must stay the same.
func (gaps unreadGaps) carriesFigures() bool {
	return gaps.entries == 0 || gaps.unreadOnly
}

// countsEveryRow checks the saved figure's coverage. With unplaced entries,
// the saved observation must itself say that only those entries truncated
// it. An inventory measure that stopped at the hard-link limit omits that
// count even if it reports the same I/O errors. A saved mount count
// requires the same known root device in both listings.
func countsEveryRow(saved *storage.ObservationRecord, gaps unreadGaps, sameListedDevice bool) bool {
	if saved.NestedMountCount != 0 && !sameListedDevice {
		return false
	}
	if gaps.entries == 0 {
		return saved.Coverage == observation.CoverageFull
	}
	return gaps.unreadOnly &&
		saved.UnreadEntriesOnly != nil && *saved.UnreadEntriesOnly == gaps.entries &&
		saved.Source == storage.ObservationSourceInventory &&
		saved.Coverage == observation.CoverageTruncated &&
		saved.IOErrorCount == gaps.entries &&
		saved.PermissionDeniedCount == 0 &&
		saved.BudgetCount == 0
}

// keepsKind reports whether a figure of kind at key still is one of that
// kind holding count files or objects: a Bucket prefix other than the
// root holds an object under it, besides its own object at key for
// object_and_prefix. A directory is one, however many files it holds.
func keepsKind(kind observation.Kind, key string, count int64) bool {
	switch kind {
	case observation.KindPrefix:
		return key == "" || count > 0
	case observation.KindObjectAndPrefix:
		return count > 1
	}
	return true
}

// whole is the second guard: no row lacks its length, its time or its
// space on disk, none is left unidentified or of a kind the listing did not
// read, and the tally or fold read every row.
func (rows replacedRows) whole() bool {
	all := rows.under("")
	return all.SizeMissing == 0 && all.NewestMissing == 0 && all.AllocatedMissing == 0 && all.Unidentified == 0 && rows.unresolved == 0 && !rows.limited && !rows.incomplete
}

// singlyLinked is the third guard: no row other than a directory's has
// more than one link.
func (rows replacedRows) singlyLinked() bool {
	return rows.linked == 0
}

// onRootDevice is the fourth guard: every row is on the listing root's
// device, so the rows hold no nested mount and no device that changed.
func (rows replacedRows) onRootDevice() bool {
	return rows.offDevice == 0
}

// rowsSettle reports whether a figure may be settled from hidden, the rows
// a refresh hides, and patch, the rows that replace them, by the guards on
// the rows themselves; nil when it may, and otherwise the guard that failed.
func rowsSettle(hidden, patch replacedRows) error {
	switch {
	case !hidden.whole() || !patch.whole():
		return errRowsIncomplete
	case !hidden.singlyLinked() || !patch.singlyLinked():
		return errRowsLinked
	case !hidden.onRootDevice() || !patch.onRootDevice():
		return errRowsOffDevice
	}
	return nil
}

// settleSaved is the figure of a registered directory or prefix above a
// refreshed folder or prefix in the new version, from the figure it has
// saved: saved less what the hidden rows added to it (was) plus what the
// patch's rows add (becomes), both summed at or under its key. Each of
// the file count, the files' length, the space on disk and the count of
// symbolic links is settled on its own, and one that saved does not know
// stays unknown. The rows are whole, so what saved leaves out stays as it
// is. The newest time is settled by settleNewest.
//
// It applies only when every guard holds: saved is a figure from version
// (savedAtVersion) that counts every row there, in a listing with the
// unread entries gaps (countsEveryRow), the rows pass rowsSettle, a
// space on disk that leaves entries out keeps a file that has one
// (errNothingMeasured), and a prefix keeps its kind (keepsKind).
// Otherwise it is the guard that failed, and the caller measures the
// path again. The settled figure keeps saved's coverage and unread
// counts.
func settleSaved(saved *storage.ObservationRecord, version storage.InventoryVersion, gaps unreadGaps, hidden, patch replacedRows, key string) (storage.ObservationRecord, error) {
	if !savedAtVersion(saved, version) || !countsEveryRow(saved, gaps, sameDevice(hidden.listedRootDevice, patch.listedRootDevice)) {
		return storage.ObservationRecord{}, errSavedElsewhere
	}
	if err := rowsSettle(hidden, patch); err != nil {
		return storage.ObservationRecord{}, err
	}
	was, becomes := hidden.under(key), patch.under(key)

	count, countOK := replaceSum(saved.Stats.Count, was.Files, becomes.Files)
	leftOut := saved.Stats.LeftOut
	size, sizeOK := replaceKnown(saved.Stats.SizeBytes, was.Size, becomes.Size, count-leftOut.UnsizedFiles, leftOut.UnsizedFiles)
	allocated, allocatedOK := replaceKnown(saved.Stats.AllocatedBytes, was.Allocated, becomes.Allocated, count, leftOut.UnmeasuredEntries)
	symlinks, symlinksOK := replaceSum(saved.SymlinkCount, was.Symlinks, becomes.Symlinks)
	if !countOK || !sizeOK || !allocatedOK || !symlinksOK {
		return storage.ObservationRecord{}, errFigureInconsistent
	}
	if allocated == nil && leftOut.UnmeasuredEntries > 0 {
		return storage.ObservationRecord{}, errNothingMeasured
	}
	if !keepsKind(saved.Kind, key, count) {
		return storage.ObservationRecord{}, errPrefixEmptied
	}

	newest, err := settleNewest(saved.Stats, was, becomes)
	if err != nil {
		return storage.ObservationRecord{}, err
	}

	settled := *saved
	settled.Stats = &storage.StatsRecord{Count: count, Bytes: shownBytes(size, allocated), SizeBytes: size, AllocatedBytes: allocated, ModifiedAt: newest, LeftOut: leftOut}
	settled.SymlinkCount = symlinks
	return settled, nil
}

// shownBytes is the one size a figure shows, as the record reads it back:
// its space on disk when known, else its files' length, else 0.
func shownBytes(size, allocated *int64) int64 {
	switch {
	case allocated != nil:
		return *allocated
	case size != nil:
		return *size
	}
	return 0
}

// settleNewest is the newest file time of a directory whose saved figure
// is saved, once the rows summed as was are replaced by those summed as
// becomes. A maximum cannot be subtracted from, so the time is known only
// in these cases: the directory held no file, and the time is the new
// rows'; the new rows are at least as new as the saved time, and the time
// is theirs; the hidden rows held no file as new as the saved time, which
// then stands. Otherwise the newest file may be gone
// (errNewestRemoved), as it may when saved counts files and has no time.
func settleNewest(saved *storage.StatsRecord, was, becomes du.Totals) (*time.Time, error) {
	switch {
	case saved.Count == 0:
		return cloneTime(becomes.Newest), nil
	case saved.ModifiedAt == nil:
		return nil, errNewestRemoved
	case becomes.Newest != nil && !becomes.Newest.Before(*saved.ModifiedAt):
		return cloneTime(becomes.Newest), nil
	case was.Files == 0 || was.Newest != nil && was.Newest.Before(*saved.ModifiedAt):
		return cloneTime(saved.ModifiedAt), nil
	}
	return nil, errNewestRemoved
}

// settleTotals is an inventory's own totals in the new version from those
// of the version replaced, by the rule and the guards on the rows of
// settleSaved, each total on its own and an unknown one left unknown.
// A truncated inventory qualifies only when its record says the unread
// entries alone truncated its totals, and their count is unchanged.
func settleTotals(totals storage.InventoryTotals, truncated bool, gaps unreadGaps, hidden, patch replacedRows) (storage.InventoryTotals, error) {
	if truncated && !gaps.unreadOnly {
		return storage.InventoryTotals{}, errSavedElsewhere
	}
	if err := rowsSettle(hidden, patch); err != nil {
		return storage.InventoryTotals{}, err
	}
	was, becomes := hidden.under(""), patch.under("")

	files, filesOK := replaceKnown(totals.ObjectCount, was.Files, becomes.Files, 0, 0)
	var counted int64
	if files != nil {
		counted = *files
	}
	size, sizeOK := replaceKnown(totals.TotalBytes, was.Size, becomes.Size, counted-totals.UnsizedFiles, totals.UnsizedFiles)
	allocated, allocatedOK := replaceKnown(totals.AllocatedBytes, was.Allocated, becomes.Allocated, counted, totals.UnmeasuredEntries)
	if !filesOK || !sizeOK || !allocatedOK {
		return storage.InventoryTotals{}, errFigureInconsistent
	}
	if allocated == nil && totals.UnmeasuredEntries > 0 {
		return storage.InventoryTotals{}, errNothingMeasured
	}
	return storage.InventoryTotals{ObjectCount: files, TotalBytes: size, AllocatedBytes: allocated, LeftOut: totals.LeftOut}, nil
}

// replaceSum is total less was plus becomes, false when total does not
// hold was or the result does not fit.
func replaceSum(total, was, becomes int64) (int64, bool) {
	if was < 0 || becomes < 0 || total < was || total-was > math.MaxInt64-becomes {
		return 0, false
	}
	return total - was + becomes, true
}

// replaceKnown is replaceSum of a sum of the known values, measured of
// which have one once replaced and missing none (reconcile.Known). The
// rows are whole, so a file counted has both values. A nil total that
// leaves nothing out, as a Bucket's space on disk, stays nil; one that
// leaves something out knows 0.
func replaceKnown(total *int64, was, becomes, measured, missing int64) (*int64, bool) {
	if total == nil && missing == 0 {
		return nil, true
	}
	var known int64
	if total != nil {
		known = *total
	}
	replaced, ok := replaceSum(known, was, becomes)
	return observation.Known(replaced, measured, missing), ok
}

// cloneTime copies an optional time.
func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
