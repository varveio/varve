// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// listingUnread is what one version of a listing records of the entries
// its reads could not read: the count its listing gave
// (coverage.unreadable), which every later version keeps, and the places
// each partial refreshed range records (reader.RefreshedRange.Partial),
// which a refresh of a folder that is not registered writes
// (refresh.Request.AllowUnread), but for nested mounts (unreadIn).
type listingUnread struct {
	// count is how many entries the version could not read: the
	// listing's count, or the ranges' count, each place a range records
	// counted once, and for a range that records its places by their
	// count alone that count, or 1 when it is 0 (nested mounts alone) or
	// a later refresh clipped the range and it is no longer known. When
	// the listing counted entries and a range records places, nested
	// mounts included, the range's read may have found some the listing
	// counted: count is then the larger of the two, which is not exact and
	// may be more than the entries still missing.
	count int64

	// counted is whether count is exact: not when a range records its
	// places by their count alone, known or not, nor when the listing
	// counted entries and a range records places (recordsPlaces), nested
	// mounts included, whose read may have found entries the listing
	// counted.
	counted bool

	// located is whether the version records where every entry counted
	// lies: the listing counted none, and no range records its places by
	// their count alone. Two versions that differ in it hold different
	// gaps (gapsOf).
	located bool

	// places are the paths of the places the ranges record, each once, in
	// byte order: a directory's key without its "/", or an entry's.
	places []string

	// partial is whether a refreshed range of the version is partial.
	partial bool
}

// versionUnread is what metadata, a version of a listing, records of the
// entries its reads could not read (listingUnread). A version with no
// partial range counts its listing's entries alone, as every version did
// before partial ranges.
func versionUnread(metadata reader.Metadata) listingUnread {
	unread := listingUnread{counted: true, located: true}
	var listing int64
	if metadata.Coverage != nil && metadata.Coverage.Unreadable != nil && *metadata.Coverage.Unreadable > 0 {
		listing = *metadata.Coverage.Unreadable
		unread.located = metadata.Coverage.Located()
	}
	mounts := swathsource.HeldMounts(metadata)
	// Swath splits one read's range around the listing's own output
	// folder, and each piece then records that read's whole count past
	// its bound: a read's count is counted once.
	type window struct{ started, finished int64 }
	countedReads := map[window]bool{}
	if metadata.Coverage != nil && metadata.Coverage.Located() && len(metadata.RefreshedRanges) > 0 {
		// A listing that records where each entry it could not read lies
		// (reader.Coverage.Located) is counted by its places that the
		// refreshed ranges did not read again, former nested mounts
		// included: the count stays exact.
		unread.places = listedPlaces(metadata, mounts)
		listing = 0
	}

	for _, refreshed := range metadata.RefreshedRanges {
		if !unreadIn(refreshed, mounts) {
			continue
		}
		unread.partial = true
		if refreshed.UnreadTruncated {
			// A range that records its places by their count alone does
			// not say where they are: no figure read from it may say they
			// are its only shortfall, so the count is no exact one.
			unread.located, unread.counted = false, false
			read := window{refreshed.ListingStartedAt.UnixNano(), refreshed.ListingFinishedAt.UnixNano()}
			if countedReads[read] {
				continue
			}
			countedReads[read] = true
			if refreshed.Unreadable != nil && *refreshed.Unreadable > 0 {
				unread.count += *refreshed.Unreadable
			} else {
				unread.count++
			}
		}
		for _, place := range refreshed.Unread {
			if !heldMount(place, mounts) {
				unread.places = append(unread.places, strings.TrimSuffix(string(place.Key), "/"))
			}
		}
	}

	// A range a later refresh split keeps a place in each piece the place
	// still leaves keys out of: it is one place.
	slices.Sort(unread.places)
	unread.places = slices.Compact(unread.places)
	unread.count += int64(len(unread.places))

	// The listing does not say where its unread entries are, so a range
	// that records places may hold the same ones, or its read may have
	// found some of them: neither the sum nor the larger count is exact,
	// and the larger is given.
	if listing > 0 && (unread.partial || recordsPlaces(metadata)) {
		unread.count, unread.counted = max(unread.count, listing), false
	} else {
		unread.count += listing
	}
	return unread
}

// listedPlaces are the paths of the places a listing records it could not
// read (reader.Coverage.Unread), but for nested mounts still held
// (heldMount), that the refreshed ranges of metadata did not read again:
// a place is read again only when the ranges hold every key it covers, a
// folder's own and those below it. A range that restates a folder's row
// alone, for a refresh below it, leaves the place.
func listedPlaces(metadata reader.Metadata, mounts []string) []string {
	var places []string
	for _, place := range metadata.Coverage.Unread {
		if heldMount(place, mounts) || swathsource.ReadAgain(metadata, place.Key) {
			continue
		}
		places = append(places, strings.TrimSuffix(string(place.Key), "/"))
	}
	return places
}

// unreadIn reports whether refreshed, a refreshed range, may lack
// entries: it records a place other than a nested mount still held
// (swathsource.HeldMounts), which a partial refresh records among its
// places too and is no shortfall, or places too many to record, whatever
// their count. Such a range records no key of a place, so nothing proves
// that a nested mount it counted still stands where a later read clipped
// it: even a count of 0 unreadable places is a gap.
func unreadIn(refreshed reader.RefreshedRange, mounts []string) bool {
	if refreshed.UnreadTruncated {
		return true
	}
	return slices.ContainsFunc(refreshed.Unread, func(place reader.Unread) bool { return !heldMount(place, mounts) })
}

// heldMount reports whether place is a nested mount still held
// (swathsource.HeldMounts): a place of another reason, or a former mount
// whose row a later read restated, is a gap.
func heldMount(place reader.Unread, mounts []string) bool {
	return place.Reason == reader.UnreadOtherDevice && swathsource.HoldsMount(mounts, place.Key)
}

// unreadEntries is how many entries an admitted listing's version could
// not read (listingUnread.count): they, and anything under them, are
// missing from it. Only a Filesystem listing has any. A reader that does
// not ask where they are truncates every path it reads from the version
// for them, as for a listing that records their count alone.
func unreadEntries(metadata reader.Metadata) int64 {
	return versionUnread(metadata).count
}

// versionCoverage is the coverage of metadata, a version of a listing, as
// a listing's coverage is judged (listingCoverage): the listing's own,
// with the count of unread entries of the whole version
// (unreadEntries), not complete while any is counted. A version with no
// partial range that counts what its listing counted has the listing's
// coverage as it is; one whose refreshed ranges read again places a
// located listing recorded counts what is left.
func versionCoverage(metadata reader.Metadata) *reader.Coverage {
	unread := versionUnread(metadata)
	listed := metadata.Coverage
	if listed == nil || !unread.partial && (listed.Unreadable == nil && unread.count == 0 || listed.Unreadable != nil && *listed.Unreadable == unread.count) {
		return listed
	}
	coverage := *listed
	complete := unread.count == 0
	coverage.Unreadable, coverage.Complete = &unread.count, &complete
	return &coverage
}

// withUnread is listed, a refresh's reading of metadata, a version of a
// Filesystem's listing, with the entries that version could not read
// (listingUnread): their count, and, for a version holding a range that
// records where its read's unread entries lie (reader.RefreshedRange.
// Partial), gaps to say which paths they bear on, range by range
// (localfs.Inventory.Gaps). Such a range may record nothing but nested
// mounts, which are no gap: the version still says where its unread
// entries lie, so a path a later read holds keeps the coverage its own
// entries give it (InventoryResult.md, coverage). gaps is nil for a
// listing read through a scope, which reads keys other than the places':
// then, as for a version with no such range, every path it measures is
// truncated for them. A version with no such range whose listing records
// the place of each entry it could not read (reader.Coverage.Located) has
// gaps only when unreadOnly, the inventory's unread entries being its only
// shortfall, as a page or a usage report read from it does
// (folderUnread), and so does one holding such a range: otherwise a
// path's figure could say full where the inventory's other shortfall
// may lie.
func withUnread(listed localfs.Inventory, metadata reader.Metadata, gaps localfs.GapReader, unreadOnly bool) localfs.Inventory {
	unread := versionUnread(metadata)
	listed.Unreadable = unread.count
	located := metadata.Coverage.Located()
	if gaps != nil && (recordsPlaces(metadata) || located) && (unreadOnly || !located) {
		listed.Gaps = gaps
	}
	return listed
}

// recordsPlaces reports whether metadata, a version of a listing, holds a
// refreshed range that records places its read could not read or did not
// enter, nested mounts included (reader.RefreshedRange.Partial). Only then
// does a reader of the version ask where its unread entries lie
// (withUnread), so two versions that differ in it read the same rows
// differently (gapsOf).
func recordsPlaces(metadata reader.Metadata) bool {
	return slices.ContainsFunc(metadata.RefreshedRanges, func(refreshed reader.RefreshedRange) bool { return refreshed.Partial() })
}

// folderUnread is how many of the entries metadata, a version of a whole
// Filesystem's listing read through inventory, could not read bear on the
// folder at key, a directory's key ("a/b/", or "" for the root): the
// places at, under or above it (view.Gaps), held nested mounts left out.
// It is nil unless the listing records the place of each entry it could
// not read (reader.Coverage.Located) and every place bearing on the
// folder is recorded: then any of the version's unread entries may lie
// there, as for a listing that records them by their count alone. It is
// nil too for a folder at or under a key the listing left out by design
// (view.Gaps.Excluded), where the listing proves nothing.
func folderUnread(inventory swathsource.Lister, metadata reader.Metadata, key []byte) *int64 {
	gaps := inventoryGaps(inventory)
	if gaps == nil || !metadata.Coverage.Located() || len(scopeKey(metadata)) > 0 {
		return nil
	}
	found, err := gaps.Gaps(key, true)
	if err != nil || found.Unlocated || found.UnlocatedOtherDevice {
		return nil
	}
	// The listing proves nothing at or under a key it left out by design,
	// its own output folder among them: a folder there is not full, whatever
	// its count. A folder that holds one is, as the listing's own totals
	// leave it out.
	if slices.ContainsFunc(found.Excluded, func(excluded []byte) bool { return bytes.HasPrefix(key, excluded) }) {
		return nil
	}
	count := int64(len(found.Unread))
	return &count
}

// markPlaces gives each of items, the rows of the folder at key, that is
// itself a place inventory records it could not read (view.Gaps) the
// issue of its class, when it has none: the listing could not read below
// it. A row that holds such a place deeper down keeps no issue; the page
// counts the place (folderUnread).
func markPlaces(inventory swathsource.Lister, key []byte, items []storage.FilesystemEntry) {
	gaps := inventoryGaps(inventory)
	if gaps == nil {
		return
	}
	found, err := gaps.Gaps(key, true)
	if err != nil {
		return
	}
	for index := range items {
		item := &items[index]
		if item.Issue != nil {
			continue
		}
		for _, place := range found.Unread {
			if bytes.Equal(place.Key, item.Key) {
				item.Issue = new(unreadIssue(place.Reason))
				break
			}
		}
	}
}

// unreadIssue is the issue of a place a listing could not read, by the
// class of its reason: a refused access is permission_denied, and any
// other is io_error.
func unreadIssue(reason error) storage.EntryIssue {
	if errors.Is(reason, listing.ErrAuth) {
		return storage.EntryIssuePermissionDenied
	}
	return storage.EntryIssueIOError
}

// inventoryGaps is inventory's gap reader (localfs.GapReader), or nil
// when it has none, as a substitute inventory may not.
func inventoryGaps(inventory swathsource.Lister) localfs.GapReader {
	gaps, _ := inventory.(localfs.GapReader)
	return gaps
}

// scopedGaps is inventory's gap reader (inventoryGaps), or nil when it is
// read through a scope.
func scopedGaps(inventory swathsource.Lister, scoped bool) localfs.GapReader {
	if scoped {
		return nil
	}
	return inventoryGaps(inventory)
}
