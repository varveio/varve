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
	"github.com/varveio/varve/internal/extid"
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

// CheckLevelSortable refuses with SORT_READ_LIMIT a level under prefix
// that a sort by anything but name cannot order: one that holds more than
// UsageLimits().Rows rows of the inventory, counted from where its
// keys lie (prefixRows), every one of which the sums of its child prefixes
// read, as a usage report of the level reads them; or one with more than
// sortEntries entries directly in it, counted by paging the level's
// names up to that many, without reading their values. A level whose rows
// the key index does not place has its entries counted alone. A refusal
// names prefix in details.path.
func (source *listingSource) CheckLevelSortable(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, prefix string) error {
	var count, entries int64
	rowLimit := source.UsageLimits().Rows
	read := func(_, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, rows prefixRows) (bool, error) {
		counts, err := rows(limited, [][]byte{[]byte(prefix)})
		switch {
		case errors.Is(err, errRowsNotPlaced):
			count = -1
		case err != nil:
			return false, err
		default:
			count = counts[0]
		}
		if count > rowLimit || count >= 0 && count <= source.sortEntries {
			return false, nil
		}
		request := listing.PageRequest{Prefix: []byte(prefix), OmitValues: true, Limit: 1024}
		for {
			page, err := inventory.Page(limited, request)
			if err != nil {
				return false, err
			}
			entries += int64(len(page.Entries))
			if entries > source.sortEntries || page.Next == "" {
				return false, nil
			}
			request.Token = page.Next
		}
	}
	if _, err := source.readInventory(ctx, recordInventorySource(bucket), id, handle, 0, read); err != nil {
		return err
	}

	switch {
	case count > rowLimit:
		message := fmt.Sprintf("the level holds %d objects, more than the %d a request reads to size its entries for a sort; sort by name", count, rowLimit)
		return apierr.New(apierr.CodeSortReadLimit, message, map[string]any{"field": "sort", "path": prefix, "limit_files": rowLimit, "reason": sortLimitFiles})
	case entries > source.sortEntries:
		message := fmt.Sprintf("the level has more than %d entries, more than a sort by anything but name orders; sort by name", source.sortEntries)
		return apierr.New(apierr.CodeSortReadLimit, message, map[string]any{"field": "sort", "path": prefix, "limit_entries": source.sortEntries, "reason": sortLimitEntries})
	}
	return nil
}
