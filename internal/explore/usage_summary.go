// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// Summary is the usage report of one folder or key prefix. Subtree counts
// every file at or under the path, FolderMarkers the folder markers among
// them (usage.FolderMarker), Direct counts the files whose parent is
// the path, and each registration's Own counts the files for which it is
// the nearest registered path. ObservedAt dates the end of the listing.
// Kind and Entry describe the path itself. InventoryID is nil for a live read.
type Summary struct {
	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	// NestedMountCount counts verified boundaries when reported by the scan.
	NestedMountCount *int64

	// ShownOnDisk says that the figure a measure is shown by is its space on
	// disk, as on a machine's Filesystem; it is its length otherwise.
	ShownOnDisk bool

	// AboveScope marks figures that only describe the imported part of the path.
	AboveScope bool

	Path        string
	Kind        *EntryKind
	Entry       *EntryExact
	Issue       *storage.EntryIssue
	InventoryID *extid.Payload
	ObservedAt  time.Time
	// FromReport says the figures come from a store's own report, and so are
	// current through an earlier time than ObservedAt (storage.CurrentThrough).
	FromReport             bool
	Truncated              bool
	UnreadEntries          int64
	Subtree                storage.SummaryMeasure
	FolderMarkers          int64
	Cost                   *objprice.Estimate
	ObjectsAtMinimum       int64
	DirectCost             *objprice.Estimate
	DirectObjectsAtMinimum int64
	Pricing                *objprice.Prices
	Classes                []SummaryClass
	Direct                 storage.SummaryMeasure
	Children               []SummaryChild
	Registered             []SummaryRegistered
	Unregistered           storage.SummaryMeasure

	// RowObservedAt dates the oldest read that answers the selected row.
	RowObservedAt *time.Time

	// Largest is nil unless UsageQuery.Largest asked for it (summaryLargest).
	Largest []SummaryLargest

	// Panels are the panels UsageQuery asked for, from the same read.
	Panels UsagePanels

	// Missing are the panels UsageQuery asked for that the answer leaves
	// out, and MissingPanelPath says it leaves out the panel path: an
	// answer from stored totals of a path above ScanFileLimit
	// (storedUsage).
	Missing          usage.Parts
	MissingPanelPath bool

	// ChildrenLeftOut is the child folders Children does not list, nil
	// when it lists every one: an answer from stored totals lists the
	// largest of them (usage.FromStored).
	ChildrenLeftOut *SummaryLeftOut

	// Undivided says the answer counts the path whole, from the entry the
	// profile above it has for it (usage.FromStoredChild): Direct and
	// Children are empty, as they are not known.
	Undivided bool
}

// SummaryLeftOut is the folders a list leaves out: how many, and every
// file under them.
type SummaryLeftOut struct {
	Folders int64
	Subtree storage.SummaryMeasure
}

// SummaryChild is one folder or key prefix in the requested tree.
type SummaryChild struct {
	Path             string
	Kind             EntryKind
	Subtree          storage.SummaryMeasure
	Cost             *objprice.Estimate
	ObjectsAtMinimum int64
	Issue            *storage.EntryIssue
	Children         []SummaryChild

	// ObservedAt dates the oldest read that answers this row.
	ObservedAt *time.Time
}

// SummaryClass measures and prices the objects of one storage class.
type SummaryClass struct {
	Class            string
	Subtree          storage.SummaryMeasure
	Cost             objprice.Estimate
	ObjectsAtMinimum int64
}

// SummaryRegistered is one registered path at or under a summary's path.
type SummaryRegistered struct {
	Path        string
	Description *string
	Own         storage.SummaryMeasure
	Subtree     storage.SummaryMeasure
}

// Summarize reads the usage report of a folder or key prefix from the inventory
// in use, with children down to query.Depth levels under the path, and the
// panels and filters query asks for in the same read. It never reads the
// storage: with no inventory in use it is INVENTORY_REQUIRED.
// The inventory ID and the end of its listing come from the selected handle.
// Coverage comes from the inventory record at the version that handle names.
//
// The figures and the coverage are of that one version. The handle, the
// record, the listing and a Bucket's stored totals are read apart. Where one
// of them is of another version, or another inventory, the report is read
// again (summarizeOneVersion).
func (s *Service) Summarize(ctx context.Context, id extid.StorageID, path string, query UsageQuery) (Summary, error) {
	return summarizeOneVersion(func() (Summary, error) {
		return s.summarize(ctx, id, path, query, usageSource{})
	})
}

// summarizeAttempts bounds how many times a report whose inventory in use
// keeps changing under it is read.
const summarizeAttempts = 3

// summarizeOneVersion is the report that summarize reads, read again from
// the start while it is ErrInventoryMoved, up to summarizeAttempts times.
func summarizeOneVersion[T any](summarize func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		summary, err := summarize()
		if !errors.Is(err, ErrInventoryMoved) {
			return summary, err
		}
		if attempt == summarizeAttempts {
			var none T
			return none, apierr.New(apierr.CodeUnavailable, "the inventory in use changed while its usage was read; try again", nil)
		}
	}
}

// SummarizeLive reads a Filesystem or Bucket without publishing its figures.
func (s *Service) SummarizeLive(ctx context.Context, id extid.StorageID, path string, query UsageQuery, budget time.Duration, anonymous bool) (Summary, error) {
	return s.summarize(ctx, id, path, query, usageSource{live: true, budget: budget, anonymous: anonymous})
}

type usageSource struct {
	live, anonymous bool
	budget          time.Duration
	transient       *storage.BucketRecord
}

func (s *Service) summarize(ctx context.Context, id extid.StorageID, path string, query UsageQuery, selected usageSource) (Summary, error) {
	live, budget := selected.live, selected.budget
	if err := storage.ValidatePath(id, path); err != nil {
		return Summary{}, invalidEntriesPath(path)
	}
	object := storagepath.IsBucketObject(id.Type, path)
	if object && (query.panels() || query.AnyPart) {
		return Summary{}, invalidEntriesPath(path)
	}
	var handle *storage.InventoryHandleRecord
	var coverage storage.InventoryCoverage
	var child string
	var err error
	var root *os.File
	if live {
		handle = &storage.InventoryHandleRecord{}
	}
	if live && id.Type == extid.Filesystem {
		root, _, err = s.openLiveFilesystem(ctx, id)
		if err != nil {
			return Summary{}, err
		}
		defer root.Close()
	} else if !live {
		var recorded *storage.InventoryResult
		handle, recorded, err = s.inventoryVersion(ctx, id)
		if err != nil {
			return Summary{}, storage.MapStorageNotFound(id, err)
		}
		if handle == nil {
			return Summary{}, storage.InventoryRequired(id.Owner(), storage.ReasonNoInventory, "no inventory is in use for this storage")
		}

		if recorded != nil {
			coverage = recorded.Coverage
		}
		child, err = storage.InventoryScopeChild(id, *handle, path)
		if err != nil {
			return Summary{}, err
		}
	}

	filesystem := id.Type == extid.Filesystem
	var fsRecord storage.FilesystemRecord
	var remoteFilesystem bool
	if filesystem && !live {
		fsRecord, err = s.entriesFilesystem(ctx, id)
		if err != nil {
			return Summary{}, err
		}
		remoteFilesystem = fsRecord.IsRemote()
	}
	var bucket storage.BucketRecord
	var cost *storageCost
	if !filesystem {
		if selected.transient != nil {
			bucket, budget = s.publicPricingBucket(ctx, *selected.transient, budget)
		} else {
			bucket, err = s.entriesBucket(ctx, id)
			if err != nil {
				return Summary{}, err
			}
			if !live {
				bucket.HierarchicalNamespace = handle.HierarchicalNamespace // of the listing read
			}
		}
		if live {
			if err := s.checkLiveBucket(id, bucket); err != nil {
				return Summary{}, err
			}
		}
		prices, err := storage.BucketPrices(bucket)
		if err != nil {
			return Summary{}, apierr.Wrap(apierr.CodeUnavailable, "storage usage report could not read its rate card", nil, err)
		}
		cost = &storageCost{prices: prices}
	}

	input := usage.Request{Scope: path}
	if selected.transient == nil && !object {
		input, err = s.usageInput(id, path)
		if err != nil {
			return Summary{}, err
		}
		// A Bucket's report from its inventory reads the registered paths
		// with its stored totals (storedUsage), and these only where it
		// reads the listing in their place.
		if live || filesystem {
			input.Registrations, err = s.usageRegistrations(ctx, id, path, query.panels())
			if err != nil {
				return Summary{}, err
			}
		}
	}
	query.apply(&input, path)
	if query.panels() {
		input.Reference = handle.FinishedAt()
	}
	limits := s.usageLimits()
	input.FolderLimit = limits.Folders
	depth := query.Depth
	input.FilesystemMeasures = filesystem && !remoteFilesystem
	input.Ranking = usage.RankByBytes
	if filesystem && !remoteFilesystem {
		input.Ranking = usage.RankByAllocation
	} else if !filesystem {
		input.ClassMinimums = cost.prices.ClassMinimums()
	}
	request := StorageUsageRequest{ID: id, Usage: input, Handle: handle}
	var result usage.Result
	var run usage.Run
	var facts LiveRead
	var stored *storedAnswer
	var largestOnly int
	if live && !filesystem {
		source, readErr := s.bucketWalkSource()
		if readErr != nil {
			return Summary{}, readErr
		}
		bucket.Anonymous = bucket.Anonymous || selected.anonymous
		input.CollapseSingleChild = false
		result, facts, err = source.LiveBucketUsage(ctx, bucket, id, path, input, budget)
		handle.ListingFinishedAt = &facts.Finished
		if facts.HierarchicalNamespace != nil {
			// The walk says which of Azure's lists applies, which has no class minimum.
			bucket.HierarchicalNamespace = facts.HierarchicalNamespace
			prices, priceErr := storage.BucketPrices(bucket)
			if priceErr != nil {
				return Summary{}, apierr.Wrap(apierr.CodeUnavailable, "storage usage report could not read its rate card", nil, priceErr)
			}
			cost = &storageCost{prices: prices}
		}
	} else if live {
		if s.usages == nil {
			return Summary{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
		}
		input.CollapseSingleChild = false
		result, facts, err = s.usages.LiveUsage(ctx, root, id, path, input, budget)
		err = liveFolderError(path, err)
		handle.ListingFinishedAt = &facts.Finished
	} else if filesystem {
		result, run, err = s.usages.FilesystemUsage(ctx, fsRecord, request)
	} else if object {
		if s.usages == nil {
			return Summary{}, apierr.New(apierr.CodeUnavailable, "storage usage report producer is unavailable", nil)
		}
		var found InventoryObject
		found, err = s.usages.InventoryBucketObject(ctx, id, bucket, path, *handle)
		facts.Entry, facts.ObjectClass = found.Exact, found.Class
		run.UnreadEntries = found.UnreadEntries
		if found.Exact != nil {
			facts.Kind = new(EntryKindObject)
		}
	} else if selected.transient == nil {
		stored, largestOnly, err = s.storedUsage(ctx, id, bucket, path, input, query, *handle)
	}
	if err == nil && stored != nil && !stored.unlessRead {
		result, run.UnreadEntries = stored.result, stored.unread
	} else if err == nil && !live && !filesystem && !object {
		if selected.transient == nil {
			input.Registrations, err = s.usageRegistrations(ctx, id, path, query.panels())
			if !query.panels() {
				input.Registrations = registrationsAtOrUnder(input.Registrations, input.Scope, path)
			}
			request.Usage.Registrations = input.Registrations
		}
		if err == nil {
			result, run, err = s.usages.BucketUsage(ctx, bucket, request)
		}
		if stored != nil && errors.Is(err, usage.ErrFolderLimit) {
			result, run.UnreadEntries, err = stored.result, stored.unread, nil
		} else {
			stored = nil
		}
	}
	if errors.Is(err, usage.ErrFolderLimit) && ctx.Err() == nil {
		return Summary{}, usageFolderLimit(id, path, limits, largestOnly)
	}
	if err != nil {
		return Summary{}, err
	}
	if object {
		result.Classes = objectUsageClasses(facts.Entry, facts.ObjectClass, input.ClassMinimums)
	}
	// The panels read the child folders for hints alone: no other copy
	// of them is kept while the answer is written.
	panelDepth := 0
	if query.Parts&usage.PartHints != 0 {
		panelDepth = 1
	}
	panels := UsagePanels{Result: summaryTree(result, panelDepth, filesystem)}
	tree, heaviest := result.Children, result.Heaviest
	if requested := result.RequestedTree; requested != nil {
		result.Scope = input.Scope
		result.Direct = requested.Direct
		result.DirectClasses = requested.DirectClasses
		result.Children = requested.Children
		tree, heaviest = requested.Children, requested.Heaviest
	}
	result = summaryTree(result, depth, filesystem)

	summary := inventorySummary(path, handle, result, filesystem)
	summary.ShownOnDisk = input.FilesystemMeasures
	summary.Kind, summary.Entry, summary.Issue = facts.Kind, facts.Entry, facts.Issue
	if live {
		markUnreadChildren(summary.Children, facts.UnreadPlaces)
		summary.UnreadEntries = facts.Unread
		summary.Truncated = facts.Stopped || facts.Omitted || facts.Unread > 0
		if !facts.Stopped && !facts.Omitted && facts.Unread > 0 {
			summary.UnreadEntriesOnly = &facts.Unread
		}
	} else {
		summary.setCoverage(handle, run.UnreadEntries, coverage)
		summary.setScopeCoverage(handle, run.ScopeUnreadEntries, coverage)
	}
	if result.UncertainBoundary || result.UncountedEntries > 0 {
		summary.Truncated, summary.UnreadEntriesOnly = true, nil
	}
	if child != "" || filesystem && path == handle.ScopePrefix && path != "" {
		kind := EntryKindDirectory
		if !filesystem {
			kind = EntryKindPrefix
		}
		summary.Kind = &kind
	} else if !live && !object {
		summary.Kind, summary.Entry, summary.Issue, err = s.usageTargetIssue(ctx, id, path, *handle, summary.Subtree)
		if err != nil {
			return Summary{}, err
		}
	}
	if summary.Issue != nil && *summary.Issue != storage.EntryIssueNestedMount {
		summary.Truncated, summary.UnreadEntriesOnly = true, nil
	}
	if filesystem && !remoteFilesystem && child == "" && !summary.Truncated && summary.NestedMountCount == nil {
		summary.NestedMountCount = new(int64)
	}
	scoped := result.Scoped
	summary.FolderMarkers = result.ScopedMarkers
	if !query.Filter.IsEmpty() {
		scoped = result.Total
		summary.Subtree = filePatternMeasure(scoped, filesystem)
		summary.FolderMarkers = result.TotalMarkers
	}
	if filesystem {
		panels.Space = handle.Space
	}
	if cost != nil {
		if err := cost.addSummary(&summary, result); err != nil {
			return Summary{}, err
		}
	}
	if err := panels.addTags(cost, filesystem); err != nil {
		return Summary{}, err
	}
	summary.Panels = panels
	if query.Largest {
		summary.Largest, err = summaryLargest(summary, scoped, heaviest, tree, input, cost)
		if err != nil {
			return Summary{}, err
		}
	}
	if stored != nil {
		summary.Missing, summary.MissingPanelPath = stored.missing, stored.missingPanelPath
		summary.Undivided = result.Undivided
		if depth > 0 && result.OtherChildren > 0 {
			summary.ChildrenLeftOut = &SummaryLeftOut{Folders: int64(result.OtherChildren), Subtree: filePatternMeasure(result.Other, false)}
		}
	}

	if child != "" {
		summary.AboveScope = true
		summary.Truncated = true
		summary.UnreadEntriesOnly = nil
		if depth > 0 && len(summary.Children) == 0 {
			summary.Children = []SummaryChild{{Path: child, Kind: *summary.Kind, Subtree: summary.Subtree, ObservedAt: summary.RowObservedAt}}
		}
	}

	return summary, nil
}

// objectUsageClasses prices an exact-key lookup from its own size and class.
func objectUsageClasses(entry *EntryExact, class string, minimums map[string]int64) []usage.ClassGroup {
	if entry == nil {
		return nil
	}
	group := usage.ClassGroup{Group: usage.Group{Label: class, Measure: usage.Measure{Objects: 1}}}
	if entry.SizeBytes == nil {
		group.Unsized = 1
	} else {
		group.Bytes = *entry.SizeBytes
		group.Billable = max(group.Bytes, minimums[class])
		if group.Bytes < group.Billable {
			group.AtMinimum = 1
		}
	}
	return []usage.ClassGroup{group}
}

// InventoryObject is what an inventory has at one exact Bucket key: Exact
// is the object, nil when it has no object at that key. Class is the
// storage class, empty when unknown. UnreadEntries counts how many entries
// its listing could not read.
type InventoryObject struct {
	Class         string
	Exact         *EntryExact
	UnreadEntries int64
}

// setCoverage gives summary the coverage of the inventory read: truncated
// when its listing left entries unread or its record's coverage is not
// full.
func (summary *Summary) setCoverage(handle *storage.InventoryHandleRecord, unread int64, coverage storage.InventoryCoverage) {
	summary.UnreadEntries = unread
	if handle.UnreadEntriesOnly != nil && *handle.UnreadEntriesOnly == unread {
		summary.UnreadEntriesOnly = handle.UnreadEntriesOnly
	}
	summary.Truncated = unread > 0 || coverage != storage.InventoryCoverageFull
}

// setScopeCoverage narrows the coverage setCoverage gave to the scope
// asked for when the inventory's only shortfall is its unread entries
// (InventoryHandleRecord.UnreadEntriesOnly) and it records the place of
// each that bears on the scope (scoped): the summary counts those, and is
// complete when none does.
func (summary *Summary) setScopeCoverage(handle *storage.InventoryHandleRecord, scoped *int64, coverage storage.InventoryCoverage) {
	if scoped == nil || handle.UnreadEntriesOnly == nil || coverage == storage.InventoryCoverageFull {
		return
	}
	summary.UnreadEntries = *scoped
	summary.Truncated = *scoped > 0
	summary.UnreadEntriesOnly = nil
	if *scoped > 0 {
		summary.UnreadEntriesOnly = scoped
	}
}

func summaryTree(result usage.Result, depth int, filesystem bool) usage.Result {
	if !filesystem {
		for _, folder := range result.Children {
			if folder.SoleObject() {
				result.DirectClasses = append(result.DirectClasses, folder.Classes...)
			}
		}
		result.Direct = usage.BucketDirect(result.Direct, result.Children)
		result.Children = bucketPrefixes(result.Children, depth)
		return result
	}
	result.Children = childrenToDepth(result.Children, depth)
	return result
}

// childrenToDepth is folders down to depth levels: none at 0. Under
// usage report.Request.Largest the engine gives every level.
func childrenToDepth(folders []usage.Folder, depth int) []usage.Folder {
	if depth == 0 {
		return nil
	}

	kept := slices.Clone(folders)
	for index := range kept {
		kept[index].Children = childrenToDepth(kept[index].Children, depth-1)
	}

	return kept
}

// bucketPrefixes is a Bucket's folders down to depth levels, as
// childrenToDepth, without, at every level, each usage.Folder.SoleObject,
// as a refresh of its key says. One deeper than the scope stays counted
// in its parent's subtree.
func bucketPrefixes(folders []usage.Folder, depth int) []usage.Folder {
	if depth == 0 {
		return nil
	}

	kept := make([]usage.Folder, 0, len(folders))
	for _, folder := range folders {
		if folder.SoleObject() {
			continue
		}
		folder.Children = bucketPrefixes(folder.Children, depth-1)
		kept = append(kept, folder)
	}

	return kept
}

// registrationsAtOrUnder keeps the selected path and its descendants so
// an ancestor outside the scope cannot claim its unregistered files.
func registrationsAtOrUnder(registrations []storage.Registration, prefix, path string) []storage.Registration {
	kept := make([]storage.Registration, 0, len(registrations))
	for _, registration := range registrations {
		if registration.Path == path || strings.HasPrefix(registration.Path, prefix) {
			kept = append(kept, registration)
		}
	}

	return kept
}

// inventorySummary is the engine's result in the contract's words. A child
// prefix that is also an object ("a/" beside "a/b") is object_and_prefix,
// the object counted once in its subtree.
func inventorySummary(path string, handle *storage.InventoryHandleRecord, result usage.Result, filesystem bool) Summary {
	summary := Summary{
		Path:          path,
		InventoryID:   handle.InventoryID,
		ObservedAt:    handle.FinishedAt(),
		FromReport:    handle.FromReport,
		RowObservedAt: result.RowObservedAt,
		Subtree:       filePatternMeasure(result.Scoped, filesystem),
		Direct:        filePatternMeasure(result.Direct, filesystem),
		Children:      summaryChildren(result.Children, result.Scope, filesystem),
		Registered:    make([]SummaryRegistered, 0, len(result.Registered)),
		Unregistered:  filePatternMeasure(result.Unregistered, filesystem),
	}
	if result.NestedMountCount > 0 {
		summary.NestedMountCount = new(result.NestedMountCount)
	}
	for _, registered := range result.Registered {
		summary.Registered = append(summary.Registered, SummaryRegistered{
			Path:        registered.Path,
			Description: optionalText(registered.Description),
			Own:         filePatternMeasure(registered.Own, filesystem),
			Subtree:     filePatternMeasure(registered.Inclusive, filesystem),
		})
	}

	return summary
}

func filePatternMeasure(m usage.Measure, filesystem bool) storage.SummaryMeasure {
	result := storage.SummaryMeasure{Files: m.Objects, SizeBytes: m.Bytes, UnsizedFiles: m.Unsized}
	if filesystem {
		result.UnmeasuredEntries = m.Allocation.Missing
		if m.Allocation.Recorded() {
			result.AllocatedBytes = &m.Allocation.Bytes
		}
	}
	return result
}

func summaryChildren(folders []usage.Folder, scope string, filesystem bool) []SummaryChild {
	children := make([]SummaryChild, 0, len(folders))
	for _, folder := range folders {
		kind := EntryKindPrefix
		path := scope + folder.Label
		if filesystem {
			kind = EntryKindDirectory
			path = strings.TrimSuffix(path, "/")
		} else if folder.Exact {
			kind = EntryKindObjectAndPrefix
		}
		children = append(children, SummaryChild{
			Path:       path,
			Kind:       kind,
			Subtree:    filePatternMeasure(folder.Measure, filesystem),
			Children:   summaryChildren(folder.Children, scope, filesystem),
			Issue:      summaryChildIssue(folder.Issue),
			ObservedAt: folder.ObservedAt,
		})
	}
	return children
}

// markUnreadChildren gives each child that is itself a place the read
// could not read (places, by path) the issue of its class, when it has
// none: its subtree counts nothing under it, and its 0 is no size. A
// child that holds such a place deeper down keeps no issue.
func markUnreadChildren(children []SummaryChild, places map[string]storage.EntryIssue) {
	if len(places) == 0 {
		return
	}
	for index := range children {
		child := &children[index]
		if issue, ok := places[child.Path]; ok && child.Issue == nil {
			child.Issue = &issue
		}
		markUnreadChildren(child.Children, places)
	}
}

func summaryChildIssue(issue usage.FolderIssue) *storage.EntryIssue {
	switch issue {
	case usage.FolderUnread:
		return new(storage.EntryIssueError)
	case usage.FolderNestedMount:
		return new(storage.EntryIssueNestedMount)
	default:
		return nil
	}
}

// addSummary attaches costs to the v1 usage report's subtree, children and classes.
func (cost *storageCost) addSummary(summary *Summary, result usage.Result) error {
	overflow := false
	estimate := func(classes []usage.ClassGroup) (*objprice.Estimate, int64) {
		sum, minimum := cost.sumClasses(classes)
		overflow = overflow || sum.Overflow
		return &sum, minimum
	}

	summary.Pricing = cost.prices
	summary.Cost, summary.ObjectsAtMinimum = estimate(result.Classes)
	summary.DirectCost, summary.DirectObjectsAtMinimum = estimate(result.DirectClasses)
	addSummaryChildCosts(summary.Children, result.Children, estimate)
	if overflow {
		return apierr.New(apierr.CodeUnavailable, "storage usage report cost estimate overflowed", nil)
	}

	for _, class := range result.Classes {
		value, minimum := cost.sumClasses([]usage.ClassGroup{class})
		if value.Overflow {
			return apierr.New(apierr.CodeUnavailable, "storage usage report cost estimate overflowed", nil)
		}
		summary.Classes = append(summary.Classes, SummaryClass{
			Class:   class.Label,
			Subtree: storage.SummaryMeasure{Files: class.Objects, SizeBytes: class.Bytes, UnsizedFiles: class.Unsized},
			Cost:    value, ObjectsAtMinimum: minimum,
		})
	}
	return nil
}

// addSummaryChildCosts walks the same tree order as summaryChildren.
func addSummaryChildCosts(children []SummaryChild, folders []usage.Folder, estimate func([]usage.ClassGroup) (*objprice.Estimate, int64)) {
	for i, folder := range folders {
		children[i].Cost, children[i].ObjectsAtMinimum = estimate(folder.Classes)
		addSummaryChildCosts(children[i].Children, folder.Children, estimate)
	}
}

// SummaryLargest is one item of Summary.Largest: the summary's path, or a
// folder or key prefix, a file or an object under it. Entries is how many
// entries are directly in it, 0 for a file or an object; Newest is the
// newest modification time of the files Subtree counts, nil when the
// listing cannot give it; Cost is nil for a Filesystem.
type SummaryLargest struct {
	Path             string
	Kind             EntryKind
	Subtree          storage.SummaryMeasure
	Entries          int64
	Newest           *time.Time
	Cost             *objprice.Estimate
	ObjectsAtMinimum int64
	Registered       bool

	// ObservedAt dates the oldest read that answers this item.
	ObservedAt *time.Time
}

// summaryLargest is the list the adaptive view of du is drawn from: the
// summary's path, when it is a folder or a key prefix, then every folder,
// key prefix, file and object under it that holds more than nothing and
// at least 1/200 of scoped, the path's own measure, largest first and
// then by path. The bytes are those input.Ranking weighs: a Filesystem's
// known space on disk (an entry whose space on disk is unknown adds
// nothing to it), a Bucket's sizes. A folder under that share holds
// nothing that reaches it, so the walk descends only into the folders it
// keeps. A path that is not UTF-8, and so everything under it, is no
// item. cost prices a Bucket's items and is nil for a Filesystem.
func summaryLargest(summary Summary, scoped usage.Measure, heaviest *usage.Heaviest, tree []usage.Folder, input usage.Request, cost *storageCost) ([]SummaryLargest, error) {
	items := []SummaryLargest{}
	if summary.Kind == nil || (*summary.Kind != EntryKindDirectory && *summary.Kind != EntryKindPrefix) {
		return items, nil
	}
	if heaviest == nil {
		return nil, apierr.New(apierr.CodeUnavailable, "storage usage report did not count its largest entries", nil)
	}

	registered := make(map[string]bool, len(input.Registrations))
	for _, registration := range input.Registrations {
		registered[registration.Path] = true
	}
	filesystem := input.Components
	total := input.Ranking.Bytes(scoped)
	list := largestList{floor: usage.LargestFloor(total), ranking: input.Ranking, registered: registered, cost: cost, filesystem: filesystem}
	items = append(items, SummaryLargest{
		Path:             summary.Path,
		Kind:             *summary.Kind,
		Subtree:          summary.Subtree,
		Entries:          heaviest.Entries,
		Newest:           heaviest.Newest,
		Cost:             summary.Cost,
		ObjectsAtMinimum: summary.ObjectsAtMinimum,
		Registered:       registered[summary.Path],
		ObservedAt:       summary.RowObservedAt,
	})
	if total <= 0 {
		return items, nil
	}

	list.addFolders(input.Scope, tree)
	for _, file := range heaviest.Files {
		list.addFile(file)
	}
	if list.overflow {
		return nil, apierr.New(apierr.CodeUnavailable, "storage usage report cost estimate overflowed", nil)
	}

	slices.SortStableFunc(list.items, func(left, right rankedLargest) int {
		return cmp.Or(cmp.Compare(right.rank, left.rank), strings.Compare(left.item.Path, right.item.Path))
	})
	for _, ranked := range list.items {
		items = append(items, ranked.item)
	}

	return items, nil
}

// largestList gathers the items under a summary's path whose bytes, as
// ranking weighs them, reach floor.
type largestList struct {
	floor      int64
	ranking    usage.Ranking
	registered map[string]bool
	cost       *storageCost
	filesystem bool
	items      []rankedLargest
	overflow   bool
}

// rankedLargest is an item of largestList with the bytes it is ordered by.
type rankedLargest struct {
	item SummaryLargest
	rank int64
}

func (list *largestList) addFolders(scope string, folders []usage.Folder) {
	for _, folder := range folders {
		rank := list.ranking.Bytes(folder.Measure)
		if rank < list.floor {
			continue
		}
		path := scope + folder.Label
		if !utf8.ValidString(path) {
			continue
		}

		kind := EntryKindPrefix
		entries := folder.Entries
		switch {
		case list.filesystem:
			kind = EntryKindDirectory
			path = strings.TrimSuffix(path, "/")
		case folder.SoleObject():
			kind, entries = EntryKindObject, 0
		case folder.Exact:
			kind = EntryKindObjectAndPrefix
		}
		estimate, minimum := list.price(folder.Classes)
		list.items = append(list.items, rankedLargest{rank: rank, item: SummaryLargest{
			Path:             path,
			Kind:             kind,
			Subtree:          filePatternMeasure(folder.Measure, list.filesystem),
			Entries:          entries,
			Newest:           folder.Newest,
			Cost:             estimate,
			ObjectsAtMinimum: minimum,
			Registered:       list.registered[path],
			ObservedAt:       folder.ObservedAt,
		}})
		list.addFolders(scope, folder.Children)
	}
}

func (list *largestList) addFile(file usage.HeavyFile) {
	measure := usage.Measure{Objects: 1, Bytes: file.Size, Allocation: file.Allocation}
	rank := list.ranking.Bytes(measure)
	if rank <= 0 || rank < list.floor || !utf8.ValidString(file.Key) {
		return
	}

	kind := EntryKindObject
	if list.filesystem {
		kind = EntryKindFile
	}
	estimate, minimum := list.price(file.Classes)
	list.items = append(list.items, rankedLargest{rank: rank, item: SummaryLargest{
		Path:             file.Key,
		Kind:             kind,
		Subtree:          filePatternMeasure(measure, list.filesystem),
		Newest:           file.Modified,
		Cost:             estimate,
		ObjectsAtMinimum: minimum,
		Registered:       list.registered[file.Key],
		ObservedAt:       file.ObservedAt,
	}})
}

// price is what classes cost a month, nil for a Filesystem.
func (list *largestList) price(classes []usage.ClassGroup) (*objprice.Estimate, int64) {
	if list.cost == nil {
		return nil, 0
	}

	sum, minimum := list.cost.sumClasses(classes)
	list.overflow = list.overflow || sum.Overflow
	return &sum, minimum
}
