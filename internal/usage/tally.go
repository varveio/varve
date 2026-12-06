// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"math"
	"slices"
	"strings"
	"time"
)

// scanPlan is what every worker needs to count a row. Workers only read it.
// unfiltered says no filter is set, so that place-based figures also hold
// the space of a Filesystem's directories, symlinks and other entries.
// tagKeys and tagValues are every tag key and each slot's value of it,
// under PartTags or PartHints.
// ranking is the figure Heaviest.Files keeps files by. parts is the panels
// counted, and dated says a row's age band is needed, by a panel or the
// filter.
type scanPlan struct {
	parts              Parts
	dated              bool
	filesystemMeasures bool
	panelPath          func(string) string
	scope              []byte
	childDepth         int
	largest            bool
	ranking            Ranking
	reference          int64
	ownerInScope       []bool // Ownership is relative to the requested scope, even after collapse.
	records            *registry
	filter             objectFilter
	unfiltered         bool
	minimums           map[string]int64
	tagKeys            []string
	tagValues          [][]string
}

// objectFilter is a Filter resolved for the hot loop. allowed is nil with no tag
// filter, and size is negative when unset. A modification range keeps objects
// modified from from up to before, in Unix microseconds.
type objectFilter struct {
	allowed    []bool
	size       int
	modified   bool
	from       int64
	before     int64
	fileType   []byte
	filterType bool
}

func newObjectFilter(filter Filter, records *registry) objectFilter {
	resolved := objectFilter{allowed: records.allowedSlots(filter.Tags), size: -1, from: math.MinInt64, before: math.MaxInt64}
	if filter.Size != nil {
		resolved.size = slices.Index(sizeLabels[:], *filter.Size)
	}
	if filter.ModifiedFrom != nil {
		resolved.modified, resolved.from = true, ceilMicro(*filter.ModifiedFrom)
	}
	if filter.ModifiedBefore != nil {
		resolved.modified, resolved.before = true, ceilMicro(*filter.ModifiedBefore)
	}
	if filter.Type != nil {
		resolved.fileType = []byte(*filter.Type)
		resolved.filterType = true
	}

	return resolved
}

func newScanPlan(run Run, request Request, records *registry, scope string) *scanPlan {
	plan := &scanPlan{
		parts:              request.Parts,
		scope:              []byte(scope),
		childDepth:         request.ChildDepth,
		filesystemMeasures: request.FilesystemMeasures,
		reference:          run.PublishedAt.UnixMicro(),
		records:            records,
		minimums:           request.ClassMinimums,
		filter:             newObjectFilter(request.Filter, records),
		unfiltered:         request.Filter.IsEmpty(),
	}
	plan.dated = plan.parts&(PartAges|PartTimeline) != 0 || plan.filter.modified
	if scanner, ok := run.Objects.(interface{ PanelPath(string) string }); ok {
		plan.panelPath = scanner.PanelPath
	}

	plan.ownerInScope = make([]bool, len(records.rows)+1)
	requestedPath := strings.TrimSuffix(request.Scope, "/")
	for index, row := range records.rows {
		isRequestedDirectory := request.Components && row.Path == requestedPath
		plan.ownerInScope[index+1] = isRequestedDirectory || strings.HasPrefix(row.Path, request.Scope)
	}
	if !request.Reference.IsZero() {
		plan.reference = request.Reference.UnixMicro()
	}
	if plan.parts&(PartTags|PartHints) != 0 {
		plan.tagKeys = records.tagKeys()
	}
	for _, key := range plan.tagKeys {
		plan.tagValues = append(plan.tagValues, records.tagValues(key))
	}
	if request.Largest {
		plan.largest = true
		plan.ranking = request.Ranking
		plan.childDepth = math.MaxInt
	}

	return plan
}

// object is one row. key aliases the reader's batch and is copied only when it
// names a new group. modified is in Unix microseconds and is set when dated is
// true. entry is set for a Filesystem's entry, whose kind is kind and whose
// identity says how a refresh's tally counts it.
type object struct {
	key      []byte
	size     int64
	modified int64
	dated    bool
	class    []byte
	kind     []byte
	entry    bool
	identity Identity
	issue    FolderIssue
}

func (item object) measure(files int64) Measure {
	measure := Measure{Objects: files, Bytes: item.size, Allocation: item.identity.allocation}
	if item.size == unknownLength {
		measure.Bytes, measure.Unsized = 0, files
	}
	return measure
}

// fileKind is the kind of the Filesystem entries counted as objects.
var fileKind = []byte("file")

// levelShape records whether a scope holds exactly one child and nothing else,
// over every object in scope, whatever the filter keeps.
type levelShape struct {
	child    string
	seen     bool
	multiple bool
	direct   bool
}

func (shape *levelShape) observe(child []byte, isChild bool) {
	switch {
	case !isChild:
		shape.direct = true
	case !shape.seen:
		shape.child = string(child)
		shape.seen = true
	case shape.child != string(child):
		shape.multiple = true
	}
}

func (shape *levelShape) merge(other levelShape) {
	shape.direct = shape.direct || other.direct
	shape.multiple = shape.multiple || other.multiple
	if !other.seen {
		return
	}
	if shape.seen && shape.child != other.child {
		shape.multiple = true
	}
	if !shape.seen {
		shape.child = other.child
		shape.seen = true
	}
}

func (shape levelShape) onlyChild() (string, bool) {
	return shape.child, shape.seen && !shape.multiple && !shape.direct
}

// tally accumulates one worker's rows, so the hot loop shares nothing.
//
// DuckDB has no equivalent; aggregation state belongs to the engine.
type tally struct {
	plan   *scanPlan
	shape  levelShape
	scoped Measure

	uncertainBoundary bool
	nestedMountCount  int64
	uncountedEntries  int64

	total    Measure
	nonFiles Measure
	direct   Measure
	children folderTally
	next     folderTally
	deeper   folderTally

	sizes    [len(sizeLabels)]Measure
	ages     [len(ageLabels)]Measure
	modified modifiedCounts
	kinds    map[string]*Measure

	// classes indexes the storage classes met, and each split below counts
	// one group's objects by that index: the total, the direct objects, and
	// each owner slot's; each child folder keeps its own.
	classes       classIndex
	totalClasses  classSplit
	directClasses classSplit
	ownerClasses  []classSplit

	types rollupCounts

	owners []Measure
	cache  ownerCache

	// linked and overlaps are used only by the merged tally, which counts
	// the names of hard-linked files (scan): linked records the figures
	// each file counted in, and overlaps, by figure key, what the figures
	// derived from owners (a registered path's inclusive, a tag value,
	// described) would count twice: a file with names in two slots.
	partition ownerPartition
	linked    linkedFiles
	overlaps  map[string]*Measure

	histogram histogram
	largest   largestCounts

	// heaviest is nil unless the plan asks for Result.Heaviest.
	heaviest *heaviestCounts

	// scratch holds a lowered type while it is looked up.
	scratch []byte
}

func newTally(plan *scanPlan) *tally {
	nextLimit := folderLimit
	if plan.childDepth >= 2 {
		nextLimit = 0
	}

	counts := &tally{
		plan:     plan,
		largest:  largestCounts{path: plan.panelPath},
		children: newFolderTally(0),
		next:     newFolderTally(nextLimit),
		kinds:    map[string]*Measure{},
		types:    newRollupCounts(),
		owners:   make([]Measure, len(plan.records.rows)+1),
		linked:   linkedFiles{},
		overlaps: map[string]*Measure{},

		classes:      newClassIndex(plan.minimums),
		ownerClasses: make([]classSplit, len(plan.records.rows)+1),
	}
	if plan.childDepth > 2 {
		counts.deeper = newFolderTally(0)
	}
	if plan.largest {
		counts.heaviest = &heaviestCounts{files: heavyFiles{ranking: plan.ranking}}
	}

	return counts
}

// classify returns a row's age band.
func (counts *tally) classify(item object) int {
	if !item.dated {
		return ageUnknown
	}
	if item.modified > counts.plan.reference {
		return ageFuture
	}

	return ageBand(ageDays(item.modified, counts.plan.reference))
}

// passes reports whether a row survives the filter.
func (counts *tally) passes(item object, leaf []byte, slot, age int) bool {
	filter := &counts.plan.filter
	if filter.allowed != nil && !filter.allowed[slot] {
		return false
	}
	if filter.size >= 0 && (item.size == unknownLength || sizeBand(item.size) != filter.size) {
		return false
	}
	if filter.modified && (age >= ageUnknown || item.modified < filter.from || item.modified >= filter.before) {
		return false
	}
	if filter.filterType {
		counts.scratch = appendLower(counts.scratch[:0], fileType(leaf))
		if !bytes.Equal(counts.scratch, filter.fileType) {
			return false
		}
	}

	return true
}

// first reports whether the figure kind and label has yet to count item:
// always for an entry with one name, and for a hard-linked file only the
// first time any of its names reaches that figure (linkedFiles).
func (counts *tally) first(item object, kind figure, label []byte) bool {
	if !item.identity.Linked {
		return true
	}
	return counts.linked.claim(item.identity.ID, figureKey(kind, label))
}

// firstInSlot is first for a figure labelled by a registered path's slot,
// whose label it builds only for a hard-linked file.
func (counts *tally) firstInSlot(item object, kind figure, slot int) bool {
	if !item.identity.Linked {
		return true
	}
	return counts.first(item, kind, slotLabel(slot))
}

// add counts one object in scope by the rules of a refresh's tally. A
// Filesystem entry is counted by its kind, unless it is the scope
// directory's own entry; one the tally cannot count goes no further, a
// file goes on as an object, and any other entry adds its own space
// (addSpace). A hard-linked file counts once in each figure (first): in
// the whole-file figures (total, sizes, ages, timeline, classes,
// histogram) once in all, in a group by place or name once per group.
//
// DuckDB classes:
//
//	SELECT coalesce(storage_class, '') AS label, count(*) AS objects, sum(size) AS bytes
//	FROM objects
//	GROUP BY label;
//
// A class's billable bytes are sum(greatest(size, $minimum)) with the class's
// minimum from Request.ClassMinimums, or its bytes when it has none, and its
// objects at the minimum are count(*) FILTER (WHERE size < $minimum). A folder's
// or a tag value's classes add the same GROUP BY to its own query.
func (counts *tally) add(item object) {
	counts.uncertainBoundary = counts.uncertainBoundary || item.issue == FolderUnread
	if item.issue == FolderNestedMount {
		counts.nestedMountCount++
	}
	if item.entry {
		if counts.plan.parts.has(PartKinds) && !bytes.Equal(item.key, counts.plan.scope) {
			groupBytes(counts.kinds, item.kind).add(0)
		}
		if !item.identity.Counted {
			counts.uncountedEntries++
			return
		}
		if !bytes.Equal(item.kind, fileKind) {
			// A mount contributes a child even when its listing is empty.
			if item.identity.mountRoot && len(item.key) > len(counts.plan.scope) {
				child, isChild := childName(item.key[len(counts.plan.scope):])
				counts.shape.observe(child, isChild)
			}
			counts.addSpace(item)
			return
		}
	}

	slash := bytes.LastIndexByte(item.key, '/') + 1
	slot := counts.plan.records.slotOf(item.key, slash, &counts.cache)
	age := ageUnknown
	if counts.plan.dated {
		age = counts.classify(item)
	}
	leaf := item.key[slash:]

	rest := item.key[len(counts.plan.scope):]
	child, isChild := childName(rest)
	counts.shape.observe(child, isChild)
	if counts.first(item, figureScoped, nil) {
		counts.scoped.merge(item.measure(1))
	}
	if !counts.passes(item, leaf, slot, age) {
		return
	}
	if counts.heaviest != nil {
		counts.heaviest.newest.add(item)
	}

	parts := counts.plan.parts
	class := counts.classes.of(item.class)
	if counts.first(item, figureTotal, nil) {
		counts.total.merge(item.measure(1))
		if item.size != unknownLength && parts.has(PartSizes) {
			counts.sizes[sizeBand(item.size)].merge(item.measure(1))
		}
		if item.size != unknownLength && parts&(PartMedianSize|PartTopPercentBytes) != 0 {
			counts.histogram.add(item.size)
		}
		if parts.has(PartAges) {
			counts.ages[age].merge(item.measure(1))
		}
		if age < ageUnknown && parts.has(PartTimeline) {
			counts.modified.add(item.modified, counts.plan.reference, item.measure(1))
		}
		counts.totalClasses.add(class, item.size)
		if counts.heaviest != nil {
			counts.heaviest.files.add(item, counts.classes.names[class.index], class.minimum)
		}
	}

	if counts.firstInSlot(item, figureOwner, slot) {
		counts.owners[slot].merge(item.measure(1))
		if parts.has(PartTags) {
			counts.ownerClasses[slot].add(class, item.size)
		}
		counts.addOverlaps(item, slot, item.measure(1))
	}
	counts.addFolders(item, rest, child, isChild, slot, class)

	if parts.has(PartTypes) {
		counts.scratch = appendLower(counts.scratch[:0], fileType(leaf))
		if counts.first(item, figureType, counts.scratch) {
			counts.types.add(counts.scratch, item.measure(1))
		}
	}
	if parts.has(PartLargestFiles) {
		counts.largest.add(item)
	}
}

// addSpace adds the own blocks of a Filesystem directory, symlink or other
// entry, as a refresh's tally does: to scoped always, and without a filter,
// which keeps files only, to total and the place-based figures that hold
// it. The scope directory's own entry is direct's, and a child directory's
// own entry its child's.
func (counts *tally) addSpace(item object) {
	if counts.first(item, figureScoped, nil) {
		counts.scoped.merge(item.measure(0))
	}
	if !counts.plan.unfiltered {
		return
	}
	if counts.first(item, figureTotal, nil) {
		counts.total.merge(item.measure(0))
		counts.nonFiles.merge(item.measure(0))
	}

	slot := counts.plan.records.slotOf(item.key, bytes.LastIndexByte(item.key, '/')+1, &counts.cache)
	if counts.firstInSlot(item, figureOwner, slot) {
		counts.owners[slot].merge(item.measure(0))
		counts.addOverlaps(item, slot, item.measure(0))
	}

	rest := item.key[len(counts.plan.scope):]
	child, isChild := childName(rest)
	counts.addFolders(item, rest, child, isChild, slot, classSlot{})
}

// folderShare is what item adds to one folder of kind figureChild or
// figureNext, named label: its size, and whether it is new to the folder and
// to the folder's undescribed objects.
func (counts *tally) folderShare(item object, kind figure, label []byte, undescribed bool) folderShare {
	share := folderShare{allocation: item.identity.allocation, size: item.size, counted: counts.first(item, kind, label)}
	if undescribed {
		described := figureChildUndescribed
		if kind == figureNext {
			described = figureNextUndescribed
		}
		share.undescribed = counts.first(item, described, label)
	}
	return share
}

// addOverlaps notes, for a hard-linked entry newly counted in owner slot,
// each figure derived from owners that has already counted it through
// another slot, so that the figure can take it back out (tally.result).
func (counts *tally) addOverlaps(item object, slot int, share Measure) {
	if !item.identity.Linked {
		return
	}

	records := counts.plan.records
	if counts.plan.filesystemMeasures {
		owner := slot
		if !counts.plan.ownerInScope[slot] {
			owner = noRegistration
		}
		counts.partition.claim(item.identity.ID, owner, share, records.rows)
	}
	var repeated []string
	for at := slot; at != noRegistration; at = records.parent[at] {
		if !counts.first(item, figureInclusive, slotLabel(at)) {
			repeated = append(repeated, figureKey(figureInclusive, slotLabel(at)))
		}
	}
	if counts.plan.parts.has(PartDescribed) && !records.undescribed[slot] && !counts.first(item, figureDescribed, nil) {
		repeated = append(repeated, figureKey(figureDescribed, nil))
	}
	for index, key := range counts.plan.tagKeys {
		label := tagLabel(key, counts.plan.tagValues[index][slot])
		if !counts.first(item, figureTagValue, label) {
			repeated = append(repeated, figureKey(figureTagValue, label))
		}
	}

	for _, key := range repeated {
		measure := counts.overlaps[key]
		if measure == nil {
			measure = &Measure{}
			counts.overlaps[key] = measure
		}
		measure.merge(share)
	}
}

func (counts *tally) addFolders(item object, rest, child []byte, isChild bool, slot int, class classSlot) {
	space := item.entry && !bytes.Equal(item.kind, fileKind)
	if !isChild {
		if counts.heaviest != nil && len(rest) > 0 {
			counts.heaviest.entries++
		}
		if counts.first(item, figureDirect, nil) {
			if space {
				counts.direct.addSpace(item.size)
			} else {
				counts.direct.merge(item.measure(1))
				counts.directClasses.add(class, item.size)
			}
		}
		return
	}

	inspected := counts.plan.parts.has(PartInspection)
	undescribed := inspected && counts.plan.records.undescribed[slot]
	parent := counts.children.find(child)
	counts.addFolder(item, parent, child, figureChild, undescribed, space, class)

	// Inspection uses level two. An explicit depth can expose that same
	// tally and continue into deeper prefixes, each keyed by its full label.
	last := counts.plan.childDepth
	if inspected {
		last = max(2, last)
	}
	folders := &counts.next
	for depth := 2; depth <= last; depth++ {
		name, ok := nextName(rest, child)
		if !ok {
			break
		}
		parent = folders.find(name)
		if parent != nil {
			counts.addFolder(item, parent, name, figureNext, undescribed, space, class)
		}
		child = name
		folders = &counts.deeper
	}

	// Under Largest every folder is tallied, so the last one found is the
	// item's parent, unless the item is that folder's own entry.
	if counts.plan.largest && len(rest) > len(child) {
		parent.leaves++
	}
}

func (counts *tally) addFolder(item object, folder *folderCounts, name []byte, kind figure, undescribed, space bool, class classSlot) {
	share := counts.folderShare(item, kind, name, undescribed)
	if space {
		if len(item.key) == len(counts.plan.scope)+len(name) {
			folder.issue = item.issue
		}
		folder.addSpace(share)
		return
	}

	folder.exact = folder.exact || len(item.key) == len(counts.plan.scope)+len(name)
	folder.add(item, share)
	if share.counted && (kind == figureChild || counts.plan.childDepth >= 2) {
		folder.classes.add(class, item.size)
	}
}

// groupBytes finds a group by name. The lookup does not allocate; only a new
// group copies the name out of page memory.
func groupBytes(groups map[string]*Measure, name []byte) *Measure {
	if measure := groups[string(name)]; measure != nil {
		return measure
	}

	measure := &Measure{}
	groups[string(name)] = measure

	return measure
}

func (counts *tally) merge(other *tally) {
	counts.shape.merge(other.shape)
	counts.uncertainBoundary = counts.uncertainBoundary || other.uncertainBoundary
	counts.nestedMountCount += other.nestedMountCount
	counts.uncountedEntries += other.uncountedEntries
	counts.scoped.merge(other.scoped)
	counts.total.merge(other.total)
	counts.nonFiles.merge(other.nonFiles)
	counts.direct.merge(other.direct)

	mergeMeasures(counts.sizes[:], other.sizes[:])
	mergeMeasures(counts.ages[:], other.ages[:])
	counts.modified.merge(&other.modified)
	mergeMeasures(counts.owners, other.owners)

	remap := counts.classes.remap(&other.classes)
	counts.totalClasses.merge(other.totalClasses, remap)
	counts.directClasses.merge(other.directClasses, remap)
	for slot := range counts.ownerClasses {
		counts.ownerClasses[slot].merge(other.ownerClasses[slot], remap)
	}

	counts.children.merge(&other.children, remap)
	counts.next.merge(&other.next, remap)
	counts.deeper.merge(&other.deeper, remap)
	mergeGroups(counts.kinds, other.kinds)
	counts.types.merge(&other.types)
	counts.histogram.merge(&other.histogram)
	counts.largest.merge(&other.largest)
	if counts.heaviest != nil {
		counts.heaviest.merge(other.heaviest)
	}
}

func mergeMeasures(into, from []Measure) {
	for index := range into {
		into[index].merge(from[index])
	}
}

func mergeGroups[K comparable](into, from map[K]*Measure) {
	for key, measure := range from {
		if existing := into[key]; existing != nil {
			existing.merge(*measure)
			continue
		}
		into[key] = measure
	}
}

func (counts *tally) rankedChildren(request Request) rankedChildren {
	limit := request.TopChildren
	if limit == 0 {
		limit = defaultTopChildren
	}
	children := topChildren(counts.children.folders, limit, request.Ranking, &counts.classes)
	if counts.plan.childDepth >= 2 {
		addDescendants(children.listed, &counts.classes, counts.next.folders, counts.deeper.folders)
	}
	return children
}

func (counts *tally) result(request Request, scope string) Result {
	children := counts.rankedChildren(request)
	var heaviest *Heaviest
	if counts.heaviest != nil {
		countEntries(children.listed)
		heaviest = counts.heaviest.result(len(counts.children.folders))
	}

	records := counts.plan.records
	result := Result{
		Scope:         scope,
		Scoped:        counts.scoped,
		Total:         counts.total,
		NonFiles:      counts.nonFiles,
		Direct:        counts.direct,
		DirectClasses: counts.classes.groups(counts.directClasses),
		Children:      children.listed,
		Other:         children.other,
		OtherClasses:  counts.classes.groups(children.otherClasses),
		OtherChildren: children.otherCount,
		Classes:       counts.classes.groups(counts.totalClasses),
		Registered:    records.registeredPaths(counts.owners, request.Ranking, counts.overlaps, counts.partition, counts.plan.ownerInScope),
		Unregistered:  counts.unregistered(),
		Heaviest:      heaviest,

		UncertainBoundary: counts.uncertainBoundary,
		UncountedEntries:  counts.uncountedEntries,
	}

	parts := counts.plan.parts
	if parts.has(PartSizes) {
		result.Sizes = fixedGroups(sizeLabels[:], counts.sizes[:])
	}
	if parts.has(PartMedianSize) {
		result.MedianSize = counts.histogram.median(counts.total.Objects)
	}
	if parts.has(PartTopPercentBytes) {
		result.TopPercentBytes = counts.histogram.topPercentBytes(counts.total.Objects)
	}
	if parts.has(PartAges) {
		result.Ages = fixedGroups(ageLabels[:], counts.ages[:])
	}
	if parts.has(PartTimeline) {
		result.Timeline = counts.modified.timeline(time.UnixMicro(counts.plan.reference), request.Filter, request.Resolution)
	}
	if parts.has(PartTypes) {
		result.Types = counts.types.rollup()
	}
	if parts.has(PartLargestFiles) {
		result.Largest = counts.largest.files
	}
	if parts.has(PartInspection) {
		path := func(key string) string {
			if counts.plan.filesystemMeasures {
				key = strings.TrimSuffix(key, "/")
			}
			if counts.plan.panelPath != nil {
				return counts.plan.panelPath(key)
			}

			return key
		}
		result.Inspection = inspection(inspectable(&counts.children, &counts.next), counts.plan.reference, scope, path)
		result.Inspection.Capped = counts.next.capped
	}
	if parts.has(PartKinds) {
		result.Kinds = kindGroups(counts.kinds)
	}

	return result
}

// owned are Described, under PartDescribed, and the tag breakdowns, under
// PartTags or PartHints: the figures counted by registered path that
// Compute takes from the requested scope.
func (counts *tally) owned() (Measure, []TagBreakdown) {
	records, parts := counts.plan.records, counts.plan.parts
	var described Measure
	var tags []TagBreakdown
	if parts.has(PartDescribed) {
		described = records.describedTotal(counts.owners, counts.overlaps)
	}
	if parts&(PartTags|PartHints) != 0 {
		tags = records.tagBreakdowns(counts.owners, counts.ownerClasses, &counts.classes, counts.total, counts.overlaps)
	}

	return described, tags
}

func (counts *tally) unregistered() Measure {
	var measure Measure
	for slot, share := range counts.owners {
		if !counts.plan.ownerInScope[slot] {
			measure.merge(share)
		}
	}

	return counts.partition.own(noRegistration, measure)
}

// addHints gives each child its value of the tag that best tells folders apart.
func addHints(children []Folder, tags []TagBreakdown, records *registry, scope string) {
	key, ok := hintKey(tags)
	if !ok {
		return
	}

	values := records.tagValues(key)
	for index := range children {
		children[index].Hint = values[records.slotOfFolder([]byte(scope+children[index].Label))]
	}
}

func fixedGroups(labels []string, measures []Measure) []Group {
	groups := make([]Group, len(labels))
	for index, label := range labels {
		groups[index] = Group{Label: label, Measure: measures[index]}
	}

	return groups
}

// kindGroups orders entry kinds by count, most first. The entries view is
// every entry under the scope, of every kind, but the scope's own.
//
// DuckDB kinds:
//
//	SELECT kind AS label, count(*) AS objects, 0 AS bytes
//	FROM entries
//	GROUP BY label;
func kindGroups(kinds map[string]*Measure) []Group {
	groups := make([]Group, 0, len(kinds))
	for kind, measure := range kinds {
		groups = append(groups, Group{Label: kind, Measure: *measure})
	}
	slices.SortFunc(groups, func(left, right Group) int {
		return compareGroups(left, right, RankByObjects)
	})

	return groups
}
