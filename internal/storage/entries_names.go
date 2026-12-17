// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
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
// A registered child prefix's totals come from the record when it holds
// them for the inventory version the page reads (knownPrefixes), and
// nothing under the prefix is read, unless a sum would give it the
// estimate its stored totals do not hold (wantsSum): the inventory then
// sums it where that is cheap, and it keeps the stored totals where it is
// not.
// Otherwise the inventory sums them only where that is cheap
// (BucketChildrenRequest.BoundedSums), and the rest are NotSized, with no
// totals: never a partial or estimated figure. unread counts the
// entries the inventory's listing may lack, where it knows how many, and
// incomplete says it may lack entries it does not count.
func (s *Service) bucketNamePage(ctx context.Context, id extid.StorageID, bucket BucketRecord, path string, handle InventoryHandleRecord, request EntriesRequest, position entryContinuation, cost *storageCost) (_ []Entry, _ *string, _ *int64, unread int64, incomplete bool, _ error) {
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
	// One read of the record gives both the prefixes the reader leaves
	// unsummed and the totals they are shown with, so a registration that
	// changes during the page cannot leave a prefix with neither.
	var known map[string]EntrySubtree
	stored := func(ctx context.Context, paths []string) (map[string]int64, error) {
		var err error
		known, err = s.knownPrefixes(ctx, id, handle, paths)
		files := make(map[string]int64, len(known))
		for path, subtree := range known {
			if !wantsSum(subtree, cost) {
				files[path] = subtree.Files
			}
		}
		return files, err
	}
	listed, err := s.bucketSource.ListBucketChildren(ctx, bucket, BucketChildrenRequest{ID: id, Scope: path, Limit: request.Limit, Cursor: token, Handle: &handle, RawKeys: true, Classes: cost.split(), BoundedSums: true, Stored: stored})
	if err != nil {
		return nil, nil, nil, 0, false, err
	}
	if listed.Source != EntrySourceInventory {
		return nil, nil, nil, 0, false, apierr.New(apierr.CodeInternal, "the Bucket reader served another source than the one chosen", nil)
	}

	items := make([]Entry, 0, len(listed.Items))
	for _, child := range listed.Items {
		entry, err := bucketEntry(id, path, child)
		if err != nil {
			return nil, nil, nil, 0, false, err
		}
		if cost != nil {
			entry.Cost, entry.ObjectsAtMinimum = cost.row(child.Classes)
		}
		items = append(items, entry)
	}
	if _, err := s.joinRegistrations(ctx, id, items); err != nil {
		return nil, nil, nil, 0, false, err
	}
	for index := range items {
		item := &items[index]
		folder := item.Kind == EntryKindPrefix || item.Kind == EntryKindObjectAndPrefix
		if subtree, ok := known[string(item.Key)]; folder && item.Subtree == nil && ok {
			item.Subtree, item.NotSized = &subtree, false
		}
	}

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
	next, err := encodeEntryCursor(after, *listed.NextCursor, position, request, id, path, EntrySourceInventory, &handle)
	if err != nil {
		return nil, nil, nil, 0, false, err
	}
	var total *int64
	if position.after == nil {
		total = listed.Total
	}
	return items, &next, total, listed.UnreadEntries, listed.Incomplete, nil
}

// wantsSum reports whether the inventory is to sum a registered prefix
// where that is cheap, for the estimate its stored totals, which split
// nothing by storage class, do not hold: the Bucket has a price line, and
// every object of the prefix has a length, as a sum needs to give one.
// Where the sum is not made, the stored totals stand.
func wantsSum(stored EntrySubtree, cost *storageCost) bool {
	return cost != nil && stored.UnsizedFiles == 0
}

// knownPrefixes are the totals the record holds, in one read of it, for
// those of paths, the child prefixes of a level on one page, that are
// registered with totals of the inventory version handle names
// (storedTotals), by path.
func (s *Service) knownPrefixes(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, paths []string) (map[string]EntrySubtree, error) {
	valid := make([]string, 0, len(paths))
	for _, path := range paths {
		if utf8.ValidString(path) && storagepath.Valid(id, path) {
			valid = append(valid, path)
		}
	}
	if len(valid) == 0 {
		return nil, nil
	}

	records, err := s.repository.ListRegistrationsForPaths(ctx, id, valid)
	if err != nil {
		return nil, mapStorageNotFound(id, err)
	}
	known := make(map[string]EntrySubtree)
	for index := range records {
		if stats := storedTotals(&records[index], handle); stats != nil {
			known[records[index].Path] = EntrySubtree{Files: stats.Count, SizeBytes: stats.SizeBytes, ModifiedAt: listingTime(stats.ModifiedAt), LeftOut: stats.LeftOut}
		}
	}
	return known, nil
}

// storedTotals are the totals stored on a registered path's row when they
// are of the inventory version handle names: read from it, or written into
// it by a refresh (ObservationRecord.FromVersion). They are then what the
// inventory sums at that path. Nil otherwise.
func storedTotals(registration *PathRecord, handle InventoryHandleRecord) *StatsRecord {
	if registration == nil || registration.Observation == nil || registration.Observation.Stats == nil || handle.InventoryID == nil {
		return nil
	}
	version, ok := registration.Observation.FromVersion()
	if !ok || version != (InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}) {
		return nil
	}

	return registration.Observation.Stats
}
