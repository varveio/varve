// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// folderLimit bounds one worker's inspection-only folders.
	folderLimit = 1 << 17

	inspectionRows = 8

	quietDays = 30

	smallFileObjects = 100
	smallFileAverage = 64 << 10
)

// folderCounts accumulates one folder. Folders requested as children also
// count their storage classes.
type folderCounts struct {
	Measure

	// newest is in Unix microseconds, and dated says whether it is set;
	// undated counts the names without a time, which make it unknown.
	newest  int64
	dated   bool
	undated int64

	undescribed Measure
	classes     classSplit

	// nonFiles is the part of Measure that addSpace adds (Folder.NonFiles).
	nonFiles Measure

	// exact says an object has exactly the folder's key (Folder.Exact).
	exact bool

	issue FolderIssue

	// leaves counts, under Request.Largest, the entries whose parent is the
	// folder and that are not folders themselves.
	leaves int64
}

// folderShare is what one entry adds to a folder: its size, counted when
// the folder has yet to count it, and undescribed when its undescribed
// objects have yet to (tally.folderShare).
type folderShare struct {
	allocation  Allocation
	size        int64
	counted     bool
	undescribed bool
}

// add counts one name of a file. A name without a time makes the
// folder's newest time unknown even when another name of the same file is
// the one counted, as a refresh's tally counts missing times by name.
func (counts *folderCounts) add(item object, share folderShare) {
	if share.undescribed {
		counts.undescribed.merge(item.measure(1))
	}
	if !item.dated {
		counts.undated++
	}
	if !share.counted {
		return
	}

	counts.Measure.merge(item.measure(1))
	if item.dated && (!counts.dated || item.modified > counts.newest) {
		counts.newest = item.modified
		counts.dated = true
	}
}

// addSpace adds a directory's, symlink's or other entry's own blocks.
func (counts *folderCounts) addSpace(share folderShare) {
	space := Measure{Bytes: share.size, Allocation: share.allocation}
	if share.undescribed {
		counts.undescribed.merge(space)
	}
	if share.counted {
		counts.Measure.merge(space)
		counts.nonFiles.merge(space)
	}
}

// merge adds other, whose classes are at the indexes remap maps.
func (counts *folderCounts) merge(other *folderCounts, remap []int) {
	counts.Measure.merge(other.Measure)
	counts.nonFiles.merge(other.nonFiles)
	counts.classes.merge(other.classes, remap)
	if other.dated && (!counts.dated || other.newest > counts.newest) {
		counts.newest = other.newest
		counts.dated = true
	}
	counts.undated += other.undated
	counts.undescribed.merge(other.undescribed)
	counts.exact = counts.exact || other.exact
	counts.issue = max(counts.issue, other.issue)
	counts.leaves += other.leaves
}

// newestKnown reports whether the folder's newest time is known: some file
// has a time and none lacks one, as a refresh's aggregate time.
func (counts *folderCounts) newestKnown() bool {
	return counts.dated && counts.undated == 0
}

func (counts *folderCounts) folder(label string) Folder {
	folder := Folder{
		Group:    Group{Label: label, Measure: counts.Measure},
		Exact:    counts.exact,
		Issue:    counts.issue,
		Entries:  counts.leaves,
		NonFiles: counts.nonFiles,
	}
	if counts.newestKnown() {
		newest := time.UnixMicro(counts.newest).UTC()
		folder.Newest = &newest
	}

	return folder
}

// childName returns the immediate child of scope that holds rest, the key with
// scope removed, including the trailing "/". An object directly in scope has no
// child. Key components stay literal, so "a//b" has the child "a/".
//
// DuckDB direct:
//
//	SELECT count(*) AS objects, coalesce(sum(size), 0) AS bytes
//	FROM objects
//	WHERE NOT contains(rest, '/');
func childName(rest []byte) ([]byte, bool) {
	index := bytes.IndexByte(rest, '/')
	if index < 0 {
		return nil, false
	}

	return rest[:index+1], true
}

// nextName returns the folder one level below the child that rest is in.
func nextName(rest []byte, child []byte) ([]byte, bool) {
	index := bytes.IndexByte(rest[len(child):], '/')
	if index < 0 {
		return nil, false
	}

	return rest[:len(child)+index+1], true
}

// folderTally counts one level of folders. Keys arrive sorted, so it remembers the
// last folder and most objects skip the map.
type folderTally struct {
	folders map[string]*folderCounts
	last    []byte
	current *folderCounts
	limit   int
	capped  bool
	// budget is what a new folder takes from, nil for none; over says one
	// took it past its limit (Request.FolderLimit).
	budget *folderBudget
	over   bool
}

// folderBudget is the folders every worker of one scan may hold at once
// (Request.FolderLimit): each worker's tally of a folder takes one.
type folderBudget struct {
	limit int64
	held  atomic.Int64
}

// take takes one folder from the budget, and reports whether it was
// within the limit; a nil budget has no limit.
func (budget *folderBudget) take() bool {
	return budget == nil || budget.held.Add(1) <= budget.limit
}

func newFolderTally(limit int) folderTally {
	return folderTally{folders: map[string]*folderCounts{}, limit: limit}
}

func (tally *folderTally) find(name []byte) *folderCounts {
	if tally.current != nil && bytes.Equal(tally.last, name) {
		return tally.current
	}

	counts := tally.folders[string(name)]
	if counts == nil {
		if tally.limit > 0 && len(tally.folders) >= tally.limit {
			tally.capped = true
			return nil
		}
		counts = &folderCounts{}
		tally.folders[string(name)] = counts
		tally.over = tally.over || !tally.budget.take()
	}

	tally.last = append(tally.last[:0], name...)
	tally.current = counts

	return counts
}

// merge adds other's folders, whose classes are at the indexes remap maps. A
// folder only other holds is taken over, its classes moved onto this index.
func (tally *folderTally) merge(other *folderTally, remap []int) {
	for name, counts := range other.folders {
		if existing := tally.folders[name]; existing != nil {
			existing.merge(counts, remap)
			continue
		}
		var moved classSplit
		moved.merge(counts.classes, remap)
		counts.classes = moved
		tally.folders[name] = counts
	}
	tally.capped = tally.capped || other.capped
}

// rankedChildren is the children listed and the exact remainder of the rest.
type rankedChildren struct {
	listed       []Folder
	other        Measure
	otherClasses classSplit
	otherCount   int
}

// topChildren ranks children, gives each listed child its classes, and folds
// the rest into an exact remainder.
//
// DuckDB children:
//
//	SELECT
//	  split_part(rest, '/', 1) || '/' AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes,
//	  max(last_modified) AS newest
//	FROM objects
//	WHERE contains(rest, '/')
//	GROUP BY label;
func topChildren(children map[string]*folderCounts, limit int, ranking Ranking, classes *classIndex) rankedChildren {
	ranked := make([]Folder, 0, len(children))
	for name, counts := range children {
		ranked = append(ranked, counts.folder(name))
	}
	slices.SortFunc(ranked, func(left, right Folder) int {
		return compareGroups(left.Group, right.Group, ranking)
	})

	result := rankedChildren{listed: ranked[:min(limit, len(ranked))]}
	for index := range result.listed {
		folder := &result.listed[index]
		folder.Classes = classes.groups(children[folder.Label].classes)
	}
	for _, folder := range ranked[len(result.listed):] {
		result.other.merge(folder.Measure)
		result.otherClasses.merge(children[folder.Label].classes, nil)
	}
	result.otherCount = len(ranked) - len(result.listed)

	return result
}

// addDescendants assembles the requested tree from the tallied prefixes.
func addDescendants(children []Folder, classes *classIndex, levels ...map[string]*folderCounts) {
	byParent := make(map[string][]Folder)
	for _, folders := range levels {
		for name, counts := range folders {
			parent := name[:strings.LastIndexByte(name[:len(name)-1], '/')+1]
			folder := counts.folder(name)
			folder.Classes = classes.groups(counts.classes)
			byParent[parent] = append(byParent[parent], folder)
		}
	}

	var attach func([]Folder)
	attach = func(folders []Folder) {
		for i := range folders {
			folder := &folders[i]
			folder.Children = byParent[folder.Label]
			attach(folder.Children)
		}
	}
	attach(children)
}

func compareGroups(left, right Group, ranking Ranking) int {
	return cmp.Or(compareGroupMeasure(left, right, ranking), strings.Compare(left.Label, right.Label))
}

func compareGroupMeasure(left, right Group, ranking Ranking) int {
	leftValue, rightValue := ranking.Bytes(left.Measure), ranking.Bytes(right.Measure)
	if ranking == RankByObjects {
		leftValue, rightValue = left.Objects, right.Objects
	}

	return cmp.Compare(rightValue, leftValue)
}

// inspectable returns the folders one level below the children, plus any child
// with no folders of its own, so a flat level still has something to list.
func inspectable(children, next *folderTally) map[string]*folderCounts {
	candidates := make(map[string]*folderCounts, len(next.folders))
	parents := map[string]bool{}
	for name, counts := range next.folders {
		candidates[name] = counts
		parent, _ := childName([]byte(name))
		parents[string(parent)] = true
	}
	for name, counts := range children.folders {
		if !parents[name] {
			candidates[name] = counts
		}
	}

	return candidates
}

// inspection picks the lists from the candidates. Each list has its own test and
// order, and none of them says anything about whether a folder is read.
//
// DuckDB quiet:
//
//	WITH placed AS (
//	  SELECT
//	    regexp_extract(rest, '^[^/]*/') AS child,
//	    regexp_extract(rest, '^[^/]*/[^/]*/') AS next,
//	    size,
//	    age_days
//	  FROM objects
//	  WHERE contains(rest, '/')
//	),
//	candidates AS (
//	  SELECT next AS label, count(*) AS objects, sum(size) AS bytes, min(age_days) AS youngest
//	  FROM placed
//	  WHERE next <> ''
//	  GROUP BY next
//	  UNION ALL
//	  SELECT child, count(*), sum(size), min(age_days)
//	  FROM placed
//	  WHERE child NOT IN (SELECT child FROM placed WHERE next <> '')
//	  GROUP BY child
//	)
//	SELECT label, objects, bytes
//	FROM candidates
//	WHERE youngest >= 30
//	ORDER BY bytes DESC, label
//	LIMIT 8;
func inspection(candidates map[string]*folderCounts, reference int64, scope string, path func(string) string) Inspection {
	var quiet, small, undescribed []Folder
	for name, counts := range candidates {
		folder := counts.folder(scope + name)
		if counts.newestKnown() && ageDays(counts.newest, reference) >= quietDays {
			quiet = append(quiet, folder)
		}
		if counts.Objects >= smallFileObjects && counts.Bytes/counts.Objects < smallFileAverage {
			small = append(small, folder)
		}
		if counts.undescribed.Objects > 0 {
			folder.Measure = counts.undescribed
			undescribed = append(undescribed, folder)
		}
	}

	return Inspection{
		NoRecentWrites: rankedFolders(quiet, RankByBytes, path),
		ManySmallFiles: rankedFolders(small, RankByObjects, path),
		NoDescription:  rankedFolders(undescribed, RankByBytes, path),
	}
}

func rankedFolders(folders []Folder, ranking Ranking, path func(string) string) []Folder {
	slices.SortFunc(folders, func(left, right Folder) int {
		if order := compareGroupMeasure(left.Group, right.Group, ranking); order != 0 {
			return order
		}

		return strings.Compare(path(left.Label), path(right.Label))
	})

	return folders[:min(inspectionRows, len(folders))]
}

// soleMarkers finds, in a read of a Bucket that holds no folder
// (Request.holdsFolders), the child folders that hold one object alone,
// at the folder's own key (Folder.SoleObject), which getUsage counts as
// direct objects, without holding a folder. It is given the objects a
// read keeps, in the order of each batch. The keys of a batch ascend, and
// the batches of a walk are runs of the listing's key order that do not
// overlap (Batch), and every key under a folder follows the folder's own
// key at once in that order. So the next key a batch keeps after a
// folder's own key says whether the folder holds more; and where that key
// ends its batch, the folder holds more where, and only where, a batch
// begins, in the keys it keeps, under the folder. It holds one key of a
// batch at a time, and two for each batch.
type soleMarkers struct {
	// open is the folder whose own key was the last key kept, whose next
	// key has not been seen; nil for none.
	open *soleMarker
	// first says the batch has kept no key yet.
	first bool
	// tails are the folders whose own key was the last key a batch kept.
	tails []soleMarker
	// heads are the child folders that hold, and not at their own key,
	// the first key a batch kept.
	heads map[string]struct{}
}

// soleMarker is the object at a child folder's own key: the folder,
// relative to the scope, and the object's measure, class and size.
type soleMarker struct {
	child   string
	measure Measure
	class   []byte
	size    int64
}

// start begins a batch.
func (markers *soleMarkers) start() {
	markers.first = true
}

// keep is given the next key a batch keeps, the rest of it under the
// scope and its child folder, if it is in one; and gives the folder found
// to hold its own key alone, if any.
func (markers *soleMarkers) keep(item object, rest, child []byte, isChild bool) *soleMarker {
	var sole *soleMarker
	if open := markers.open; open != nil {
		markers.open = nil
		if !isChild || string(child) != open.child {
			sole = open
		}
	}
	if markers.first {
		markers.first = false
		if isChild && len(rest) > len(child) {
			markers.heads[string(child)] = struct{}{}
		}
	}
	if isChild && len(rest) == len(child) {
		markers.open = &soleMarker{child: string(child), measure: item.measure(1), class: bytes.Clone(item.class), size: item.size}
	}
	return sole
}

// end ends a batch: a folder whose own key ended it is decided once every
// batch has begun (ending).
func (markers *soleMarkers) end() {
	if markers.open != nil {
		markers.tails = append(markers.tails, *markers.open)
		markers.open = nil
	}
}

// merge takes in other's batches.
func (markers *soleMarkers) merge(other *soleMarkers) {
	markers.tails = append(markers.tails, other.tails...)
	for child := range other.heads {
		markers.heads[child] = struct{}{}
	}
}

// ending gives, once every batch is counted and merged, the folders whose
// own key ended a batch and that no batch begins under.
func (markers *soleMarkers) ending() []soleMarker {
	var sole []soleMarker
	for _, marker := range markers.tails {
		if _, held := markers.heads[marker.child]; !held {
			sole = append(sole, marker)
		}
	}
	markers.tails = nil
	return sole
}
