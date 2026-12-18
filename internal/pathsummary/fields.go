// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"math/big"
	"math/bits"
	"sort"
	"strconv"
	"strings"
	"time"
)

const distinctCap = 256

// rangeChunks bounds the evidence a field keeps of which numbers it has:
// a bit for each number, in chunks of 4,096 consecutive numbers, each
// about 550 bytes. 1,024 chunks check a range of up to 4,194,304 numbers
// in about 560 KB, however many files are counted. A count holds a field
// for each numeric part of each of its rows, at most 50 rows of 16 parts,
// so one count's fields hold at most about 450 MB, and a field reaches its
// bound only with numbers in 1,024 chunks, from at least 1,024 files. A
// field whose numbers fill more chunks gives the evidence up
// (fieldCounter.unchecked): its range is not checked for missing numbers,
// unless one is missing anyway because the range holds more numbers
// than the field has files.
const (
	rangeChunks    = 1024
	rangeChunkSize = 4096
)

// ValueFrequency counts matched path names carrying a field value.
type ValueFrequency struct {
	Value string `json:"value"`
	Paths int64  `json:"paths"`
}

// FieldStatistics describes observations across all names matching the row.
type FieldStatistics struct {
	Width        int              `json:"fixed_width,omitempty"`
	CompleteDays bool             `json:"-"`
	Overlong     bool             `json:"overlong,omitempty"` // a value longer than TemplateValueBytes; an answer then gives no endpoints
	Timestamp    bool             `json:"calendar_timestamp,omitempty"`
	Distinct     int              `json:"distinct,omitempty"`
	MoreThan     int              `json:"distinct_more_than,omitempty"`
	Top          []ValueFrequency `json:"top,omitempty"`
	IntegerSpan  json.Number      `json:"integer_span,omitempty"`
	Range        string           `json:"range_status,omitempty"`
	// Missing is how many whole numbers of the range no name has, where
	// that is known exactly: 0 for a complete range.
	Missing *int64 `json:"missing_count,omitempty"`
}

// fieldCounter counts one field's values. Its chunks hold the numbers
// seen until a wide gap or the chunk limit makes it give them up.
type fieldCounter struct {
	// Consecutive names commonly repeat a directory capture or timestamp.
	// Own the spelling here so the cache cannot pin an inventory reader block.
	last              [16]byte
	lastLength        int
	lastCount         *int64
	invalidTimestamp  bool
	counts            map[string]*int64
	chunks            map[uint64]*[64]uint64
	capped, unchecked bool
	anchor            uint64
	observations      int64

	// bound is the most names of the scope the field is counted over,
	// the same in every lane of one count.
	bound              uint64
	minWidth, maxWidth int

	// A field may mix numbers with text, even after its counts are lost.
	// For fixed-width counters the ordinary extrema already give byte order.
	byteMin, byteMax []byte
}

func (s *fieldCounter) count(v string, n int64) {
	if s.capped {
		return
	}
	if c, ok := s.counts[v]; ok {
		*c += n
		return
	}
	if len(s.counts) == distinctCap {
		s.capped = true
		s.counts = nil
		return
	}
	if s.counts == nil {
		s.counts = make(map[string]*int64)
	}
	s.counts[strings.Clone(v)] = new(n)
}

// mark sets the bits of mask in word word of chunk chunk, each the bit of
// a number seen.
func (s *fieldCounter) mark(chunk uint64, word int, mask uint64) {
	if s.unchecked {
		return
	}
	c := s.chunks[chunk]
	if c == nil {
		if len(s.chunks) == rangeChunks {
			s.unchecked = true
			s.chunks = nil
			return
		}
		if s.chunks == nil {
			s.chunks = make(map[uint64]*[64]uint64)
		}
		c = new([64]uint64)
		s.chunks[chunk] = c
	}
	c[word] |= mask
}

func (s *fieldCounter) add(v string, numeric bool, scopeNames uint64, count int64) {
	// An empty value has width 0, so the first value is known by the
	// observations and not by the width.
	first := s.observations == 0
	s.observations += count
	if s.lastLength > 0 && len(v) == s.lastLength && v == string(s.last[:s.lastLength]) {
		if s.lastCount != nil {
			*s.lastCount += count
		}
		return
	}
	if first || len(v) < s.minWidth {
		s.minWidth = len(v)
	}
	s.maxWidth = max(s.maxWidth, len(v))
	_, seen := s.counts[v]
	s.count(v, count)
	s.lastLength = 0
	if len(v) <= len(s.last) {
		s.lastLength = copy(s.last[:], v)
		s.lastCount = s.counts[v]
	}
	if !seen && len(v) == 14 && numeric && !s.invalidTimestamp {
		_, err := time.Parse("20060102150405", v)
		s.invalidTimestamp = err != nil
	}
	if !numeric || seen || s.unchecked {
		return
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		// Only residues are needed. A span reaching 2^64 exceeds every possible path count.
		wide, ok := new(big.Int).SetString(v, 10)
		if !ok {
			return
		}
		n = wide.Uint64()
	}
	if s.chunks == nil {
		s.anchor = n
	}
	s.bound = max(s.bound, scopeNames)
	// A span longer than the file count proves a gap; one chunk's worth
	// of numbers more is kept so that a small gap is still counted.
	// Circular distance is a lower bound on the distance between the
	// integers.
	if min(n-s.anchor, s.anchor-n) >= scopeNames+rangeChunkSize {
		s.unchecked = true
		s.chunks = nil
		return
	}
	s.mark(n/rangeChunkSize, int(n/64%64), 1<<(n%64))
}

func (s *fieldCounter) merge(b fieldCounter) {
	s.invalidTimestamp = s.invalidTimestamp || b.invalidTimestamp
	if b.observations > 0 && (s.observations == 0 || b.minWidth < s.minWidth) {
		s.minWidth = b.minWidth
	}
	s.observations += b.observations
	s.bound = max(s.bound, b.bound)
	s.maxWidth = max(s.maxWidth, b.maxWidth)
	if b.capped {
		s.capped = true
		s.counts = nil
	}
	for v, n := range b.counts {
		s.count(v, *n)
	}
	if s.unchecked || b.unchecked {
		s.unchecked = true
		s.chunks = nil
		return
	}
	for k, c := range b.chunks {
		for i, m := range c {
			if m != 0 {
				s.mark(k, i, m)
			}
		}
	}
}

func (s fieldCounter) summary(f Evidence) *FieldStatistics {
	// A zero-padded counter can be longer than both of its endpoints.
	r := &FieldStatistics{Overlong: s.maxWidth > TemplateValueBytes}
	if s.minWidth == s.maxWidth {
		r.Width = s.minWidth
		r.Timestamp = r.Width == 14 && !s.invalidTimestamp && f.Type == "COUNTER"
	}
	if s.capped {
		r.MoreThan = distinctCap
	} else {
		r.Distinct = len(s.counts)
		for v, n := range s.counts {
			r.Top = append(r.Top, ValueFrequency{v, *n})
		}
		sort.Slice(r.Top, func(i, j int) bool {
			a, b := r.Top[i], r.Top[j]
			if a.Paths != b.Paths {
				return a.Paths > b.Paths
			}
			return a.Value < b.Value
		})
		r.Top = r.Top[:min(5, len(r.Top))]
	}
	// Decimal spans include impossible dates at month boundaries. Prove
	// calendar continuity separately using the exact recounted spellings.
	if f.Complete && !s.capped && (f.Type == "DATE_COMPACT" || f.Type == "DATE_ISO") {
		layout := "20060102"
		if f.Type == "DATE_ISO" {
			layout = "2006-01-02"
		}
		first, err := time.Parse(layout, f.Min)
		if err == nil && r.Distinct > 0 && first.AddDate(0, 0, r.Distinct-1).Format(layout) == f.Max {
			r.CompleteDays = true
			for i := range r.Distinct {
				if s.counts[first.AddDate(0, 0, i).Format(layout)] == nil {
					r.CompleteDays = false
					break
				}
			}
		}
	}
	if !f.Complete || f.Type != "COUNTER" && f.Type != "YEAR" && f.Type != "DATE_COMPACT" {
		return r
	}
	lo, ok := new(big.Int).SetString(f.Min, 10)
	hi, valid := new(big.Int).SetString(f.Max, 10)
	if !ok || !valid {
		return r
	}
	span := new(big.Int).Add(new(big.Int).Sub(hi, lo), big.NewInt(1))
	r.IntegerSpan = json.Number(span.String())
	// A range of more numbers than files has one missing, whatever the
	// evidence kept.
	if span.Cmp(big.NewInt(s.observations)) <= 0 {
		if s.unchecked {
			r.Range = "unchecked"
			return r
		}
		if span.Cmp(big.NewInt(s.numbers())) == 0 {
			r.Range = "complete"
			r.Missing = new(int64)
			return r
		}
	}
	r.Range = "incomplete"
	r.Missing = s.missing(span)
	return r
}

// numbers is how many different numbers the chunks hold.
func (s fieldCounter) numbers() int64 {
	var n int64
	for _, c := range s.chunks {
		for _, m := range c {
			n += int64(bits.OnesCount64(m))
		}
	}
	return n
}

// missing is how many numbers of a range of span numbers no value has,
// or nil where that is not known exactly: from the values themselves when
// they were all kept, two spellings such as 01 and 1 being one number,
// or else from the chunks while they hold every number, below 2^64 apart.
func (s fieldCounter) missing(span *big.Int) *int64 {
	var seen *big.Int
	if !s.capped {
		numbers := map[string]bool{}
		for v := range s.counts {
			n, ok := new(big.Int).SetString(v, 10)
			if !ok {
				return nil
			}
			numbers[n.String()] = true
		}
		seen = big.NewInt(int64(len(numbers)))
	} else {
		// A lane gives up its chunks for a number that far from its
		// first. Where no lane need have, none did: the chunks then hold
		// every number on any split, and otherwise give no count.
		if s.unchecked || !span.IsUint64() || span.Uint64() > s.bound+rangeChunkSize {
			return nil
		}
		seen = big.NewInt(s.numbers())
	}
	missing := new(big.Int).Sub(span, seen)
	if missing.Sign() <= 0 || !missing.IsInt64() {
		return nil
	}
	n := missing.Int64()
	return &n
}

func (t *tally) countFields(parts []part, idx int, fixed []string, scopeNames uint64, count int64) {
	for _, p := range parts {
		shape := p.shape
		for _, v := range p.values {
			i := strings.IndexByte(shape, 0)
			if fixed[idx] == "" {
				kind := shape[i+1]
				t.stats[idx].add(v, kind == 'i' || kind == 'n' || kind == 'y' || kind == 'D', scopeNames, count)
			}
			idx++
			shape = shape[i+2:]
		}
	}
}
