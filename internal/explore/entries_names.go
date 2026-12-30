// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// bucketNamePage is one page of a Bucket level from the inventory handle,
// in ascending name order, read alone: the inventory's page of the level,
// which steps over each child prefix with one seek, continued by the
// reader's own cursor, and no other row of the level. Entries in byte
// order of their keys are in name order, so the pages are the level's in
// the order a whole-level sort by name gives. The total is known only on
// a first page: one that ends the level, or that counted the names of a
// level of a few entries past it (BucketChildrenResult.Total).
//
// A child prefix's totals come from the record when it holds them for the
// inventory version the page reads (knownPrefixes), and nothing under the
// prefix is read, unless the record holds no estimate of a prefix that a
// sum would give one (knownPrefix.wantsSum): the inventory then sums it
// where that is cheap, and it keeps the record's totals where it is not.
// Otherwise the inventory sums them only where that is cheap
// (BucketChildrenRequest.BoundedSums), and the rest are NotSized, with no
// totals: never a partial or estimated figure. unread counts the
// entries the inventory's listing may lack, where it knows how many, and
// incomplete says it may lack entries it does not count.
func (s *Service) bucketNamePage(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, path string, handle storage.InventoryHandleRecord, request EntriesRequest, position entryContinuation, cost *storageCost) (_ []Entry, _ *string, _ *int64, unread int64, incomplete bool, _ error) {
	if s.bucketSource == nil {
		return nil, nil, nil, 0, false, apierr.New(apierr.CodeUnavailable, "no reader of a Bucket is available", nil)
	}
	if position.after != nil && position.token == "" {
		return nil, nil, nil, 0, false, invalidEntryCursor()
	}
	var token *string
	if position.token != "" {
		token = &position.token
	}
	known := recordedPrefixes{}
	listed, err := s.bucketSource.ListBucketChildren(ctx, bucket, BucketChildrenRequest{ID: id, Scope: path, Limit: request.Limit, Cursor: token, Handle: &handle, RawKeys: true, Classes: cost.split(), BoundedSums: true, Stored: known.reader(s, id, path, handle, cost, func(prefix knownPrefix) bool { return !prefix.wantsSum(cost) })})
	if err != nil {
		return nil, nil, nil, 0, false, err
	}
	if listed.Source != storage.EntrySourceInventory {
		return nil, nil, nil, 0, false, apierr.New(apierr.CodeInternal, "the Bucket reader served another source than the one chosen", nil)
	}

	items, err := bucketEntries(id, path, listed.Items, cost)
	if err != nil {
		return nil, nil, nil, 0, false, err
	}
	if _, err := s.joinRegistrations(ctx, id, items, request.IncludeAutomatic); err != nil {
		return nil, nil, nil, 0, false, err
	}
	known.fill(items)

	if listed.NextCursor == nil {
		if position.after != nil {
			return items, nil, nil, listed.UnreadEntries, listed.Incomplete, nil
		}
		total := int64(len(items))
		return items, nil, &total, listed.UnreadEntries, listed.Incomplete, nil
	}
	after := entrySortKey{}
	if position.after != nil {
		after.Name = position.after.Name
	}
	if len(items) > 0 {
		after.Name = items[len(items)-1].Name
	}
	next, err := encodeEntryCursor(after, *listed.NextCursor, position, request, id, path, storage.EntrySourceInventory, &handle)
	if err != nil {
		return nil, nil, nil, 0, false, err
	}
	var total *int64
	if position.after == nil {
		total = listed.Total
	}
	return items, &next, total, listed.UnreadEntries, listed.Incomplete, nil
}

// recordedPrefixes are the totals the record holds of the child prefixes of
// one level that is read (knownPrefixes), by path. One read of the record
// gives both the prefixes the reader leaves unsummed and the totals they are
// shown with, so a registration that changes during the read cannot leave a
// prefix with neither.
type recordedPrefixes map[string]knownPrefix

// reader reads into known, and is the BucketChildrenRequest.Stored of a
// read of level: it reports the prefixes whose totals are whole, and leaves
// the others to the inventory.
func (known recordedPrefixes) reader(s *Service, id extid.StorageID, level string, handle storage.InventoryHandleRecord, cost *storageCost, whole func(knownPrefix) bool) func(context.Context, []string) (map[string]int64, error) {
	return func(ctx context.Context, paths []string) (map[string]int64, error) {
		prefixes, err := s.knownPrefixes(ctx, id, level, handle, paths, cost)
		files := make(map[string]int64, len(prefixes))
		for path, prefix := range prefixes {
			known[path] = prefix
			if whole(prefix) {
				files[path] = prefix.subtree.Files
			}
		}
		return files, err
	}
}

// fill sets the known totals on each folder of items that has none.
func (known recordedPrefixes) fill(items []Entry) {
	for index := range items {
		item := &items[index]
		folder := item.Kind == EntryKindPrefix || item.Kind == EntryKindObjectAndPrefix
		if prefix, ok := known[string(item.Key)]; folder && item.Subtree == nil && ok {
			item.Subtree, item.NotSized = &prefix.subtree, false
			item.Cost, item.ObjectsAtMinimum = prefix.cost, prefix.atMinimum
		}
	}
}

// knownPrefix is a child prefix's totals as the record holds them, with
// their estimate where the record splits them by storage class at the
// page's class minimums.
type knownPrefix struct {
	subtree   EntrySubtree
	cost      *objprice.Estimate
	atMinimum int64
}

// wantsSum reports whether the inventory is to sum the prefix where that
// is cheap, for the estimate the record does not hold of it: the Bucket
// has a price line, and every object of the prefix has a length, as a sum
// needs to give one. Where the sum is not made, the record's totals stand.
func (prefix knownPrefix) wantsSum(cost *storageCost) bool {
	return cost != nil && prefix.cost == nil && prefix.subtree.UnsizedFiles == 0
}

// orderable reports whether the totals give the prefix a time, and a length
// unless an object of it has none: a sum gives no more.
func (prefix knownPrefix) orderable() bool {
	return prefix.subtree.ModifiedAt != nil && (prefix.subtree.SizeBytes != nil || prefix.subtree.UnsizedFiles > 0)
}

// knownPrefixes are the totals the record holds, in one read of it, for
// those of paths, the child prefixes of level on one page, that it holds
// totals of for the inventory version handle names. A registered prefix
// has its own stored totals (storedTotals). Any other prefix has the
// figures its level's stored profile gives it among the folders it names
// (usage.StoredChildren), when the level is the root or a registered path
// whose figures are counted for that version and the paths registered now
// (LevelFigures): each named folder is whole, and a prefix the profile
// does not name, as in a list capped at its limit, or one holding only
// the object at its own key, is left to the inventory. A prefix's
// estimate is the profile's when its own classes were counted at the
// page's class minimums and every object of it has a length, as a sum
// gives one; a registered prefix's own totals have none, and take that of
// its level's profile where it names the prefix.
func (s *Service) knownPrefixes(ctx context.Context, id extid.StorageID, level string, handle storage.InventoryHandleRecord, paths []string, cost *storageCost) (map[string]knownPrefix, error) {
	valid := make([]string, 0, len(paths))
	for _, path := range paths {
		if utf8.ValidString(path) && storagepath.Valid(id, path) {
			valid = append(valid, path)
		}
	}

	figures, err := s.store.LevelFigures(ctx, id, level, valid)
	if err != nil {
		return nil, storage.MapStorageNotFound(id, err)
	}

	known := make(map[string]knownPrefix)
	for index := range figures.Registrations {
		if stats := storedTotals(&figures.Registrations[index], handle); stats != nil {
			known[figures.Registrations[index].Path] = knownPrefix{subtree: EntrySubtree{Files: stats.Count, SizeBytes: stats.SizeBytes, ModifiedAt: listingTime(stats.ModifiedAt), LeftOut: stats.LeftOut}}
		}
	}
	if figures.Profile == nil || !handleSameVersion(handle, &figures.Version.InventoryID, figures.Version.ManifestSHA256) {
		return known, nil
	}

	var minimums map[string]int64
	if cost != nil {
		minimums = cost.prices.ClassMinimums()
	}
	asked := make(map[string]bool, len(paths))
	for _, path := range paths {
		asked[path] = true
	}
	for _, named := range figures.Profile.Children.Top {
		path := level + named.Key()
		registered, isRegistered := known[path]
		if !asked[path] || isRegistered && registered.cost != nil {
			continue
		}
		// Each child is priced on its own: classes counted at other
		// minimums than the page's give that child no estimate, and its
		// counts stand.
		children, err := usage.StoredChildren(usage.Profile{Children: usage.ProfileChildren{Top: []usage.ProfileChild{named}}}, minimums)
		priced := cost != nil && err == nil
		if err != nil {
			named.Classes = nil
			if children, err = usage.StoredChildren(usage.Profile{Children: usage.ProfileChildren{Top: []usage.ProfileChild{named}}}, nil); err != nil {
				return nil, err
			}
		}
		child := children[0]
		prefix := knownPrefix{subtree: EntrySubtree{Files: child.Objects, ModifiedAt: listingTime(child.Newest), LeftOut: storage.LeftOut{UnsizedFiles: child.Unsized}}}
		if child.SizeKnown() {
			prefix.subtree.SizeBytes = &child.Bytes
		}
		// As a sum of the prefix gives no estimate where an object has no
		// length (prefixClasses), nor does its stored total.
		if priced && child.Unsized == 0 {
			if estimate, atMinimum := cost.sumClasses(child.Classes); !estimate.Overflow {
				prefix.cost, prefix.atMinimum = &estimate, atMinimum
			}
		}
		if isRegistered {
			// A registered prefix keeps its own totals, of the same
			// version, and takes the estimate its level's profile gives.
			registered.cost, registered.atMinimum = prefix.cost, prefix.atMinimum
			prefix = registered
		}
		known[path] = prefix
	}
	return known, nil
}

// storedTotals are the totals stored on a registered path's row when they
// are of the inventory version handle names: read from it, or written into
// it by a refresh (ObservationRecord.FromVersion). They are then what the
// inventory sums at that path. Nil otherwise.
func storedTotals(registration *storage.PathRecord, handle storage.InventoryHandleRecord) *storage.StatsRecord {
	if registration == nil || registration.Observation == nil || registration.Observation.Stats == nil || handle.InventoryID == nil {
		return nil
	}
	version, ok := registration.Observation.FromVersion()
	if !ok || version != (storage.InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}) {
		return nil
	}

	return registration.Observation.Stats
}
