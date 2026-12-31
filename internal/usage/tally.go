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
	// folders is what every worker's tally of folders takes from, nil
	// where the request bounds none (Request.FolderLimit).
	folders *folderBudget
	// collapses says to find the level's shape (Request.CollapseSingleChild).
	collapses bool
	// totalsOnly says the read holds no folder (Request.holdsFolders).
	totalsOnly bool
}

// objectFilter is a Filter resolved for the hot loop. allowed is nil when
// no tag or condition on tags filters, and otherwise says which slots
// pass them: a tag is constant within a slot. A modification range keeps
// objects modified from from up to before, in Unix microseconds. types is
// nil when no extension filters. condition is the Filter's when it reads
// more than tags, with slotTags the values of its tags at each slot.
type objectFilter struct {
	allowed                []bool
	nothing                bool
	fileSize, onDisk, size *Range[int64]
	modified               bool
	from, before           int64
	types                  [][]byte
	condition              FileCondition
	slotTags               []map[string]string
}

func newObjectFilter(filter Filter, records *registry) objectFilter {
	resolved := objectFilter{
		allowed: records.allowedSlots(filter.Tags), nothing: filter.Nothing,
		fileSize: filter.FileSize, onDisk: filter.OnDisk, size: filter.Size,
		from: math.MinInt64, before: math.MaxInt64,
	}
	if modified := filter.Modified; modified != nil {
		resolved.modified = true
		if modified.GTE != nil {
			resolved.from = ceilMicro(*modified.GTE)
		}
		if modified.LT != nil {
			resolved.before = ceilMicro(*modified.LT)
		}
	}
	if filter.Types != nil {
		resolved.types = make([][]byte, len(filter.Types))
		for index, label := range filter.Types {
			resolved.types[index] = []byte(label)
		}
	}
	if condition := filter.Condition; condition != nil {
		slotTags := records.slotTags(condition.TagKeys())
		if condition.ReadsFacts() {
			resolved.condition, resolved.slotTags = condition, slotTags
		} else {
			resolved.allowed = allowedBy(resolved.allowed, condition, slotTags)
		}
	}

	return resolved
}

// allowedBy narrows allowed, nil for every slot, to the slots whose tags
// meet a condition that reads nothing else, evaluated once for each.
func allowedBy(allowed []bool, condition FileCondition, slotTags []map[string]string) []bool {
	if allowed == nil {
		allowed = make([]bool, len(slotTags))
		for slot := range allowed {
			allowed[slot] = true
		}
	}
	for slot, tags := range slotTags {
		allowed[slot] = allowed[slot] && condition.MatchesFile(FileRow{Tags: tags})
	}

	return allowed
}

// PanelPathResolver is an optional interface implemented by a Scanner
// that maps a scanned key to the path used to rank panel rows.
type PanelPathResolver interface {
	PanelPath(key string) string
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
	plan.dated = plan.parts&(PartAges|PartTimeline) != 0 || plan.filter.modified || plan.filter.condition != nil
	if scanner, ok := run.Objects.(PanelPathResolver); ok {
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
	if request.FolderLimit > 0 {
		plan.folders = &folderBudget{limit: int64(request.FolderLimit)}
	}
	plan.collapses = request.CollapseSingleChild
	plan.totalsOnly = !request.holdsFolders()

	return plan
}

// descends returns how many levels of one child the read may go down before its
// next scan by workers tallies. A level passed over holds one child and no other folder at a depth
// of 1, so a scan of it would take at most one folder for each worker, whatever
// batches each counts. A lower limit, or a deeper tree, whose folders below
// that child this scan has not counted, could refuse the level: it is scanned.
func (plan *scanPlan) descends(workers int) int {
	if plan.folders == nil || plan.childDepth <= 1 && int64(workers) <= plan.folders.limit {
		return collapseLimit
	}
	return 1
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

// levelShape records the deepest folder below a scope that holds every object
// in it, whatever the filter keeps: folder is its key below the scope, empty
// when the scope holds an object of its own or two children.
type levelShape struct {
	folder []byte
	seen   bool
}

// observe narrows the shape to a folder that holds one more object.
func (shape *levelShape) observe(folder []byte) {
	if !shape.seen {
		shape.folder, shape.seen = bytes.Clone(folder), true
		return
	}
	if bytes.HasPrefix(folder, shape.folder) {
		return
	}
	shared := 0
	for index := range min(len(shape.folder), len(folder)) {
		if shape.folder[index] != folder[index] {
			break
		}
		if folder[index] == '/' {
			shared = index + 1
		}
	}
	shape.folder = shape.folder[:shared]
}

func (shape *levelShape) merge(other levelShape) {
	if other.seen {
		shape.observe(other.folder)
	}
}

// descent returns the folder at most limit levels below the scope on the way
// to the one that holds every object, and how many levels below it is.
func (shape levelShape) descent(limit int) (string, int) {
	end, levels := 0, 0
	for levels < limit && end < len(shape.folder) {
		end += bytes.IndexByte(shape.folder[end:], '/') + 1
		levels++
	}
	return string(shape.folder[:end]), levels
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

	// scopedMarkers and totalMarkers count the folder markers
	// (FolderMarker) among the objects of scoped and of total.
	scopedMarkers, totalMarkers int64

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
	// placed holds the hard-linked entries counted in Direct or in an
	// immediate child, and overlap says one was counted in two of them.
	placed   map[FileID]bool
	overlap  bool
	overlaps map[string]*Measure

	histogram histogram
	largest   largestCounts

	// heaviest is nil unless the plan asks for Result.Heaviest.
	heaviest *heaviestCounts

	// markers finds the child folders that count as direct objects in a
	// read of a Bucket that holds no folder; nil in any other read.
	markers *soleMarkers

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
	// The folders below the children are bounded where the tree holds
	// them: an inspection alone keeps at most nextLimit.
	counts.children.budget, counts.deeper.budget = plan.folders, plan.folders
	if plan.childDepth >= 2 {
		counts.next.budget = plan.folders
	}
	if plan.largest {
		counts.heaviest = &heaviestCounts{files: heavyFiles{ranking: plan.ranking}}
	}
	if plan.totalsOnly && !plan.filesystemMeasures {
		counts.markers = &soleMarkers{heads: map[string]struct{}{}}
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
func (counts *tally) passes(item object, leaf []byte, slot int) bool {
	filter := &counts.plan.filter
	if filter.nothing || filter.allowed != nil && !filter.allowed[slot] {
		return false
	}
	fileSize, onDisk, size := counts.figures(item)
	if !fileSize.within(filter.fileSize) || !onDisk.within(filter.onDisk) || !size.within(filter.size) {
		return false
	}
	if filter.modified && (!item.dated || item.modified < filter.from || item.modified >= filter.before) {
		return false
	}
	if filter.types == nil && filter.condition == nil {
		return true
	}

	counts.scratch = appendLower(counts.scratch[:0], fileType(leaf))
	if filter.types != nil && !slices.ContainsFunc(filter.types, func(label []byte) bool { return bytes.Equal(label, counts.scratch) }) {
		return false
	}
	if filter.condition == nil {
		return true
	}
	row := FileRow{Tags: filter.slotTags[slot], FileSize: fileSize.pointer(), OnDisk: onDisk.pointer(), Size: size.pointer(), Ext: string(counts.scratch)}
	if item.dated {
		modified := time.UnixMicro(item.modified).UTC()
		row.Modified = &modified
	}

	return filter.condition.MatchesFile(row)
}

// figureOf is one of a file's figures, and whether the file has it.
type figureOf struct {
	value int64
	known bool
}

// figures are a file's length, its space on disk and the figure it is
// shown by: its space on disk under FilesystemMeasures, its length
// otherwise.
func (counts *tally) figures(item object) (fileSize, onDisk, size figureOf) {
	fileSize = figureOf{item.size, item.size != unknownLength}
	onDisk = figureOf{item.identity.allocation.Bytes, item.identity.allocation.Known > 0}
	if counts.plan.filesystemMeasures {
		return fileSize, onDisk, onDisk
	}

	return fileSize, onDisk, fileSize
}

// within reports whether the figure is in a range; with no range, any
// figure is, known or not.
func (f figureOf) within(bounds *Range[int64]) bool {
	return bounds == nil || f.known && (bounds.GTE == nil || f.value >= *bounds.GTE) && (bounds.LT == nil || f.value < *bounds.LT)
}

// pointer is the figure, nil when the file has none.
func (f figureOf) pointer() *int64 {
	if !f.known {
		return nil
	}

	return &f.value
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

// place notes that Direct or an immediate child counted item, which each
// counts once: a hard-linked entry counted in a second of them overlaps.
func (counts *tally) place(item object) {
	if !item.identity.Linked {
		return
	}
	if counts.placed == nil {
		counts.placed = map[FileID]bool{}
	}
	counts.overlap = counts.overlap || counts.placed[item.identity.ID]
	counts.placed[item.identity.ID] = true
}

// firstInSlot is first for a figure labeled by a registered path's slot,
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
			if counts.plan.collapses && item.identity.mountRoot && len(item.key) > len(counts.plan.scope) {
				child, _ := childName(item.key[len(counts.plan.scope):])
				counts.shape.observe(child)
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
	if counts.plan.collapses {
		folder := item.key[len(counts.plan.scope):slash]
		if item.entry {
			// A deeper scope of a Filesystem can count other entries:
			// each level is walked.
			folder = child
		}
		counts.shape.observe(folder)
	}
	marker := FolderMarker(item.key, item.size)
	if counts.first(item, figureScoped, nil) {
		counts.scoped.merge(item.measure(1))
		if marker {
			counts.scopedMarkers++
		}
	}
	if !counts.passes(item, leaf, slot) {
		return
	}
	if counts.heaviest != nil {
		counts.heaviest.newest.add(item)
	}

	parts := counts.plan.parts
	class := counts.classes.of(item.class)
	if counts.first(item, figureTotal, nil) {
		counts.total.merge(item.measure(1))
		if marker {
			counts.totalMarkers++
		}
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
	if share.counted && kind == figureChild {
		counts.place(item)
	}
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
	if counts.markers != nil {
		if sole := counts.markers.keep(item, rest, child, isChild); sole != nil {
			counts.addSoleMarker(*sole)
		}
	}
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
			if !space || item.size > 0 {
				counts.place(item)
			}
		}
		return
	}
	if counts.plan.totalsOnly {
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
	counts.scopedMarkers += other.scopedMarkers
	counts.totalMarkers += other.totalMarkers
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
	if counts.markers != nil {
		counts.markers.merge(other.markers)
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
	if counts.markers != nil {
		for _, sole := range counts.markers.ending() {
			counts.addSoleMarker(sole)
		}
	}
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
		ScopedMarkers: counts.scopedMarkers,
		TotalMarkers:  counts.totalMarkers,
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

// addSoleMarker counts the object of a child folder that holds it alone,
// at its own key, as a direct object (soleMarkers).
func (counts *tally) addSoleMarker(marker soleMarker) {
	counts.direct.merge(marker.measure)
	counts.directClasses.add(counts.classes.of(marker.class), marker.size)
}
