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
