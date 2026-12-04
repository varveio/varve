// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"container/heap"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const heavySlots = 32

// Reserve both backing arrays, the largest possible heavy keys, the eviction
// barrier and the two published cutoffs. 192 bytes covers a sampleItem
// and allocator rounding on the supported 64-bit reader.
const sampleOverhead = (InferenceSampleK+heavySlots+8)*192 + (heavySlots+4)*(TemplateKeyBytes+32) + 8192

type cutoffs struct{ uniform, heavy sampleItem }

type sampleSet struct {
	cutoff        atomic.Pointer[cutoffs]
	mu            sync.Mutex
	items         sampleHeap
	heavy         []sampleItem
	used          int
	firstRejected *sampleItem
}

func (s *sampleSet) add(v sampleItem) {
	if c := s.cutoff.Load(); c != nil && !sampleLess(v, c.uniform) && (v.x.Size < c.heavy.x.Size || v.x.Size == c.heavy.x.Size && !sampleLess(v, c.heavy)) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.items == nil {
		s.items = make(sampleHeap, 0, 16)
		s.heavy = make([]sampleItem, 0, heavySlots+1)
		s.used = sampleOverhead
	}
	if len(s.heavy) < heavySlots || v.x.Size > s.heavy[len(s.heavy)-1].x.Size || v.x.Size == s.heavy[len(s.heavy)-1].x.Size && sampleLess(v, s.heavy[len(s.heavy)-1]) {
		i := sort.Search(len(s.heavy), func(i int) bool {
			other := s.heavy[i]
			return v.x.Size > other.x.Size || v.x.Size == other.x.Size && sampleLess(v, other)
		})
		v.x.Key = strings.Clone(v.x.Key)
		s.heavy = slices.Insert(s.heavy, i, v)
		s.heavy = s.heavy[:min(len(s.heavy), heavySlots)]
	}
	// The retained set is a prefix of priority order. The first evicted
	// item also excludes later priorities that happen to be shorter.
	charge := func(it sampleItem) int { return 16 + len(it.x.Key) + (len(it.x.Key)+3)/4 }
	if s.firstRejected == nil || sampleLess(v, *s.firstRejected) {
		v.x.Key = strings.Clone(v.x.Key)
		if len(s.items) == cap(s.items) && cap(s.items) >= InferenceSampleK/2 {
			items := make(sampleHeap, len(s.items), InferenceSampleK+1)
			copy(items, s.items)
			s.items = items
		}
		heap.Push(&s.items, v)
		s.used += charge(v)
		if len(s.items) > InferenceSampleK {
			lost := heap.Pop(&s.items).(sampleItem)
			s.used -= charge(lost)
			s.firstRejected = &lost
		}
	}
	if s.firstRejected != nil {
		s.cutoff.Store(&cutoffs{*s.firstRejected, s.heavy[len(s.heavy)-1]})
	}
}

// trainingSet selects the uniform priority prefix and size reserve before
// allocating discovery indexes. The returned estimate includes discovery working space.
func (sample *sampleSet) trainingSet(eligible int64, reasons map[string]bool) (sampleHeap, int) {
	sort.Slice(sample.items, func(i, j int) bool { return sampleLess(sample.items[i], sample.items[j]) })
	if int64(len(sample.items)) < eligible {
		// Count a sampled object once if both criteria selected it.
		uniform := sample.items
		for _, it := range sample.heavy {
			i := sort.Search(len(uniform), func(i int) bool { return !sampleLess(uniform[i], it) })
			if i < len(uniform) && !sampleLess(it, uniform[i]) {
				uniform = slices.Delete(uniform, i, i+1)
			}
		}
		keep := min(len(uniform), InferenceSampleK-len(sample.heavy))
		clear(uniform[keep:])
		sample.items = slices.Insert(uniform[:keep], 0, sample.heavy...)
		reasons["sample_limit"] = true
	}
	used := 0
	for _, it := range sample.items {
		// Reserve space for cohort maps, normalized shapes, labels and parent cursors.
		// Long names can be present in several normalized and escaped forms at once.
		charge := 640 + 5*len(it.x.Key) + 16*max(0, len(it.x.Key)-192) + 48*strings.Count(it.x.Key, "/")
		used += charge
	}

	slices.SortFunc(sample.items, func(a, b sampleItem) int { return strings.Compare(a.x.Key, b.x.Key) })
	return sample.items, sample.used + used
}

type sampleItem struct {
	measure Measure
	x       Example
	hash    [32]byte
}

type sampleHeap []sampleItem

// Len returns the number of retained entries.
func (h sampleHeap) Len() int { return len(h) }

// Less orders the worst sampling priority first for eviction.
func (h sampleHeap) Less(i, j int) bool { return sampleLess(h[j], h[i]) }

func sampleLess(a, b sampleItem) bool {
	if c := slices.Compare(a.hash[:], b.hash[:]); c != 0 {
		return c < 0
	}
	if a.x.Key != b.x.Key {
		return a.x.Key < b.x.Key
	}
	if a.x.Size != b.x.Size {
		return a.x.Size < b.x.Size
	}
	return a.x.Length < b.x.Length
}

// Swap exchanges two retained entries.
func (h sampleHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

// Push appends an entry supplied by container/heap.
func (h *sampleHeap) Push(v any) { *h = append(*h, v.(sampleItem)) }

// Pop removes the last entry after heap reordering.
func (h *sampleHeap) Pop() any {
	a := *h
	x := a[len(a)-1]
	a[len(a)-1] = sampleItem{}
	*h = a[:len(a)-1]
	return x
}
