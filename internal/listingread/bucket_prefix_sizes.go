// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// sizeRowLimit is the most rows of an inventory that a page of a Bucket
// level in name order sums under one child prefix (boundedSummaries). A
// sum reads every row under its prefix, so a page that sums only prefixes
// below it answers in about the time the sums of a few million rows take,
// however large the level is.
const sizeRowLimit = 1_000_000

// sizeTimeLimit is how long a page of a Bucket level counts and sums its
// child prefixes, from when its listing and the objects at its prefixes'
// keys are read: the prefixes it has not counted or summed by then are
// left unsized. The listing is read whatever the time, and reading it
// cold, part footers and key pages first, is what a cold page spends most
// of its time on, so the time for sums starts after it.
const sizeTimeLimit = 2 * time.Second

// sizeBatchRows is about the most rows one Summarize of several prefixes
// reads, so that a time limit that ends during a sum loses little of what
// the sums before it found.
const sizeBatchRows = 100_000

// boundedSummaries count a page's child prefixes as folderSummaries do,
// but only where that is cheap, for a page with BoundedSums. A prefix
// Stored reports the caller has the totals of is neither counted nor
// summed, so nothing under it is read. A prefix with an object at its own
// key (objects) has its rows counted whatever the time, as whether it is
// that object alone decides what kind of entry it is (single). Then, for
// at most sizeTimeLimit, each other prefix's rows are counted from where
// its keys lie (prefixRows), and one that holds at most sizeRowLimit of
// them is summed, smallest first, in batches of about sizeBatchRows rows.
// Every prefix left uncounted or unsummed when the time ends, or that
// holds more, is unsized. The summaries align with entries, nil for a
// prefix not summed, never a partial sum. single has the prefixes under
// which the inventory has exactly one row (bucketInventoryChildren).
func (source *listingSource) boundedSummaries(ctx, limited context.Context, inventory swathsource.Inventory, rows prefixRows, request explore.BucketChildrenRequest, entries []listing.Entry, objects map[string]*listing.Entry) (summaries []*listing.TargetSummary, single, unsized map[string]bool, err error) {
	summaries = make([]*listing.TargetSummary, len(entries))
	single, unsized = make(map[string]bool), make(map[string]bool)
	var paths []string
	for _, entry := range entries {
		if entry.Kind == listing.KindPrefix {
			paths = append(paths, string(entry.Key))
		}
	}
	if len(paths) == 0 {
		return summaries, single, unsized, nil
	}
	var stored map[string]int64
	if request.Stored != nil {
		if stored, err = request.Stored(ctx, paths); err != nil {
			return nil, nil, nil, err
		}
	}

	// The prefixes to count: those with an object at their own key first,
	// whose counts decide their kind and have a time limit of their own,
	// before the sums'.
	var keys [][]byte
	var at []int
	exact := 0
	for pass := range 2 {
		for index, entry := range entries {
			path := string(entry.Key)
			if entry.Kind != listing.KindPrefix || (objects[path] != nil) != (pass == 0) {
				continue
			}
			if files, ok := stored[path]; ok {
				single[path] = files == 1
				continue
			}
			keys, at = append(keys, entry.Key), append(at, index)
		}
		if pass == 0 {
			exact = len(keys)
		}
	}
	if len(keys) == 0 {
		return summaries, single, unsized, nil
	}
	counts := make([]int64, len(keys))
	counted := make([]bool, len(keys))
	if exact > 0 {
		counting, cancelCounting := context.WithTimeout(limited, source.sizeTime)
		found, err := rows(counting, keys[:exact])
		// Asked before cancelCounting, which would end counting whatever
		// the error.
		ended := timeLimitEnded(limited, counting)
		cancelCounting()
		switch {
		case err != nil && ended:
			// Not counted: each is an object and a key prefix, not sized.
			storage.ReadPaced(ctx)
		case err != nil:
			return nil, nil, nil, err
		default:
			copy(counts, found)
			for key := range exact {
				counted[key] = true
			}
		}
	}

	sizing, cancel := context.WithTimeout(limited, source.sizeTime)
	defer cancel()
	// Every prefix not summed by the time this returns is unsized.
	done := make([]bool, len(keys))
	defer func() {
		for key := range keys {
			if !done[key] {
				unsized[string(keys[key])] = true
			}
		}
	}()
	if exact < len(keys) {
		found, err := rows(sizing, keys[exact:])
		switch {
		case err != nil && timeLimitEnded(limited, sizing):
			storage.ReadPaced(ctx)
		case err != nil:
			return nil, nil, nil, err
		default:
			copy(counts[exact:], found)
			for key := exact; key < len(keys); key++ {
				counted[key] = true
			}
		}
	}

	var small []int
	for key, count := range counts {
		if !counted[key] {
			continue
		}
		single[string(keys[key])] = count == 1
		if count <= source.sizeRows {
			small = append(small, key)
		}
	}
	slices.SortStableFunc(small, func(left, right int) int { return cmp.Compare(counts[left], counts[right]) })
	for start := 0; start < len(small) && sizing.Err() == nil; {
		end, batch := start+1, counts[small[start]]
		for end < len(small) && batch+counts[small[end]] <= source.sizeBatch {
			batch += counts[small[end]]
			end++
		}
		targets := make([]listing.Target, 0, end-start)
		for _, key := range small[start:end] {
			targets = append(targets, listing.Target{Key: keys[key], Subtree: true})
		}

		found, _, err := inventory.Summarize(sizing, targets, objectSummary(request.Classes))
		switch {
		case err != nil && timeLimitEnded(limited, sizing):
			storage.ReadPaced(ctx)
			return summaries, single, unsized, nil
		case err != nil:
			return nil, nil, nil, err
		}
		for target, key := range small[start:end] {
			summaries[at[key]], done[key] = &found[target], true
		}
		start = end
	}
	if timeLimitEnded(limited, sizing) {
		// The time ended between two sums.
		storage.ReadPaced(ctx)
	}
	return summaries, single, unsized, nil
}

// sortEntryLimit is the most entries of a Bucket level, objects and key
// prefixes directly in it, that a sort by anything but name orders: the
// whole level is held to be ordered.
const sortEntryLimit = 1_000_000

// The reasons of SORT_READ_LIMIT.
const (
	// sortLimitEntries is a level with more entries than a sort orders.
	sortLimitEntries = "entries"
	// sortLimitFiles is a level that holds more objects than a request
	// reads to size its entries (listingSource.UsageLimits).
	sortLimitFiles = "files"
)

// ListSortableLevel is the level at request.Scope of the inventory version
// request.Handle names, whole, for a sort by anything but name ascending.
// Its names are read once and held, and it is refused with SORT_READ_LIMIT
// before any child prefix is summed where a sort cannot order it: where it
// holds more than UsageLimits().Rows rows of the inventory, counted from
// where its keys lie (prefixRows), every one of which the sums of its child
// prefixes can read, as a usage report of the level reads them; or has more
// than sortEntries entries directly in it. A level whose rows the key index
// does not place is bounded by its entries alone. A refusal names the scope
// in details.path. Then request.Limit entries at a time are summed, each in
// an admitted read of its own that checks the version again, but for the
// prefixes request.Stored reports the caller has the totals of.
func (source *listingSource) ListSortableLevel(ctx context.Context, bucket storage.BucketRecord, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	handle := *request.Handle
	result := explore.BucketChildrenResult{Items: []explore.BucketChild{}, ObservedAt: handle.PublishedAt, Source: storage.EntrySourceInventory}
	readVersion := func(read inventoryRead) error {
		_, err := source.readInventoryVersion(ctx, recordInventorySource(bucket), request.ID, handle, 0, true, read)
		return err
	}

	var pages [][]listing.Entry
	if err := readVersion(func(_, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, rows prefixRows) (bool, error) {
		var err error
		pages, err = source.sortableNames(limited, inventory, rows, request, &result)
		return false, err
	}); err != nil {
		return explore.BucketChildrenResult{}, err
	}

	var stored map[string]int64
	if request.Stored != nil {
		var paths []string
		for _, entries := range pages {
			for _, entry := range entries {
				if entry.Kind == listing.KindPrefix {
					paths = append(paths, string(entry.Key))
				}
			}
		}
		if len(paths) > 0 {
			var err error
			if stored, err = request.Stored(ctx, paths); err != nil {
				return explore.BucketChildrenResult{}, err
			}
		}
	}

	for index, entries := range pages {
		pages[index] = nil // held once, as entries or as rows
		if err := readVersion(func(ctx, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, _ prefixRows) (bool, error) {
			objects, err := prefixObjects(limited, inventory, entries)
			if err != nil {
				return false, err
			}
			summaries, single, err := unstoredSummaries(ctx, limited, inventory, request, entries, stored)
			if err != nil {
				return false, err
			}
			items, err := bucketInventoryChildren(request, entries, objects, summaries, single, nil)
			result.Items = append(result.Items, items...)
			return false, err
		}); err != nil {
			return explore.BucketChildrenResult{}, err
		}
	}
	return result, nil
}

// sortableNames are the entries of request's level, in pages of
// request.Limit, once neither of ListSortableLevel's limits refuses it. What
// the level's evidence says the inventory may lack goes to result.
func (source *listingSource) sortableNames(ctx context.Context, inventory swathsource.Inventory, rows prefixRows, request explore.BucketChildrenRequest, result *explore.BucketChildrenResult) ([][]listing.Entry, error) {
	rowLimit := source.UsageLimits().Rows
	counts, err := rows(ctx, [][]byte{[]byte(request.Scope)})
	switch {
	case errors.Is(err, errRowsNotPlaced):
	case err != nil:
		return nil, err
	case counts[0] > rowLimit:
		message := fmt.Sprintf("the level holds %d objects, more than the %d a request reads to size its entries for a sort; sort by name", counts[0], rowLimit)
		return nil, apierr.New(apierr.CodeSortReadLimit, message, map[string]any{"field": "sort", "path": request.Scope, "limit_files": rowLimit, "reason": sortLimitFiles})
	}

	var pages [][]listing.Entry
	var entries int64
	next := listing.PageRequest{Prefix: []byte(request.Scope), Limit: request.Limit}
	for {
		page, err := inventory.Page(ctx, next)
		if err != nil {
			return nil, err
		}
		if request.Scope != "" && next.Token == "" && page.Self == nil && len(page.Entries) == 0 && page.Next == "" {
			return nil, missingPath()
		}
		result.UnreadEntries = 0
		if unlocated := page.Evidence.Unlocated; unlocated != nil {
			result.UnreadEntries = *unlocated
		} else {
			result.Incomplete = true
		}
		entries += int64(len(page.Entries))
		if entries > source.sortEntries {
			message := fmt.Sprintf("the level has more than %d entries, more than a sort by anything but name orders; sort by name", source.sortEntries)
			return nil, apierr.New(apierr.CodeSortReadLimit, message, map[string]any{"field": "sort", "path": request.Scope, "limit_entries": source.sortEntries, "reason": sortLimitEntries})
		}
		pages = append(pages, page.Entries)
		if page.Next == "" {
			return pages, nil
		}
		next.Token = page.Next
	}
}

// unstoredSummaries count a page's child prefixes as folderSummaries do,
// but for those stored has the files of: single has the ones of those that
// hold one object alone (bucketInventoryChildren).
func unstoredSummaries(ctx, limited context.Context, inventory swathsource.Inventory, request explore.BucketChildrenRequest, entries []listing.Entry, stored map[string]int64) (summaries []*listing.TargetSummary, single map[string]bool, err error) {
	single = make(map[string]bool)
	var unstored []listing.Entry
	var at []int
	for index, entry := range entries {
		if entry.Kind != listing.KindPrefix {
			continue
		}
		if files, ok := stored[string(entry.Key)]; ok {
			single[string(entry.Key)] = files == 1
			continue
		}
		unstored, at = append(unstored, entry), append(at, index)
	}
	found, err := folderSummaries(ctx, limited, inventory, unstored, objectSummary(request.Classes))
	if err != nil {
		return nil, nil, err
	}
	summaries = make([]*listing.TargetSummary, len(entries))
	for index, summary := range found {
		summaries[at[index]] = summary
	}
	return summaries, single, nil
}
