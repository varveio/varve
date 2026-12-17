// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"cmp"
	"container/heap"
	"strings"
)

// A profile names its extensions exactly and the same way however many
// ranges the listing is read in. Past trackedExtensions, a path keeps the
// extensions that come first by one fixed order (extensionOrder) and adds
// the others to the rest. An extension among the first trackedExtensions
// of everything below a path is among the first of whatever part of it one
// range met, so no range ever left any of it out, and its figures are whole;
// the extensions kept after adding ranges or folding folders together are
// exactly those, so the kept ones do not depend on the ranges.

// extensionOrder orders extensions as a capped profile keeps them: names
// with a letter before names of digits alone, which listings number by
// the thousand, then shorter first, then in byte order.
func extensionOrder(left, right string) int {
	return cmp.Or(
		cmp.Compare(digitsOnly(left), digitsOnly(right)),
		cmp.Compare(len(left), len(right)),
		strings.Compare(left, right),
	)
}

func digitsOnly(extension string) int {
	if extension == "" || strings.IndexFunc(extension, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0
	}
	return 1
}

// extensionTally counts objects by extension: at most trackedExtensions
// of them by name, those first by extensionOrder, and the rest together.
// capped says it left one out. last caches the counts of the extension
// last met.
type extensionTally struct {
	kept   map[string]*extensionCount
	order  extensionHeap
	rest   extensionCount
	capped bool

	last   []byte
	lastAt *extensionCount
}

// extensionCount is a Measure without the allocation a Bucket has none of:
// with its map entry and its name, shared by the map and the heap, an
// extension kept costs about 100 bytes.
type extensionCount struct {
	objects int64
	bytes   int64
	unsized int64
}

func (count *extensionCount) add(size int64) {
	count.objects++
	if size == unknownLength {
		count.unsized++
		return
	}
	count.bytes += size
}

func (count *extensionCount) merge(other extensionCount) {
	count.objects += other.objects
	count.bytes += other.bytes
	count.unsized += other.unsized
}

func (count extensionCount) measure() Measure {
	return Measure{Objects: count.objects, Bytes: count.bytes, Unsized: count.unsized}
}

// reset empties the tally, keeping the room of its map and list.
func (tally *extensionTally) reset() {
	clear(tally.kept)
	*tally = extensionTally{kept: tally.kept, order: tally.order[:0], last: tally.last[:0]}
}

// add counts one object of size with extension.
func (tally *extensionTally) add(extension []byte, size int64) {
	if tally.lastAt == nil || !bytes.Equal(tally.last, extension) {
		tally.last = append(tally.last[:0], extension...)
		// A kept extension is found without a copy of its name.
		tally.lastAt = tally.kept[string(extension)]
		if tally.lastAt == nil {
			tally.lastAt = tally.at(string(extension))
		}
	}
	tally.lastAt.add(size)
}

// merge adds another tally's counts.
func (tally *extensionTally) merge(other *extensionTally) {
	for extension, measure := range other.kept {
		tally.at(extension).merge(*measure)
	}
	tally.rest.merge(other.rest)
	tally.capped = tally.capped || other.capped
}

// at returns the counts of extension: its own, or the rest's when it is
// not among those kept. Keeping it can leave out the last kept, whose
// counts join the rest.
func (tally *extensionTally) at(extension string) *extensionCount {
	if measure := tally.kept[extension]; measure != nil {
		return measure
	}
	if len(tally.kept) >= trackedExtensions {
		tally.capped = true
		if extensionOrder(extension, tally.order[0]) > 0 {
			return &tally.rest
		}
		dropped := heap.Pop(&tally.order).(string)
		tally.rest.merge(*tally.kept[dropped])
		delete(tally.kept, dropped)
	}
	// A cached pointer may name the counts just left out.
	tally.lastAt = nil
	if tally.kept == nil {
		tally.kept = map[string]*extensionCount{}
	}
	measure := &extensionCount{}
	tally.kept[extension] = measure
	heap.Push(&tally.order, extension)
	return measure
}

// extensionHeap holds the kept extensions, the last by extensionOrder
// first.
type extensionHeap []string

func (order extensionHeap) Len() int           { return len(order) }
func (order extensionHeap) Less(i, j int) bool { return extensionOrder(order[i], order[j]) > 0 }
func (order extensionHeap) Swap(i, j int)      { order[i], order[j] = order[j], order[i] }
func (order *extensionHeap) Push(value any)    { *order = append(*order, value.(string)) }

func (order *extensionHeap) Pop() any {
	old := *order
	value := old[len(old)-1]
	*order = old[:len(old)-1]
	return value
}
