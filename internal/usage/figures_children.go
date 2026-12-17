// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"cmp"
	"container/heap"
	"slices"
	"strings"
)

// A profile lists a folder's largest child folders exactly, whatever their
// number, in memory that does not grow with them: a range reads its keys
// in order, so each child folder is whole when the keys leave it, and it
// joins a bounded list of the largest, or the sum of the rest. A child
// folder that a range began or ended inside is whole once the ranges are
// added up (figuresBuild.combine), and joins the list then.

// soleObject reports whether a whole folder holds only the object at its
// own key, which a usage report counts among the direct objects of the
// path (Folder.SoleObject).
func (child *childCounts) soleObject() bool {
	return child.exact && child.Objects == 1
}

// childTally is the child folders of one folder: the largest, the sum and
// number of the others, and the folders that are sole objects
// (childCounts.soleObject).
type childTally struct {
	top    childHeap
	rest   Measure
	others int64
	sole   childCounts
}

// reset empties the tally, keeping the room of its list.
func (tally *childTally) reset() {
	*tally = childTally{top: tally.top[:0]}
}

// kept is counts with its own copy of its classes, mapped by remap (nil
// for the same indexes), for a folder a tally keeps by name.
func kept(name string, counts childCounts, remap []int) namedChild {
	whole := namedChild{name: name, childCounts: counts}
	whole.classes = nil
	whole.classes.merge(counts.classes, remap)
	return whole
}

// addWhole adds the whole folder name, whose class indexes remap maps (nil
// for the same indexes): to the sole objects, to the largest, when it is
// among them, and to the rest otherwise.
func (tally *childTally) addWhole(name string, counts childCounts, remap []int) {
	if counts.soleObject() {
		tally.sole.merge(counts, remap)
		return
	}
	// The classes are copied only for a folder kept.
	switch {
	case len(tally.top) < ListedChildren:
		heap.Push(&tally.top, kept(name, counts, remap))
		return
	case !smallerChild(tally.top[0], namedChild{name: name, childCounts: counts}):
		tally.rest.merge(counts.Measure)
		tally.others++
		return
	}
	tally.rest.merge(tally.top[0].Measure)
	tally.others++
	tally.top[0] = kept(name, counts, remap)
	heap.Fix(&tally.top, 0)
}

// merge adds another tally of the same folder, whose class indexes remap
// maps (nil for the same indexes): one of other keys, whose child folders
// are each whole in one of the two.
func (tally *childTally) merge(other *childTally, remap []int) {
	for _, whole := range other.top {
		tally.addWhole(whole.name, whole.childCounts, remap)
	}
	tally.rest.merge(other.rest)
	tally.others += other.others
	tally.sole.merge(other.sole, remap)
}

// profile lists the largest folders and adds up the rest. It returns apart
// the folders that are sole objects, which it lists nowhere.
func (tally *childTally) profile(classes *classIndex) (ProfileChildren, childCounts) {
	children := slices.Clone(tally.top)
	slices.SortFunc(children, func(left, right namedChild) int { return compareChildren(right, left) })

	result := ProfileChildren{Top: []ProfileChild{}, Folders: int64(len(children)) + tally.others}
	for _, child := range children {
		named := profileChildName(child.name)
		named.ProfileMeasure = ProfileMeasure{
			ProfileCount:   profileCount(child.Measure),
			LastModifiedAt: figureNewest(child.newest, child.dated, child.undated),
		}
		named.FolderMarkers = child.markers
		named.Exact, named.Classes = child.exact, profileClasses(classes, child.classes.split())
		result.Top = append(result.Top, named)
	}
	result.Other = profileCount(tally.rest)
	sole := tally.sole
	sole.classes = slices.Clone(sole.classes)
	return result, sole
}

// namedChild is one child folder's counts with its name.
type namedChild struct {
	name string
	childCounts
}

// compareChildren orders folders as a profile lists them backward: fewer
// bytes first, then the later name.
func compareChildren(left, right namedChild) int {
	return cmp.Or(cmp.Compare(left.Bytes, right.Bytes), strings.Compare(right.name, left.name))
}

func smallerChild(left, right namedChild) bool {
	return compareChildren(left, right) < 0
}

// childHeap holds the largest whole folders, the smallest of them first.
type childHeap []namedChild

func (top childHeap) Len() int           { return len(top) }
func (top childHeap) Less(i, j int) bool { return smallerChild(top[i], top[j]) }
func (top childHeap) Swap(i, j int)      { top[i], top[j] = top[j], top[i] }
func (top *childHeap) Push(value any)    { *top = append(*top, value.(namedChild)) }

func (top *childHeap) Pop() any {
	old := *top
	value := old[len(old)-1]
	*top = old[:len(old)-1]
	return value
}
