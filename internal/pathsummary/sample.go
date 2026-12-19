// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"container/heap"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/varveio/varve/internal/usage"
)

// heavySlots bounds the largest files a sample keeps beside its uniform
// sample.
const heavySlots = 32

// storedKeyBytes bounds a key that a Sampler keeps of a file that is not
// eligible: a longer one ends its completeness, and among the largest
// files it is kept without its name.
const storedKeyBytes = 4 * TemplateKeyBytes

// samplers numbers Samplers, so that rules know the one they came from.
var samplers atomic.Uint64

// Sampler keeps what learning a scope's layouts and summarizing it need
// of the files fed to it, in memory bounded by its limit:
//
//   - a uniform sample: the limit eligible names of lowest priority, the
//     priority being the SHA-256 of the key as fed;
//   - the heavy files: the largest eligible files, at most 32 and at most
//     half the limit;
//   - every file, while it has been fed no more than limit files in all
//     and no ineligible key longer than 4 KiB, so that a scope that small
//     is counted exactly (Rules.Summarize);
//   - exact figures: the files and bytes fed, the eligible ones among
//     them, the unnamed ones, the limits that left names out, and the four
//     largest files.
//
// Samplers fed disjoint sets of files merge (Merge) into the Sampler that
// one fed all of them would be, whatever the partition and the order: the
// limit lowest priorities of a union are among the limit lowest of each
// part, and so are the heaviest files. Disjointness is the caller's to
// keep; a Sampler cannot check it in bounded memory. Every Sampler that
// may be merged with another must be fed the same spelling of a key: a
// Bucket's whole key. A scope's prefix is stripped when it is learned
// (Learn).
//
// Eligibility for the uniform sample and the heavy files is judged on the
// key as fed. A key too long or too deep as fed takes no part in an
// estimate for any scope, though it may be short enough relative to the
// scope, and the estimate's limits say so; an exact summary replays every
// file and judges it relative to the scope, as Compute does.
//
// A Sampler holds at most limit + 32 names. Each costs about 92 bytes of
// heap besides the name itself (measured on 64-bit Linux), so 4,096 names
// of 100 bytes take about 0.8 MB; an empty Sampler takes about 290 bytes.
// A read that feeds one Sampler per scope on each of several lanes holds
// up to lanes × scopes Samplers until it merges them, so a total budget of
// T names allows limit = T / (lanes × scopes) for each, and the scopes'
// merged Samplers then hold at most T / lanes. A limit below 512 gives a
// coarse sample; one above 4,096 rarely changes the layouts learned.
//
// A Sampler is not safe for concurrent use. After an error it is as it
// was before the call.
type Sampler struct {
	limit, heavyLimit int

	// id names the Sampler, and version counts the changes made to it.
	id, version uint64

	// uniform is a heap whose top is the highest priority it holds, the
	// first to leave; rejected is the lowest priority left out of it, nil
	// while none was.
	uniform  sampleHeap
	rejected *sampleItem

	// heavy is in order of size, the largest first.
	heavy []sampleItem

	// rest holds the ineligible files until partial, from when the
	// Sampler no longer holds every file.
	rest    []sampleItem
	partial bool

	files, eligible Measure
	unnamed         int64
	reasons         map[string]bool
	largest         []Example
}

// NewSampler returns an empty Sampler whose uniform sample holds at most
// limit names, limit taken between 1 and InferenceSampleK.
func NewSampler(limit int) *Sampler {
	limit = min(max(limit, 1), InferenceSampleK)
	return &Sampler{limit: limit, heavyLimit: min(heavySlots, limit/2), id: samplers.Add(1)}
}

// Add feeds the Sampler one file of a Bucket: its whole key and its size,
// or UnknownLength. An error is a negative size or, as usage.ErrSizeOverflow,
// a sum of sizes past the largest int64.
func (s *Sampler) Add(key string, size int64) error {
	if size < UnknownLength {
		return errors.New("negative size")
	}
	m := Measure{Count: 1, Size: max(size, 0)}
	if size == UnknownLength {
		m.Unsized = 1
	}
	return s.add(key, m)
}

// Limit reports the most names the Sampler's uniform sample holds.
func (s *Sampler) Limit() int {
	return s.limit
}

// Reduce lowers the Sampler's limit to limit, taken between 1 and its
// own: it then holds what one of that limit fed the same files would, in
// room for that limit. The names of lowest priority are a prefix of
// priority order, and the heavy files of size order, so cutting either
// down loses nothing that the lower limit keeps.
func (s *Sampler) Reduce(limit int) {
	limit = min(max(limit, 1), s.limit)
	if limit == s.limit {
		return
	}
	s.version++
	s.limit, s.heavyLimit = limit, min(heavySlots, limit/2)
	for len(s.uniform) > limit {
		lost := heap.Pop(&s.uniform).(sampleItem)
		s.rejected = &lost
	}
	// A heap copied in order is still a heap.
	s.uniform = append(make(sampleHeap, 0, len(s.uniform)), s.uniform...)
	if len(s.heavy) > s.heavyLimit {
		s.heavy = slices.Clone(s.heavy[:s.heavyLimit])
	}
	if s.files.Count > int64(limit) {
		s.drop()
	}
}

// Retained reports how many names s holds, at most its limit and 32.
func (s *Sampler) Retained() int {
	return len(s.uniform) + len(s.heavy) + len(s.rest)
}

// Complete reports whether the Sampler holds every file fed to it, so that
// a summary of it counts every file (Rules.Summarize).
func (s *Sampler) Complete() bool {
	return !s.partial
}

func (s *Sampler) complete() bool {
	return !s.partial
}

// overflows reports whether a + b is past the largest int64.
func overflows(a, b Measure) bool {
	addM(&a, b)
	return a.bad
}

// add feeds a file whose measure m counts one file.
func (s *Sampler) add(key string, m Measure) error {
	if overflows(s.files, m) {
		return usage.ErrSizeOverflow
	}
	s.version++
	x := m.example(key)
	why, ok := eligible(key, x.Size)
	if ok {
		d := digest(key)
		s.addItem(sampleItem{x: x, hash: [16]byte(d[:16])})
		return nil
	}
	s.count(x, m, why)
	switch why {
	case "unnamed":
		s.unnamed++
	case "literal":
	default:
		s.reason(why)
	}
	if len(key) > storedKeyBytes {
		s.drop()
	}
	if s.complete() {
		x.Key = strings.Clone(key)
		s.rest = append(s.rest, sampleItem{x: x})
	}
	return nil
}

func (s *Sampler) reason(why string) {
	if s.reasons == nil {
		s.reasons = map[string]bool{}
	}
	s.reasons[why] = true
}

// drop makes the Sampler partial: it no longer holds every file.
func (s *Sampler) drop() {
	s.partial, s.rest = true, nil
}

// count counts a file fed, eligible or not, why being the reason that it
// is not.
func (s *Sampler) count(x Example, m Measure, why string) {
	addM(&s.files, m)
	if s.files.Count > int64(s.limit) {
		s.drop()
	}
	s.observeLargest(x, why)
}

// addItem feeds an eligible file whose priority v holds; its key is
// cloned once where the Sampler keeps it.
func (s *Sampler) addItem(v sampleItem) {
	m := v.measure()
	s.count(v.x, m, "")
	addM(&s.eligible, m)
	heavy, uniform := s.heavier(v), s.admits(v)
	if heavy || uniform {
		v.x.Key = strings.Clone(v.x.Key)
	}
	if heavy {
		s.keepHeavy(v)
	}
	if uniform {
		s.keepUniform(v)
	}
}

// keepHeavy keeps an eligible file of priority v among the heavy files
// where it is one of them.
func (s *Sampler) keepHeavy(v sampleItem) {
	if !s.heavier(v) {
		return
	}
	i := sort.Search(len(s.heavy), func(i int) bool { return heavyLess(v, s.heavy[i]) })
	s.heavy = slices.Insert(s.heavy, i, v)
	if len(s.heavy) > s.heavyLimit {
		s.heavy[s.heavyLimit] = sampleItem{}
		s.heavy = s.heavy[:s.heavyLimit]
	}
}

// admits reports whether v's priority is below every priority left out
// of the uniform sample. The retained set is a prefix of priority order:
// once a name is left out, no name of a later priority enters.
func (s *Sampler) admits(v sampleItem) bool {
	return s.rejected == nil || sampleLess(v, *s.rejected)
}

// keepUniform keeps an eligible file of priority v in the uniform sample
// where its priority is among the limit lowest.
func (s *Sampler) keepUniform(v sampleItem) {
	if !s.admits(v) {
		return
	}
	if len(s.uniform) == s.limit {
		// Keep the better of v and the worst name held, without growing
		// the heap, and leave out the other.
		if sampleLess(v, s.uniform[0]) {
			v, s.uniform[0] = s.uniform[0], v
			heap.Fix(&s.uniform, 0)
		}
		s.reject(v)
		return
	}
	if len(s.uniform) == cap(s.uniform) && cap(s.uniform) >= s.limit/2 {
		s.uniform = append(make(sampleHeap, 0, s.limit+1), s.uniform...)
	}
	heap.Push(&s.uniform, v)
}

// reject makes v the lowest priority left out of the uniform sample, in
// the one item the Sampler keeps for it.
func (s *Sampler) reject(v sampleItem) {
	if s.rejected == nil {
		s.rejected = new(sampleItem)
	}
	*s.rejected = v
}

// heavier reports whether v enters the heavy files: while they are fewer
// than their slots every file does.
func (s *Sampler) heavier(v sampleItem) bool {
	return len(s.heavy) < s.heavyLimit || s.heavyLimit > 0 && heavyLess(v, s.heavy[len(s.heavy)-1])
}

// heavyLess orders the heavy files: the larger first, and of two of one
// size the one of lower priority by the second half of the hash. Which
// files of a tied size are heavy then does not depend on which of them
// the uniform sample holds, so the uniform names that are not heavy
// remain a uniform sample of the files that are not.
func heavyLess(a, b sampleItem) bool {
	if a.x.Size != b.x.Size {
		return a.x.Size > b.x.Size
	}
	if c := slices.Compare(a.hash[8:], b.hash[8:]); c != 0 {
		return c < 0
	}
	return sampleLess(a, b)
}

// observeLargest keeps the four largest files fed, as a summary's
// sidebars do; an unnamed file, and one whose key is longer than a
// Sampler keeps, is kept without its name.
func (s *Sampler) observeLargest(x Example, why string) {
	if len(s.largest) == 4 && x.Size < s.largest[3].Size {
		return
	}
	if why == "unnamed" || len(x.Key) > storedKeyBytes {
		x.omitted = digest(x.Key)
		x.Key = ""
	}
	s.largest = topEx(s.largest, x, 4, bySize)
}

// Merge adds to s what other was fed, other being fed files that s was
// not, and leaves other as it was. The two must be distinct, and their sums
// of sizes must fit an int64. The union takes the lower of their limits
// (Reduce).
func (s *Sampler) Merge(other *Sampler) error {
	switch {
	case other == nil:
		return errors.New("merge of no sample")
	case other == s:
		return errors.New("merge of a sample into itself")
	}
	if overflows(s.files, other.files) {
		return usage.ErrSizeOverflow
	}
	s.Reduce(other.limit)
	s.version++
	addM(&s.files, other.files)
	addM(&s.eligible, other.eligible)
	s.unnamed += other.unnamed
	for why := range other.reasons {
		s.reason(why)
	}
	for _, x := range other.largest {
		s.largest = topEx(s.largest, x, 4, bySize)
	}
	if other.partial || s.files.Count > int64(s.limit) {
		s.drop()
	}
	if s.complete() {
		s.rest = append(s.rest, other.rest...)
	}

	// The union keeps its limit lowest priorities, and none at or past a
	// priority that either part left out. Keys are shared, not cloned:
	// they do not change.
	if other.rejected != nil && (s.rejected == nil || sampleLess(*other.rejected, *s.rejected)) {
		r := *other.rejected
		s.rejected = &r
		for len(s.uniform) > 0 && !sampleLess(s.uniform[0], r) {
			heap.Pop(&s.uniform)
		}
	}
	for _, v := range other.uniform {
		s.keepUniform(v)
	}
	for _, v := range other.heavy {
		s.keepHeavy(v)
	}
	return nil
}

func cmpBy(less func(a, b sampleItem) bool, a, b sampleItem) int {
	switch {
	case less(a, b):
		return -1
	case less(b, a):
		return 1
	}
	return 0
}

// training returns the names that discovery learns the scope prefix from,
// relative to it and in key order, with the count of the scope's eligible
// names they stand for and the bytes that learning may hold. A complete
// Sampler gives every name that is eligible relative to the prefix;
// otherwise the heavy files and the uniform sample after them, to the
// limit, and reasons gets sample_limit where they are not every eligible
// name.
func (s *Sampler) training(prefix string, reasons map[string]bool) (sampleHeap, int64, int, error) {
	relative := func(it sampleItem) (sampleItem, error) {
		key, ok := strings.CutPrefix(it.x.Key, prefix)
		if !ok {
			return it, fmt.Errorf("sampled key %q is outside the scope %q", it.x.Key, prefix)
		}
		it.x.Key = key
		return it, nil
	}
	var items sampleHeap
	var count int64
	if s.complete() {
		for _, it := range slices.Concat(s.uniform, s.rest) {
			it, err := relative(it)
			if err != nil {
				return nil, 0, 0, err
			}
			if _, ok := eligible(it.x.Key, it.x.Size); ok {
				items = append(items, it)
			}
		}
		count = int64(len(items))
	} else {
		items = slices.Clone(s.uniform)
		slices.SortFunc(items, func(a, b sampleItem) int { return cmpBy(sampleLess, a, b) })
		if int64(len(items)) < s.eligible.Count {
			// Count a sampled object once if both criteria selected it.
			for _, it := range s.heavy {
				i := sort.Search(len(items), func(i int) bool { return !sampleLess(items[i], it) })
				if i < len(items) && !sampleLess(it, items[i]) {
					items = slices.Delete(items, i, i+1)
				}
			}
			keep := min(len(items), s.limit-len(s.heavy))
			clear(items[keep:])
			items = slices.Insert(items[:keep], 0, s.heavy...)
			reasons["sample_limit"] = true
		}
		for i, it := range items {
			var err error
			if items[i], err = relative(it); err != nil {
				return nil, 0, 0, err
			}
		}
		count = s.eligible.Count
	}

	// Reserve both backing arrays, the largest possible heavy keys and
	// the eviction barrier; 192 bytes covers a sampleItem and allocator
	// rounding on the supported 64-bit reader. Then reserve space for
	// cohort maps, normalized shapes, labels and parent cursors: long
	// names can be present in several normalized and escaped forms at once.
	used := (s.limit+s.heavyLimit+8)*192 + (s.heavyLimit+4)*(TemplateKeyBytes+32) + 8192
	for _, it := range slices.Concat(s.uniform, s.rest) {
		used += 16 + len(it.x.Key) + (len(it.x.Key)+3)/4
	}
	for _, it := range items {
		used += 640 + 5*len(it.x.Key) + 16*max(0, len(it.x.Key)-192) + 48*strings.Count(it.x.Key, "/")
	}

	slices.SortFunc(items, func(a, b sampleItem) int { return strings.Compare(a.x.Key, b.x.Key) })
	return items, count, used, nil
}

// sampleItem is a sampled file: its name, size and length as Example
// holds them, and its sampling priority, the first 128 bits of the SHA-256
// of its key. Two keys whose priorities are equal are ordered by key.
type sampleItem struct {
	x    Example
	hash [16]byte
}

// measure is the Measure of the one file it.
func (it sampleItem) measure() Measure {
	m := Measure{Count: 1, Size: max(it.x.Size, 0), Length: max(it.x.Length, 0)}
	if it.x.Size < 0 {
		m.Unsized = 1
	}
	if it.x.Length < 0 {
		m.Unlengthed = 1
	}
	return m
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

// digest is the SHA-256 of key, which may be borrowed, taken without
// allocating a byte slice for a key of eligible length.
func digest(key string) [32]byte {
	var buffer [TemplateKeyBytes]byte
	if len(key) <= len(buffer) {
		n := copy(buffer[:], key)
		return sha256.Sum256(buffer[:n])
	}
	d := sha256.New()
	for len(key) > 0 {
		n := copy(buffer[:], key)
		d.Write(buffer[:n])
		key = key[n:]
	}
	var sum [32]byte
	d.Sum(sum[:0])
	return sum
}
