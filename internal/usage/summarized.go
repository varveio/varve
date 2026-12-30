// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"slices"
	"strings"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storagepath"
)

// Summarizer counts a Bucket inventory's objects by key prefix without
// handing each one on: swath's Page and Summarize over the same listing a
// Run's Objects scan.
type Summarizer interface {
	Pager
	Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error)
}

const (
	// summaryPageEntries is how many entries one Page of the scope asks
	// for while finding its children.
	summaryPageEntries = 1024

	// summaryEntryLimit bounds the entries directly in the scope, its
	// children and its direct objects, that a summarized report reads
	// one by one, and the targets it summarizes. A scope with more, or
	// more registered paths, is scanned.
	summaryEntryLimit = 16384
)

// SummaryTargetRows is the Run.SummaryTargetRows of a swath inventory.
// Summarize finds each target's rows by seeking its key, which costs about
// as much as a scan spends on 500 to 1,500 rows, and then counts each row
// in a small part of a scan's time, so a summary costs less than the scan
// only when the scope holds that many rows for each target; 2,048 is above
// every break-even measured on an inventory of five million objects.
const SummaryTargetRows = 2048

// summarizable reports whether a request reads nothing but the figures a
// Bucket inventory's Summarize gives: no panel, filter, deeper tree,
// collapse or Filesystem measure.
func summarizable(run Run, request Request) bool {
	return run.Summaries != nil && !request.FilesystemMeasures && !request.Components &&
		request.Parts == 0 && request.Filter.IsEmpty() && !request.Largest &&
		request.ChildDepth <= 1 && !request.CollapseSingleChild
}

// summarized computes request from Summarize's counts of the scope, each of
// its children and each registered path instead of a scan, filling the
// figures of a tally that the scan would have: the result is then put
// together as a scanned one is (tally.result). The scope is summarized
// first, alone, and its count of objects, the rows a scan would read,
// decides whether its children and registered paths are summarized in a
// second call: the scope must hold at least run.SummaryTargetRows rows for
// each target. That order also keeps a remote scope of many children to few
// requests: the first call reads the scope's keys in large reads, and the
// children are then listed from the reader's cache. Its folder markers take
// one more Summarize only when a child holds an object of 0 bytes
// (folderMarkers). ok is false, with no error, when the scan costs less or
// the counts cannot give the scan's figures: a scope with more than
// summaryEntryLimit entries directly in it or targets, or a sum that
// overflows.
//
// Summarize checks keys as the reader does, but not for a NUL byte, so a key
// the scan refuses for one is counted unless it, or the child prefix that
// holds it, is at the scope's level; and a modification time outside the
// years 1 to 9999, which the scan treats as unknown, is hidden from a
// folder's newest by a later one, where the scan leaves it unknown.
func summarized(ctx context.Context, run Run, request Request, records *registry) (Result, bool, error) {
	scope := []byte(request.Scope)
	below := registeredBelow(records, scope)
	if 1+below > summaryEntryLimit {
		return Result{}, false, nil
	}

	bounds := sizeBounds(request.ClassMinimums)
	options := listing.SummaryOptions{
		Kinds: []listing.Kind{listing.KindObject},
		Split: listing.Split{StorageClass: true, SizeBounds: bounds},
	}
	summaries, _, err := run.Summaries.Summarize(ctx, []listing.Target{{Key: scope, Subtree: true}}, options)
	if err != nil {
		return Result{}, false, err
	}
	rows := summaries[0].Totals.Entries
	if !cheaperThanScan(1+below, rows, run.SummaryTargetRows) {
		return Result{}, false, nil
	}

	children, ok, err := summaryChildren(ctx, run.Summaries, scope)
	if err != nil || !ok {
		return Result{}, false, err
	}
	if request.FolderLimit > 0 && request.holdsFolders() && len(children) > request.FolderLimit {
		return Result{}, false, ErrFolderLimit
	}

	targets := summaryTargets{index: map[summaryTarget]int{}}
	scopeAt := targets.add(listing.Target{Key: scope, Subtree: true})
	childAt := make([]int, len(children))
	for i, child := range children {
		childAt[i] = targets.add(listing.Target{Key: child, Subtree: true})
	}
	split := len(targets.list) // the targets whose classes are counted
	ownerAt := make([]int, len(records.rows)+1)
	for slot := 1; slot <= len(records.rows); slot++ {
		ownerAt[slot] = targets.registration(records, slot, scope)
	}
	if len(targets.list) > summaryEntryLimit || !cheaperThanScan(len(targets.list), rows, run.SummaryTargetRows) {
		return Result{}, false, nil
	}

	if len(targets.list) > 1 {
		rest, _, err := run.Summaries.Summarize(ctx, targets.list[1:], options)
		if err != nil {
			return Result{}, false, err
		}
		summaries = append(summaries, rest...)
	}

	counts := newTally(newScanPlan(run, request, records, request.Scope))
	measures := make([]classMeasures, len(summaries))
	for i := range summaries {
		if i >= split {
			// A registered path's own objects are counted by measure alone.
			if summaries[i].BytesOverflow {
				return Result{}, false, nil
			}
			measures[i].total = summaryMeasure(summaries[i].Totals)
			continue
		}
		if measures[i], ok = counts.classMeasures(summaries[i], bounds); !ok {
			return Result{}, false, nil
		}
	}

	var marked []listing.Target // the children that hold an object of 0 bytes
	for i, child := range children {
		if emptyObjects(summaries[childAt[i]]) > 0 {
			marked = append(marked, listing.Target{Key: child, Subtree: true})
		}
	}
	markers, err := folderMarkers(ctx, run.Summaries, scope, summaries[scopeAt].Self, marked)
	if err != nil {
		return Result{}, false, err
	}

	whole := measures[scopeAt]
	counts.scoped, counts.total = whole.total, whole.total
	counts.scopedMarkers, counts.totalMarkers = markers, markers
	counts.totalClasses = whole.split
	counts.direct, counts.directClasses = whole.total, slices.Clone(whole.split)
	for i, child := range children {
		at := childAt[i]
		folder := &folderCounts{Measure: measures[at].total, classes: measures[at].split}
		folder.exact = summaries[at].Self != nil
		if newest := summaries[at].Newest; newest != nil && datable(*newest) {
			folder.newest, folder.dated = newest.UnixMicro(), true
		} else {
			folder.undated = 1
		}
		if counts.plan.totalsOnly {
			// A read of the totals alone holds no folder, and counts one
			// of its own key alone as direct (soleMarkers).
			if folder.exact && folder.Objects == 1 {
				continue
			}
		} else {
			counts.children.folders[string(child[len(scope):])] = folder
		}
		counts.direct.remove(folder.Measure)
		counts.directClasses.remove(folder.classes)
	}

	// Each object has one owner slot, the nearest registered path at or
	// above it, and a slot's objects are those under its own path and
	// under none of its registered children's.
	owners := counts.owners
	owners[noRegistration] = whole.total
	for slot := 1; slot <= len(records.rows); slot++ {
		if ownerAt[slot] < 0 {
			continue
		}
		inclusive := measures[ownerAt[slot]].total
		owners[slot].merge(inclusive)
		owners[records.ownerAbove(slot)].remove(inclusive)
	}

	return counts.result(request, request.Scope), true, nil
}

// cheaperThanScan reports whether a Summarize of targets costs less than a
// scan of rows, by perTarget, the rows a scan reads in the time Summarize
// spends finding one target (SummaryTargetRows). A perTarget of 0 counts
// every summary cheaper.
func cheaperThanScan(targets int, rows, perTarget int64) bool {
	return rows/int64(targets) >= perTarget
}

// summaryChildren pages the scope's level for its child prefixes, as
// childName names them. ok is false when the level holds more than
// summaryEntryLimit entries.
func summaryChildren(ctx context.Context, summaries Summarizer, scope []byte) ([][]byte, bool, error) {
	var children [][]byte
	request := listing.PageRequest{Prefix: scope, Limit: summaryPageEntries}
	for entries := 0; ; {
		page, err := summaries.Page(ctx, request)
		if err != nil {
			return nil, false, err
		}
		if entries += len(page.Entries); entries > summaryEntryLimit {
			return nil, false, nil
		}
		for _, entry := range page.Entries {
			if entry.Kind == listing.KindPrefix {
				children = append(children, bytes.Clone(entry.Key))
			}
		}
		if page.Next == "" {
			return children, true, nil
		}
		request.Token = page.Next
	}
}

// summaryTargets is the targets of one Summarize call, each once.
type summaryTargets struct {
	list  []listing.Target
	index map[summaryTarget]int
}

type summaryTarget struct {
	key     string
	subtree bool
}

// add returns target's index, adding it unless it is there.
func (targets *summaryTargets) add(target listing.Target) int {
	key := summaryTarget{key: string(target.Key), subtree: target.Subtree}
	if at, ok := targets.index[key]; ok {
		return at
	}
	targets.index[key] = len(targets.list)
	targets.list = append(targets.list, target)

	return len(targets.list) - 1
}

// registration adds the target that counts slot's objects in scope
// (registrationTarget) and returns its index; -1 when the slot holds none
// of them.
func (targets *summaryTargets) registration(records *registry, slot int, scope []byte) int {
	target, ok := registrationTarget(records, slot, scope)
	if !ok {
		return -1
	}

	return targets.add(target)
}

// registrationTarget is the target that counts slot's objects in scope:
// its registered path's, or the scope's own when the path is a folder
// above it. ok is false when the slot holds none of them.
func registrationTarget(records *registry, slot int, scope []byte) (listing.Target, bool) {
	path := records.rows[slot-1].Path
	if records.slots[path] != slot || strings.IndexByte(path, 0) >= 0 {
		// A repeated path, whose last row is the one that owns, or one no
		// key the scan counts can name.
		return listing.Target{}, false
	}
	subtree := storagepath.IsKeyPrefix(path)
	switch {
	case bytes.HasPrefix([]byte(path), scope):
		return listing.Target{Key: []byte(path), Subtree: subtree}, true
	case subtree && bytes.HasPrefix(scope, []byte(path)):
		return listing.Target{Key: scope, Subtree: true}, true
	}

	return listing.Target{}, false
}

// registeredBelow is how many targets other than the scope's own the
// registered paths add, each once: those below the scope. A child's
// target is the same as a registered path's at the child, so a summary
// has at least this many targets beside the scope's.
func registeredBelow(records *registry, scope []byte) int {
	below := 0
	for slot := 1; slot <= len(records.rows); slot++ {
		if target, ok := registrationTarget(records, slot, scope); ok && !bytes.Equal(target.Key, scope) {
			below++
		}
	}

	return below
}

// ownerAbove is the slot of the nearest registered path strictly above
// slot's, by the rule slotOf assigns objects with: a mounted root's
// objects are taken from it too, though no registration above governs it.
func (records *registry) ownerAbove(slot int) int {
	return records.nearestAbove(records.rows[slot-1].Path)
}

// sizeBounds returns the size bounds a summary is split by, ascending and
// each once: 1, so that band 0 holds the objects of 0 bytes, which alone
// can be folder markers, and the positive class minimums, which tell an
// object below its class's minimum.
func sizeBounds(minimums map[string]int64) []int64 {
	bounds := []int64{1}
	for _, minimum := range minimums {
		if minimum > 1 {
			bounds = append(bounds, minimum)
		}
	}
	slices.Sort(bounds)

	return slices.Compact(bounds)
}

// emptyObjects is how many of a target's objects hold 0 bytes: those in
// band 0 of sizeBounds. An object with no size is in no band.
func emptyObjects(summary listing.TargetSummary) int64 {
	var objects int64
	for _, group := range summary.Groups {
		if group.SizeBand == 0 {
			objects += group.Entries
		}
	}

	return objects
}

// folderMarkers counts the folder markers (FolderMarker) at or under scope,
// as the scan does: self, the object at the scope's own key, when it is
// one, and those under marked, the children that hold an object of 0
// bytes, in one more Summarize that reads their keys. An object directly
// in the scope has no "/" after it and is none, and a child without an
// object of 0 bytes holds none, so a scope with no such object below its
// own key is answered without reading a key.
func folderMarkers(ctx context.Context, summaries Summarizer, scope []byte, self *listing.Entry, marked []listing.Target) (int64, error) {
	var markers int64
	if self != nil && self.Kind == listing.KindObject && self.Size != nil && FolderMarker(scope, *self.Size) {
		markers++
	}
	if len(marked) == 0 {
		return markers, nil
	}

	options := listing.SummaryOptions{Kinds: []listing.Kind{listing.KindObject}, OmitNewest: true, CountFolderMarkers: true}
	counted, _, err := summaries.Summarize(ctx, marked, options)
	if err != nil {
		return 0, err
	}
	for _, child := range counted {
		markers += child.FolderMarkers
	}

	return markers, nil
}

// classMeasures is one target's counts: its total, and its split by the
// tally's storage classes.
type classMeasures struct {
	total Measure
	split classSplit
}

// classMeasures converts a target's groups, split by storage class and by
// the size bounds of sizeBounds, into the tally's figures: a class with no
// name is the class "", as the scan counts it, and an object below its
// class's minimum bills the minimum. A class's minimum is one of the bounds
// or below 1, so no band holds sizes on both sides of it. ok is false when
// a sum overflowed.
func (counts *tally) classMeasures(summary listing.TargetSummary, bounds []int64) (classMeasures, bool) {
	var measures classMeasures
	if summary.BytesOverflow {
		return measures, false
	}
	measures.total = summaryMeasure(summary.Totals)
	for _, group := range summary.Groups {
		if group.BytesOverflow {
			return measures, false
		}
		var name []byte
		if group.StorageClass != nil {
			name = []byte(*group.StorageClass)
		}
		class := counts.classes.of(name)
		measures.split.grow(class.index + 1)
		split := &measures.split[class.index]
		measure := summaryMeasure(group.Totals)
		split.Measure.merge(measure)
		if group.SizeBand >= 0 && group.SizeBand < len(bounds) && bounds[group.SizeBand] <= class.minimum {
			// Every size in the band is below the class's minimum, one
			// of the bounds.
			sized := measure.Objects - measure.Unsized
			split.billable += class.minimum * sized
			split.atMinimum += sized
			continue
		}
		split.billable += measure.Bytes
	}

	return measures, true
}

// summaryMeasure is a Bucket's Measure of totals: the known sizes, and the
// objects with none in Unsized.
func summaryMeasure(totals listing.Totals) Measure {
	measure := Measure{Objects: totals.Entries, Unsized: totals.SizeMissing}
	if totals.KnownBytes != nil {
		measure.Bytes = *totals.KnownBytes
	}

	return measure
}

func (measure *classMeasure) remove(other classMeasure) {
	measure.Measure.remove(other.Measure)
	measure.billable -= other.billable
	measure.atMinimum -= other.atMinimum
}

// remove takes other, at the same indexes, out of split.
func (split *classSplit) remove(other classSplit) {
	split.grow(len(other))
	for index, measure := range other {
		(*split)[index].remove(measure)
	}
}
