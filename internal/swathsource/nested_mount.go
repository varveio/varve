// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
)

// gapInventory is an inventory that also says which places its reads
// could not read bear on a key (view.Inventory.Gaps).
type gapInventory interface {
	Inventory
	Gaps(key []byte, subtree bool) (view.Gaps, error)
}

// mountsKept is an inventory as Varve reads it: a directory on another
// device than the root's that a partial refresh met and did not enter is
// the top of a nested mount, as an initial listing's row of it is, not a
// place the refresh could not read. Swath records such a directory among
// a refreshed range's places (reader.UnreadOtherDevice) and its Walk and
// Gaps hand it on with a reason of class listing.ErrOtherDevice; through
// mountsKept they do not, while the mount is held (HeldMounts). The
// directory's own row, with its device, is what tells a reader the walk
// stops there, and nothing under it is reached, as for an initial listing.
// A place whose own row a later read restated is a gap like any other.
//
// A place the listing records (reader.Coverage.Unread) that later reads
// read again whole, but for the listing's own output folder, which they
// leave out by design, is no place either (ReadAgain): its keys outside
// that folder are proven, and the folder is no unread place.
type mountsKept struct {
	gapInventory
	mounts []string
	reread []string
}

// OwnOutputFolders are the folders a listing records leaving out as its
// own output (reader.Coverage.OwnOutputExclusions), keys ending in "/".
// They stay listed after a reader drops a verified one from the
// exclusions it judges coverage by.
func OwnOutputFolders(metadata reader.Metadata) []string {
	if metadata.Coverage == nil {
		return nil
	}
	var folders []string
	for _, folder := range metadata.Coverage.OwnOutputExclusions {
		if len(folder) > 1 && folder[len(folder)-1] == '/' {
			folders = append(folders, folder)
		}
	}
	return folders
}

// ReadAgain reports whether the refreshed ranges of metadata, with every
// key under the listing's own output folders (OwnOutputFolders) and each
// folder's name without its "/", which a refresh around them leaves out by
// design and never restates, together hold key and every key below it:
// for a folder's key ("a/b/") the keys that begin with it, and for a key
// without "/" ("a/b"), which a listing records for an entry it could not
// tell the kind of, that key and, as it may be a folder, every key that
// begins with "a/b/" too. A refresh below such an entry restates its key
// alone, which proves nothing beside the folder it read.
func ReadAgain(metadata reader.Metadata, key []byte) bool {
	ranges := slices.Clone(metadata.RefreshedRanges)
	for _, folder := range OwnOutputFolders(metadata) {
		name := folder[:len(folder)-1]
		ranges = append(ranges,
			reader.RefreshedRange{StartKey: []byte(name), EndKey: append([]byte(name), 0)},
			reader.RefreshedRange{StartKey: []byte(folder), EndKey: append([]byte(name), '/'+1)})
	}
	slices.SortFunc(ranges, func(left, right reader.RefreshedRange) int { return bytes.Compare(left.StartKey, right.StartKey) })

	if bytes.HasSuffix(key, []byte("/")) {
		return coversKeys(ranges, key, append(bytes.Clone(key[:len(key)-1]), '/'+1))
	}
	return coversKeys(ranges, key, append(bytes.Clone(key), 0)) &&
		coversKeys(ranges, append(bytes.Clone(key), '/'), append(bytes.Clone(key), '/'+1))
}

// coversKeys reports whether ranges, sorted by their start, together hold
// every key from start up to end.
func coversKeys(ranges []reader.RefreshedRange, start, end []byte) bool {
	at := start
	for _, refreshed := range ranges {
		if bytes.Compare(refreshed.StartKey, at) > 0 {
			break
		}
		if refreshed.EndKey == nil {
			return true
		}
		if bytes.Compare(refreshed.EndKey, at) > 0 {
			at = refreshed.EndKey
		}
		if bytes.Compare(at, end) >= 0 {
			return true
		}
	}
	return false
}

// rereadPlaces are the keys of the places the listing of metadata records
// that later reads read again whole (ReadAgain) and that no refreshed range
// records itself.
func rereadPlaces(metadata reader.Metadata) []string {
	if metadata.Coverage == nil || len(metadata.RefreshedRanges) == 0 {
		return nil
	}
	var reread []string
	for _, place := range metadata.Coverage.Unread {
		recorded := slices.ContainsFunc(metadata.RefreshedRanges, func(refreshed reader.RefreshedRange) bool {
			return slices.ContainsFunc(refreshed.Unread, func(again reader.Unread) bool { return bytes.Equal(again.Key, place.Key) })
		})
		if !recorded && ReadAgain(metadata, place.Key) {
			reread = append(reread, string(place.Key))
		}
	}
	return reread
}

// HeldMounts are the keys of the nested mounts metadata's refreshed ranges
// record (reader.UnreadOtherDevice) whose own row the range that records
// one still holds: the read that found the directory on another device
// wrote that row. A later read that restated the row, as a refresh of a
// folder under it restates each directory above that folder, may have
// found an ordinary directory there, which the range's keys under it,
// which no read restated, then leave out: such a place is no mount.
//
// The nested mounts the listing itself records (reader.Coverage.Unread)
// are held too while no refreshed range reads the mount's key or a key
// under it: a refresh at or under it restated its row, and then it is a
// gap like any other place.
func HeldMounts(metadata reader.Metadata) []string {
	var held []string
	for _, refreshed := range metadata.RefreshedRanges {
		for _, place := range refreshed.Unread {
			if place.Reason == reader.UnreadOtherDevice && inRange(refreshed, place.Key) {
				held = append(held, string(place.Key))
			}
		}
	}
	if coverage := metadata.Coverage; coverage != nil {
		for _, place := range coverage.Unread {
			if place.Reason == reader.UnreadOtherDevice && !slices.ContainsFunc(metadata.RefreshedRanges, func(refreshed reader.RefreshedRange) bool { return touchesSubtree(refreshed, place.Key) }) {
				held = append(held, string(place.Key))
			}
		}
	}
	slices.Sort(held)
	return slices.Compact(held)
}

// touchesSubtree reports whether refreshed holds key or a key that begins
// with it.
func touchesSubtree(refreshed reader.RefreshedRange, key []byte) bool {
	if inRange(refreshed, key) {
		return true
	}
	return bytes.Compare(key, refreshed.StartKey) <= 0 && bytes.HasPrefix(refreshed.StartKey, key)
}

// HoldsMount reports whether key is at or under one of mounts (HeldMounts).
func HoldsMount(mounts []string, key []byte) bool {
	return slices.ContainsFunc(mounts, func(mount string) bool { return bytes.HasPrefix(key, []byte(mount)) })
}

// inRange reports whether refreshed holds key.
func inRange(refreshed reader.RefreshedRange, key []byte) bool {
	return bytes.Compare(refreshed.StartKey, key) <= 0 && (refreshed.EndKey == nil || bytes.Compare(key, refreshed.EndKey) < 0)
}

// Walk is the inventory's Walk without the nested mounts' places, nor the
// places read again (mountsKept): a batch
// that held nothing else is not handed on, the summary does not count
// them, and a walk whose only unread places were nested mounts is
// complete when its source has no unlocated gap, as WalkSummary.Complete
// says. A range whose places were too many to record leaves the walk's
// evidence with no count, so the walk stays incomplete, whatever their
// reasons. It calls emit from as many goroutines at once as the
// inventory's walk does (listing.WalkRequest.ConcurrentEmit).
func (inventory mountsKept) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	var mounts atomic.Int64
	summary, err := inventory.gapInventory.Walk(ctx, request, func(batch listing.WalkBatch) error {
		unread := inventory.unreadOnly(batch.Unread)
		if len(unread) == len(batch.Unread) {
			return emit(batch)
		}
		mounts.Add(int64(len(batch.Unread) - len(unread)))
		if len(batch.Entries) == 0 && len(unread) == 0 {
			return nil
		}
		batch.Unread = unread
		return emit(batch)
	})
	dropped := mounts.Load()
	if dropped == 0 {
		return summary, err
	}

	summary.Unread = max(summary.Unread-dropped, 0)
	unlocated := summary.Evidence.Unlocated
	summary.Complete = err == nil && summary.Unread == 0 && unlocated != nil && *unlocated == 0
	return summary, err
}

// Gaps is the inventory's Gaps without the nested mounts' places, nor the
// places read again (mountsKept).
func (inventory mountsKept) Gaps(key []byte, subtree bool) (view.Gaps, error) {
	gaps, err := inventory.gapInventory.Gaps(key, subtree)
	gaps.Unread = inventory.unreadOnly(gaps.Unread)
	return gaps, err
}

// unreadOnly is places without the held nested mounts among them, in
// their order; places itself when there are none. A place under a mount,
// as a walk of a prefix there hands on, is the mount's.
func (inventory mountsKept) unreadOnly(places []listing.Unread) []listing.Unread {
	mount := func(place listing.Unread) bool {
		return errors.Is(place.Reason, listing.ErrOtherDevice) && HoldsMount(inventory.mounts, place.Key) ||
			slices.Contains(inventory.reread, string(place.Key))
	}
	if !slices.ContainsFunc(places, mount) {
		return places
	}
	return slices.DeleteFunc(slices.Clone(places), mount)
}
