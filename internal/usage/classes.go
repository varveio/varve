// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import "slices"

// classIndex numbers the storage classes one tally has met, in the order met,
// so a group's split by class is a short slice instead of a map. Indexes are
// one tally's own; merge maps another tally's onto them (remap).
type classIndex struct {
	byName   map[string]int
	names    []string
	minimums []int64

	// provider is Request.ClassMinimums, read once for each new class.
	provider map[string]int64
}

func newClassIndex(minimums map[string]int64) classIndex {
	return classIndex{byName: map[string]int{}, provider: minimums}
}

// classSlot is one class as the hot loop carries it: its index and the least
// bytes the provider bills for one of its objects.
type classSlot struct {
	index   int
	minimum int64
}

// of returns a class's slot. The lookup does not allocate; only a new class
// copies its name out of page memory.
func (classes *classIndex) of(name []byte) classSlot {
	if index, ok := classes.byName[string(name)]; ok {
		return classSlot{index: index, minimum: classes.minimums[index]}
	}

	return classes.add(string(name))
}

func (classes *classIndex) add(name string) classSlot {
	slot := classSlot{index: len(classes.names), minimum: classes.provider[name]}
	classes.byName[name] = slot.index
	classes.names = append(classes.names, name)
	classes.minimums = append(classes.minimums, slot.minimum)

	return slot
}

// remap returns, for each of other's indexes, the index of the same class
// here, adding the classes this index has not met.
func (classes *classIndex) remap(other *classIndex) []int {
	remap := make([]int, len(other.names))
	for index, name := range other.names {
		if at, ok := classes.byName[name]; ok {
			remap[index] = at
			continue
		}
		remap[index] = classes.add(name).index
	}

	return remap
}

// groups reports a split as class rows, most bytes first, leaving out the
// classes it holds no object of.
func (classes *classIndex) groups(split classSplit) []ClassGroup {
	rows := make([]ClassGroup, 0, len(split))
	for index, measure := range split {
		if measure.Objects == 0 {
			continue
		}
		rows = append(rows, ClassGroup{
			Group:     Group{Label: classes.names[index], Measure: measure.Measure},
			Billable:  measure.billable,
			AtMinimum: measure.atMinimum,
		})
	}
	slices.SortFunc(rows, func(left, right ClassGroup) int {
		return compareGroups(left.Group, right.Group, RankByBytes)
	})

	return rows
}

// classMeasure is one storage class's objects in one group: their billable
// bytes, each object counted as at least the class minimum, and how many
// objects were smaller than that minimum.
type classMeasure struct {
	Measure
	billable  int64
	atMinimum int64
}

func (measure *classMeasure) add(size, minimum int64) {
	measure.Measure.add(size)
	if size == unknownLength {
		return
	}
	if size < minimum {
		measure.billable += minimum
		measure.atMinimum++
		return
	}
	measure.billable += size
}

func (measure *classMeasure) merge(other classMeasure) {
	measure.Measure.merge(other.Measure)
	measure.billable += other.billable
	measure.atMinimum += other.atMinimum
}

// classSplit is one group's objects by storage class, at the indexes of its
// tally's classIndex. It grows only when the group meets a class it has not
// held, so its memory is the classes present.
type classSplit []classMeasure

func (split *classSplit) add(class classSlot, size int64) {
	split.grow(class.index + 1)
	(*split)[class.index].add(size, class.minimum)
}

// merge adds other into split. remap maps other's indexes onto split's, or is
// nil when both use the same index.
func (split *classSplit) merge(other classSplit, remap []int) {
	for index, measure := range other {
		if measure.Objects == 0 {
			continue
		}
		if remap != nil {
			index = remap[index]
		}
		split.grow(index + 1)
		(*split)[index].merge(measure)
	}
}

func (split *classSplit) grow(length int) {
	if length > len(*split) {
		*split = append(*split, make(classSplit, length-len(*split))...)
	}
}

// childClasses is one child folder's objects by storage class, sparse: an
// entry for each class it holds, in the order met, each about 48 bytes,
// where a classSplit holds one for every class its lane numbered below
// the highest it holds. A builder keeps one for every child folder it
// names, so its memory follows the classes each folder holds rather than
// those of the whole listing.
type childClasses []childClass

// childClass is one class's entry of a childClasses: the lane's index of
// the class and its objects, as a classMeasure without a Filesystem's
// space on disk.
type childClass struct {
	index     int
	objects   int64
	bytes     int64
	unsized   int64
	billable  int64
	atMinimum int64
}

// at returns the entry of the class at index, added when absent.
func (classes *childClasses) at(index int) *childClass {
	for i := range *classes {
		if (*classes)[i].index == index {
			return &(*classes)[i]
		}
	}
	*classes = append(*classes, childClass{index: index})
	return &(*classes)[len(*classes)-1]
}

func (classes *childClasses) add(class classSlot, size int64) {
	entry := classes.at(class.index)
	entry.objects++
	if size == unknownLength {
		entry.unsized++
		return
	}
	entry.bytes += size
	if size < class.minimum {
		entry.billable += class.minimum
		entry.atMinimum++
		return
	}
	entry.billable += size
}

// merge adds other, whose indexes remap maps onto these (nil for the same
// indexes).
func (classes *childClasses) merge(other childClasses, remap []int) {
	for _, from := range other {
		index := from.index
		if remap != nil {
			index = remap[index]
		}
		entry := classes.at(index)
		entry.objects += from.objects
		entry.bytes += from.bytes
		entry.unsized += from.unsized
		entry.billable += from.billable
		entry.atMinimum += from.atMinimum
	}
}

// split is classes as a classSplit of the same indexes.
func (classes childClasses) split() classSplit {
	var split classSplit
	split.addChild(classes, nil)
	return split
}

// sparse is split as a childClasses of the same indexes.
func (split classSplit) sparse() childClasses {
	var classes childClasses
	for index, measure := range split {
		if measure.Objects == 0 {
			continue
		}
		classes = append(classes, childClass{
			index: index, objects: measure.Objects, bytes: measure.Bytes, unsized: measure.Unsized,
			billable: measure.billable, atMinimum: measure.atMinimum,
		})
	}
	return classes
}

// addChild adds a child's classes, whose indexes remap maps (nil for the
// same indexes).
func (split *classSplit) addChild(classes childClasses, remap []int) {
	for _, from := range classes {
		index := from.index
		if remap != nil {
			index = remap[index]
		}
		split.grow(index + 1)
		(*split)[index].merge(classMeasure{
			Measure:   Measure{Objects: from.objects, Bytes: from.bytes, Unsized: from.unsized},
			billable:  from.billable,
			atMinimum: from.atMinimum,
		})
	}
}
