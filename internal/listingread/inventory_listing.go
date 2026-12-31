// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// objectSummary sizes a Bucket page's prefixes by their objects, split by
// storage class and size band when split asks.
func objectSummary(split *explore.ClassSplit) listing.SummaryOptions {
	options := listing.SummaryOptions{Kinds: []listing.Kind{listing.KindObject}}
	if split != nil {
		options.Split = listing.Split{StorageClass: true, SizeBounds: split.SizeBounds}
	}

	return options
}

// inventory serves one contents page of the Bucket's attached inventory
// (readInventory). The cursor carries the inventory's page token, which a
// first page has none of.
func (source *listingSource) inventory(ctx context.Context, bucket storage.BucketRecord, request explore.BucketChildrenRequest, handle storage.InventoryHandleRecord, cursor bucketChildrenCursor) (explore.BucketChildrenResult, error) {
	result := explore.BucketChildrenResult{Items: []explore.BucketChild{}, ObservedAt: handle.PublishedAt, Source: storage.EntrySourceInventory}

	child, err := storage.InventoryScopeChild(request.ID, handle, request.Scope)
	if err != nil {
		return explore.BucketChildrenResult{}, err
	}
	var page listing.Page
	read := func(ctx, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, rows prefixRows) (bool, error) {
		if child != "" {
			row := explore.BucketChild{Path: child, Type: explore.EntryKindPrefix, Navigable: true}
			if child == handle.ScopePrefix {
				entries := []listing.Entry{{Key: []byte(child), Kind: listing.KindPrefix}}
				totals, _, unsized, err := source.pageSummaries(ctx, limited, inventory, rows, request, entries, nil)
				if err != nil {
					return false, err
				}
				if total := totals[0]; total != nil {
					if row.ListingStats, err = prefixStats(total); err != nil {
						return false, err
					}
					row.Classes = prefixClasses(total, request.Classes)
				}
				row.NotSized = unsized[child]
			}
			result.Items = append(result.Items, row)
			return false, nil
		}

		var err error
		page, err = inventory.Page(limited, listing.PageRequest{
			Prefix: []byte(request.Scope),
			Token:  cursor.ProviderCursor,
			Limit:  request.Limit,
		})
		switch {
		case err != nil && timeLimitEnded(ctx, limited):
			return true, nil
		case err != nil:
			return false, err
		}

		if request.Scope != "" && cursor.ProviderCursor == "" && page.Self == nil && len(page.Entries) == 0 && page.Next == "" {
			return false, missingPath()
		}
		if unlocated := page.Evidence.Unlocated; unlocated != nil {
			result.UnreadEntries = *unlocated
		} else {
			result.Incomplete = true
		}

		objects, err := prefixObjects(limited, inventory, page.Entries)
		switch {
		case err != nil && timeLimitEnded(ctx, limited):
			return true, nil
		case err != nil:
			return false, err
		}
		summaries, single, unsized, err := source.pageSummaries(ctx, limited, inventory, rows, request, page.Entries, objects)
		if err != nil {
			return false, err
		}
		if result.Items, err = bucketInventoryChildren(request, page.Entries, objects, summaries, single, unsized); err != nil {
			return false, err
		}
		if request.BoundedSums && cursor.ProviderCursor == "" && page.Next != "" {
			result.Total = levelTotal(limited, inventory, request, page.Next, int64(len(result.Items)))
		}
		return false, nil
	}
	truncated, err := source.readInventoryVersion(ctx, recordInventorySource(bucket), request.ID, handle, request.MaxDuration, request.BoundedSums, read)
	switch {
	case err != nil:
		return explore.BucketChildrenResult{}, err
	case truncated:
		result.Truncated = true
		return result, nil
	case page.Next == "":
		if request.Cursor == nil && child == "" {
			total := int64(len(result.Items))
			result.Total = &total
		}
		return result, nil
	}

	state := cursor
	state.ProviderCursor = page.Next
	next, err := source.encodeCursor(state)
	if err != nil {
		return explore.BucketChildrenResult{}, unavailableChildren()
	}
	result.NextCursor = &next
	return result, nil
}

// levelTotalLimit is the most entries of a Bucket level whose names a
// first page read in name order counts on past its own, for the level's
// total: a few more pages of names, each key prefix stepped over with one
// seek, so the page still answers quickly however many objects the level
// holds.
const levelTotalLimit = 10_000

// levelTotal is how many entries the level of request has, the first page
// having kept shown of them and ended before next: the names after it
// counted as the page keeps them, without reading their values, nil where
// they are more than levelTotalLimit or a page of them cannot be read in
// the page's time.
func levelTotal(ctx context.Context, inventory swathsource.Inventory, request explore.BucketChildrenRequest, next string, shown int64) *int64 {
	total := shown
	for next != "" {
		page, err := inventory.Page(ctx, listing.PageRequest{Prefix: []byte(request.Scope), Token: next, OmitValues: true, Limit: 1024})
		if err != nil {
			return nil
		}
		for _, entry := range page.Entries {
			if keptBucketChildKey(request.Scope, string(entry.Key), request.RawKeys) {
				total++
			}
		}
		if total > levelTotalLimit {
			return nil
		}
		next = page.Next
	}
	return &total
}

// InventoryBucketObject looks up one exact key in the Bucket's inventory
// handle: the object at it, with its size and time, or none when the
// inventory has no object at exactly that key. A key that only begins
// other keys is no object.
func (source *listingSource) InventoryBucketObject(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle storage.InventoryHandleRecord) (explore.InventoryObject, error) {
	object, _, err := source.inventoryBucketObject(ctx, id, bucket, key, handle, true)
	return object, err
}

// inventoryBucketObject looks up key and reports whether the inventory has
// proof of its absence. exact is as readInventoryVersion has it.
func (source *listingSource) inventoryBucketObject(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle storage.InventoryHandleRecord, exact bool) (explore.InventoryObject, bool, error) {
	if err := storage.CheckInventoryScope(id, handle, key); err != nil {
		return explore.InventoryObject{}, false, err
	}

	var object explore.InventoryObject
	var absent bool
	read := func(_, limited context.Context, inventory swathsource.Inventory, metadata reader.Metadata, _ rootDevice, _ prefixRows) (bool, error) {
		answer, err := inventory.Lookup(limited, []byte(key))
		if err != nil {
			return false, err
		}

		absent = answer.State == listing.LookupAbsent
		object.UnreadEntries = unreadEntries(metadata)
		if exactBucketObject(answer, key) {
			object.Exact = &explore.EntryExact{SizeBytes: answer.Entry.Size, ModifiedAt: answer.Entry.LastModified}
			object.Class = storageClass(answer.Entry.StorageClass)
		}
		return false, nil
	}
	if _, err := source.readInventoryVersion(ctx, recordInventorySource(bucket), id, handle, 0, exact, read); err != nil {
		return explore.InventoryObject{}, false, err
	}

	return object, absent, nil
}

// InventoryBucketFolder says what the version handle names of the Bucket's
// inventory has at key: an object at exactly key; a proof that it has
// none, which a lookup gives only where the listing left nothing out
// there; and, where it has none and folder is set, a key that begins with
// key+"/". It reads one lookup, and a page of one entry. A key outside the
// inventory's scope is an error, and so is a version no longer readable
// (explore.ErrInventoryMoved).
func (source *listingSource) InventoryBucketFolder(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle storage.InventoryHandleRecord, folder bool) (explore.KeyInInventory, error) {
	if err := storage.CheckInventoryScope(id, handle, key); err != nil {
		return explore.KeyInInventory{}, err
	}

	var found explore.KeyInInventory
	read := func(_, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, _ prefixRows) (bool, error) {
		answer, err := inventory.Lookup(limited, []byte(key))
		if err != nil {
			return false, err
		}
		found.Object = exactBucketObject(answer, key)
		found.Absent = answer.State == listing.LookupAbsent
		if !found.Absent || !folder {
			return false, nil
		}

		page, err := inventory.Page(limited, listing.PageRequest{Prefix: []byte(key + "/"), Limit: 1})
		if err != nil {
			return false, err
		}
		found.Folder = page.Self != nil || len(page.Entries) > 0
		return false, nil
	}
	if _, err := source.readInventoryVersion(ctx, recordInventorySource(bucket), id, handle, 0, true, read); err != nil {
		return explore.KeyInInventory{}, err
	}

	return found, nil
}

// pageSummaries count a page's child prefixes (folderSummaries), or with
// BoundedSums only those cheap to count (boundedSummaries), objects being
// the objects at exactly the prefixes' keys (prefixObjects).
func (source *listingSource) pageSummaries(ctx, limited context.Context, inventory swathsource.Inventory, rows prefixRows, request explore.BucketChildrenRequest, entries []listing.Entry, objects map[string]*listing.Entry) (summaries []*listing.TargetSummary, single, unsized map[string]bool, err error) {
	if request.BoundedSums {
		return source.boundedSummaries(ctx, limited, inventory, rows, request, entries, objects)
	}
	summaries, err = folderSummaries(ctx, limited, inventory, entries, objectSummary(request.Classes))
	return summaries, nil, nil, err
}

// bucketInventoryChildren are a page's rows as a live listing presents
// them: an object, and a prefix with its objects' totals (pageSummaries),
// when they were counted, NotSized when unsized has it. A prefix that an
// object has exactly the key of, such as "a/", is one navigable object row
// that keeps the prefix's totals, and a plain object row when the totals,
// or uncounted the prefix's rows (single), are that object alone;
// objects holds those objects (prefixObjects). A key no row can carry is
// skipped, unless the request keeps raw keys: then only a key outside the
// level, or the level itself, is. With a split, each row also has its
// objects by class and size band.
func bucketInventoryChildren(request explore.BucketChildrenRequest, entries []listing.Entry, objects map[string]*listing.Entry, summaries []*listing.TargetSummary, single, unsized map[string]bool) ([]explore.BucketChild, error) {
	var err error
	scope, split := request.Scope, request.Classes
	items := make([]explore.BucketChild, 0, len(entries))
	for index, entry := range entries {
		path := string(entry.Key)
		if !keptBucketChildKey(scope, path, request.RawKeys) {
			continue
		}
		child := explore.BucketChild{Path: path, Type: explore.EntryKindObject}
		object := &entry
		if entry.Kind == listing.KindPrefix {
			object = objects[path]
		}
		counted := summaries[index]
		switch {
		case entry.Kind != listing.KindPrefix:
			child.Classes = objectClasses(entry, split)
		case object != nil && (counted != nil && counted.Entries == 1 || counted == nil && single[path]):
			// The prefix holds only its own object, "a/" with no key
			// under it: an object, as a refresh of it says.
			child.Classes = objectClasses(*object, split)
		default:
			child.Navigable = true
			child.NotSized = counted == nil && unsized[path]
			if object == nil {
				child.Type = explore.EntryKindPrefix
			}
			if counted != nil {
				if child.ListingStats, err = prefixStats(counted); err != nil {
					return nil, err
				}
			}
			child.Classes = prefixClasses(counted, split)
		}
		if object != nil {
			child.ExactBytes, child.ExactModifiedAt = object.Size, object.LastModified
		}
		items = append(items, child)
	}
	return items, nil
}

// keptBucketChildKey reports whether an inventory row of key is kept
// beneath scope: one validBucketChildKey admits, or with raw any key strictly
// inside scope, for a caller that carries keys as bytes.
func keptBucketChildKey(scope, key string, raw bool) bool {
	if raw {
		return strings.HasPrefix(key, scope) && key != scope
	}
	return validBucketChildKey(scope, key)
}

// prefixObjects are the objects whose keys are exactly a prefix entry's, by
// key, read in one call.
func prefixObjects(ctx context.Context, inventory swathsource.Inventory, entries []listing.Entry) (map[string]*listing.Entry, error) {
	var targets []listing.Target
	for _, entry := range entries {
		if entry.Kind == listing.KindPrefix {
			targets = append(targets, listing.Target{Key: entry.Key})
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	summaries, _, err := inventory.Summarize(ctx, targets, listing.SummaryOptions{})
	if err != nil {
		return nil, err
	}
	objects := make(map[string]*listing.Entry, len(summaries))
	for _, summary := range summaries {
		if summary.State == listing.LookupPresent && summary.Self != nil {
			objects[string(summary.Self.Key)] = summary.Self
		}
	}
	return objects, nil
}

// prefixClasses are a counted prefix's objects by class and size band, nil
// without a split or a summary, and when the summary did not read
// everything under the prefix, an object has no size, or a sum overflows.
// The groups recombine to the summary's totals, so a byte total means every
// group has a size band and a byte sum.
func prefixClasses(summary *listing.TargetSummary, split *explore.ClassSplit) []explore.ClassBand {
	if split == nil || summary == nil || !summary.Complete || summary.Bytes == nil {
		return nil
	}

	bands := make([]explore.ClassBand, 0, len(summary.Groups))
	for _, group := range summary.Groups {
		bands = append(bands, explore.ClassBand{
			Class:   storageClass(group.StorageClass),
			Below:   bandBound(split.SizeBounds, group.SizeBand),
			Objects: group.Entries,
			Bytes:   *group.Bytes,
		})
	}
	return bands
}

// objectClasses is an object row's own object as one class band, by the
// band rule of listing.Split, nil without a split or a size.
func objectClasses(object listing.Entry, split *explore.ClassSplit) []explore.ClassBand {
	if split == nil || object.Size == nil {
		return nil
	}

	size := *object.Size
	band := sort.Search(len(split.SizeBounds), func(index int) bool { return size < split.SizeBounds[index] })
	return []explore.ClassBand{{
		Class:   storageClass(object.StorageClass),
		Below:   bandBound(split.SizeBounds, band),
		Objects: 1,
		Bytes:   size,
	}}
}

// prefixStats is a prefix's totals on an entry page: the sum of the
// lengths its objects have and the count of those with none. Sizes whose
// sum overflows refuse the page, as they refuse a refresh
// (inventoryResult).
func prefixStats(total *listing.TargetSummary) (*storage.ListingStats, error) {
	if total.BytesOverflow {
		return nil, refuseInventory("the sizes overflow")
	}
	return &storage.ListingStats{Count: total.Entries, Bytes: total.KnownBytes, ModifiedAt: total.Newest, LeftOut: storage.LeftOut{UnsizedFiles: total.SizeMissing}}, nil
}

// bandBound is the exclusive upper size bound of band, 0 for the last band.
func bandBound(bounds []int64, band int) int64 {
	if band < len(bounds) {
		return bounds[band]
	}
	return 0
}

func storageClass(class *string) string {
	if class == nil {
		return ""
	}
	return *class
}

// folderSummaries count a page's child folders (its KindDir and KindPrefix
// entries) with one Summarize of them as subtree targets, counting and
// splitting as options say, under limited. The summaries align with
// entries, nil for any other entry; when limited's time limit ends first,
// every summary is nil and the page shows no sizes.
func folderSummaries(ctx, limited context.Context, inventory swathsource.Inventory, entries []listing.Entry, options listing.SummaryOptions) ([]*listing.TargetSummary, error) {
	var targets []listing.Target
	var folders []int
	for index, entry := range entries {
		if entry.Kind == listing.KindDir || entry.Kind == listing.KindPrefix {
			targets = append(targets, listing.Target{Key: entry.Key, Subtree: true})
			folders = append(folders, index)
		}
	}
	aligned := make([]*listing.TargetSummary, len(entries))
	if len(targets) == 0 {
		return aligned, nil
	}

	summaries, _, err := inventory.Summarize(limited, targets, options)
	switch {
	case err != nil && timeLimitEnded(ctx, limited):
		return aligned, nil
	case err != nil:
		return nil, err
	}
	for target, index := range folders {
		aligned[index] = &summaries[target]
	}
	return aligned, nil
}

// timeLimitEnded reports whether a call under limited, ctx bounded by the
// page's time limit, failed because that limit ended rather than ctx.
func timeLimitEnded(ctx, limited context.Context) bool {
	return ctx.Err() == nil && limited.Err() != nil
}

// inventoryRead reads one contents page through an attached inventory.
// limited is ctx bounded by the page's time limit. The callback uses it
// for the page and its totals, and uses ctx for other reads. truncated
// reports a page the time limit ended before its rows were read.
type inventoryRead func(ctx, limited context.Context, inventory swathsource.Inventory, metadata reader.Metadata, root rootDevice, rows prefixRows) (truncated bool, err error)

// prefixRows counts the inventory's rows at or under each of prefixes,
// aligned with them; errRowsNotPlaced where the inventory does not place
// the rows of one of them.
type prefixRows func(ctx context.Context, prefixes [][]byte) ([]int64, error)

// errRowsNotPlaced is a count of rows the inventory's key index does not
// place, so that it is not known without reading them.
var errRowsNotPlaced = errors.New("the inventory placed no rows for a prefix")

// datasetPrefixRows counts dataset's rows at or under each prefix from
// where their keys lie, with one plan of the prefixes' key spans that reads
// no value and decodes at most the key pages at each span's ends
// (seekparquet.Dataset.Plan). Each count is the number of rows a Summarize
// of that prefix as a subtree target reads, not an estimate; it costs about
// what finding the prefix costs, however many rows lie under it.
func datasetPrefixRows(dataset *reader.Dataset) prefixRows {
	return func(ctx context.Context, prefixes [][]byte) ([]int64, error) {
		if len(prefixes) == 0 {
			return nil, nil
		}
		selections := make([]seekparquet.Selection, len(prefixes))
		for index, prefix := range prefixes {
			selections[index] = seekparquet.Selection{Span: seekparquet.PrefixSpan(prefix)}
		}
		plan, err := dataset.SeekParquet().Plan(ctx, selections, nil, nil)
		if err != nil {
			return nil, err
		}

		counts := make([]int64, len(prefixes))
		for index, span := range plan.InputRowSpans() {
			start, startKnown := span.Start.Ordinal()
			end, endKnown := span.End.Ordinal()
			if !startKnown || !endKnown {
				return nil, errRowsNotPlaced
			}
			counts[index] = end - start
		}
		return counts, nil
	}
}

// CheckInventoryListing rechecks the listing before serving cached inventory
// rows, and refuses an inventory the browser does not read
// (inventoryBrowser.refusal). A Bucket's is leased at the version handle
// names: one still open has its manifest alone proven again, and one the
// browser has closed is reopened (reopenSwathListing). A nil bucket is a
// Filesystem, whose manifest alone is proven (inventoryBrowser.recheck). It
// is one read admitted (Options.Admit).
func (source *listingSource) CheckInventoryListing(ctx context.Context, bucket *storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord) error {
	browser := source.inventories
	_, err := admitted(ctx, source.limits, func(ctx context.Context) (struct{}, error) {
		var err error
		if bucket == nil {
			err = browser.recheck(ctx, id, handle)
		} else {
			var lease *inventoryLease
			lease, err = browser.acquireWith(ctx, recordInventorySource(*bucket), id, handle, browser.reopen)
			lease.release()
		}
		if err != nil {
			outcome := listingOutcome(ctx, ctx, 0, err, outcomeOpenFailed)
			return struct{}{}, inventoryChildrenError(ctx, outcome, inventoryListingRefusal(id, handle, err))
		}
		return struct{}{}, nil
	})
	return err
}

// readInventory runs read on the attached inventory of id, held open by a
// lease, and logs the page (logListing). budget, the page's time limit,
// bounds opening the inventory and read's limited calls; a page it ends
// before its rows are read is truncated, never an error.
// An inventory the reader refuses, when it is reopened or read, fails with
// the cause and the recovery, and a refused open inventory is evicted; any
// other failure is reported like a live provider failure
// (inventoryChildrenError), never by switching producer.
func (source *listingSource) readInventory(ctx context.Context, inventory inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, budget time.Duration, read inventoryRead) (bool, error) {
	return source.readInventoryVersion(ctx, inventory, id, handle, budget, false, read)
}

// readInventoryVersion is readInventory, but with exact set it reads only
// the version handle names: when that version's manifest is gone and the
// inventory has moved to a later version (inventoryBrowser.acquire), it
// refuses with INVALID_CURSOR, which wraps explore.ErrInventoryMoved, and
// reads nothing, so that what the caller matched against handle's version
// is never joined to another's rows. It is the one read of a listing of a
// browsing call, admitted (Options.Admit).
func (source *listingSource) readInventoryVersion(ctx context.Context, inventory inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, budget time.Duration, exact bool, read inventoryRead) (bool, error) {
	return admitted(ctx, source.limits, func(ctx context.Context) (bool, error) {
		return source.readAdmittedVersion(ctx, inventory, id, handle, budget, exact, read)
	})
}

// readAdmittedVersion is readInventoryVersion, admitted.
func (source *listingSource) readAdmittedVersion(ctx context.Context, inventory inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, budget time.Duration, exact bool, read inventoryRead) (bool, error) {
	start := time.Now()
	operationCtx, cancel := childrenContext(ctx, budget)
	defer cancel()
	lease, err := source.inventories.acquire(operationCtx, inventory, id, handle)
	if err != nil {
		outcome := listingOutcome(operationCtx, ctx, budget, err, outcomeOpenFailed)
		source.inventories.logListing(ctx, openInventory{}, outcome, time.Since(start))
		if outcome == outcomeBudgetExpired {
			return true, nil
		}
		return false, inventoryChildrenError(ctx, outcome, inventoryListingRefusal(id, handle, err))
	}
	defer lease.release()
	if exact && lease.handle.ManifestSHA256 != handle.ManifestSHA256 {
		return false, apierr.Wrap(apierr.CodeInvalidCursor, "the inventory in use moved to another version during the read", nil, explore.ErrInventoryMoved)
	}

	truncated, err := source.readDataset(ctx, operationCtx, lease, handle.InventoryID, read)
	if err != nil {
		outcome := listingOutcome(ctx, ctx, 0, err, outcomeReadFailed)
		source.inventories.logListing(ctx, lease.openInventory, outcome, time.Since(start))
		if outcome == outcomeInvalidInventory || unreadableListing(err) {
			source.inventories.evict(id, lease.listing)
		}
		return false, inventoryChildrenError(ctx, outcome, inventoryListingRefusal(id, handle, err))
	}

	outcome := outcomeOK
	if truncated {
		outcome = outcomeBudgetExpired
	}
	source.inventories.logListing(ctx, lease.openInventory, outcome, time.Since(start))
	return truncated, nil
}

// readDataset runs read on the validated lease's inventory.
func (source *listingSource) readDataset(ctx, limited context.Context, lease *inventoryLease, inventoryID *extid.Payload, read inventoryRead) (bool, error) {
	listing := lease.listing
	inventory, err := source.openInventory(listing)
	if err != nil {
		return false, err
	}
	defer func() { _ = inventory.Close() }()

	root := func(ctx context.Context) (*uint64, error) {
		return lease.entry.root.get(ctx, inventoryID, inventory)
	}
	return read(ctx, limited, inventory, listing.Metadata(), root, datasetPrefixRows(listing.dataset))
}

// listingOutcomeClass is the outcome class of a inventory-backed contents page,
// the only failure detail its log record carries.
type listingOutcomeClass string

const (
	outcomeOK               listingOutcomeClass = "ok"
	outcomeBudgetExpired    listingOutcomeClass = "budget_expired"
	outcomeCanceled         listingOutcomeClass = "canceled"
	outcomeInvalidInventory listingOutcomeClass = "invalid_inventory"
	outcomeUnsupported      listingOutcomeClass = "unsupported_feature"
	outcomeOpenFailed       listingOutcomeClass = "open_failed"
	outcomeReadFailed       listingOutcomeClass = "read_failed"
)

// listingOutcome classifies a failed inventory page: the duration budget, the
// caller's cancellation, an invalid inventory (one the reader refuses, or a
// page that breaks the listing contract), a feature the reader does not
// read, or otherwise failure.
func listingOutcome(operationCtx, ctx context.Context, budget time.Duration, err error, failure listingOutcomeClass) listingOutcomeClass {
	_, unsupported := unsupportedFeature(err)
	switch {
	case budgetExpired(operationCtx, ctx, budget):
		return outcomeBudgetExpired
	case ctx.Err() != nil:
		return outcomeCanceled
	case invalidInventory(err) || errors.Is(err, listing.ErrInvalidPage):
		return outcomeInvalidInventory
	case unsupported:
		return outcomeUnsupported
	default:
		return failure
	}
}

// inventoryChildrenError maps a failed inventory page: the caller's
// cancellation, a portable error, a refused inventory with its recovery,
// as one past a limit of the reader (readerLimit) is, a feature the reader
// does not read, a page token issued for another level, a path the
// inventory has as another kind, or proves absent, else unavailable.
func inventoryChildrenError(ctx context.Context, outcome listingOutcomeClass, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var portable *apierr.Error
	unsupported, _ := unsupportedFeature(err)
	switch {
	case errors.As(err, &portable):
		return portable
	case outcome == outcomeInvalidInventory, readerLimit(err):
		return refusedInventoryHandle(err)
	case outcome == outcomeUnsupported:
		return unsupportedInventoryHandle(unsupported)
	case errors.Is(err, listing.ErrInvalidToken):
		return invalidBucketChildrenCursor()
	case errors.Is(err, listing.ErrNotDirectory):
		return notAContainer()
	case errors.Is(err, listing.ErrNotFound):
		return missingPath()
	}
	return unavailableChildren()
}

// inventoryListingRefusal is the refusal of a recorded listing that a read
// cannot use. That is one that is missing or damaged, or not at the version
// recorded, or that the reader or handle check refuses (invalidInventory),
// except a Bucket whose provider this binary does not know
// (errUnknownProviderSchema). So is one that only the server's clients may
// read (storage.ClientBucketError), one refused for what it covers
// (storage.CoverageCause), each with its cause, or one that is past a
// limit of the reader (readerLimit, indexLimit).
func inventoryListingRefusal(id extid.StorageID, handle storage.InventoryHandleRecord, err error) error {
	if handle.InventoryID == nil {
		return err
	}
	if indexLimit(err) {
		return indexLimitRefusal(id, handle, err)
	}
	_, inClientBucket := errors.AsType[*storage.ClientBucketError](err)
	if _, coverage := storage.CoverageCause(err); inClientBucket || coverage != nil {
		return storage.InventoryUnreadable(id, *handle.InventoryID, err)
	}
	if errors.Is(err, errUnknownProviderSchema) {
		return err
	}
	switch {
	case invalidInventory(err), readerLimit(err), errors.Is(err, errDatasetMissing), errors.Is(err, errManifestMismatch), errors.Is(err, errManifestPermission),
		errors.Is(err, usage.ErrInvalidObject):
	default:
		return err
	}

	return apierr.New(apierr.CodeInventoryNotUsable, "the listing of the inventory in use cannot be read", map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*handle.InventoryID).String(),
		"reason":       storage.UseRefusedUnreadable,
	})
}

func notAContainer() error {
	return apierr.New(apierr.CodeNotAContainer, "selected path is not a container", nil)
}

func missingPath() error {
	return apierr.Wrap(apierr.CodeInvalidPath, "selected path does not exist", nil, explore.ErrNotInInventory)
}

// logListing records one inventory-backed contents page: its outcome class,
// the open inventory's instance number and its duration. It records no key,
// prefix, location, pin or error text. Successful and canceled pages log
// at Debug and failures at Warn.
func (browser *inventoryBrowser) logListing(ctx context.Context, opened openInventory, outcome listingOutcomeClass, duration time.Duration) {
	if browser == nil || browser.logger == nil {
		return
	}
	level := slog.LevelWarn
	if outcome == outcomeOK || outcome == outcomeBudgetExpired || outcome == outcomeCanceled {
		level = slog.LevelDebug
	}
	if !browser.logger.Enabled(ctx, level) {
		return
	}

	browser.logger.LogAttrs(ctx, level, "Swath listing",
		slog.String("outcome", string(outcome)),
		slog.Uint64("inventory_instance", opened.instance),
		slog.Float64("duration_ms", milliseconds(duration)),
	)
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}

// inventoryCursorIdentity pins a local handle's manifest, and a remote one's
// recorded object versions too, without putting their names or opaque
// provider pins in cursors.
func inventoryCursorIdentity(handle storage.InventoryHandleRecord) string {
	if len(handle.Snapshot) == 0 {
		return handle.ManifestSHA256
	}

	sum := sha256.Sum256(handle.Snapshot)
	return handle.ManifestSHA256 + ":" + hex.EncodeToString(sum[:])
}
