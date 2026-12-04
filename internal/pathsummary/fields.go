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

// ValueFrequency counts matched path names carrying a field value.
type ValueFrequency struct {
	Value string `json:"value"`
	Paths int64  `json:"paths"`
}

// FieldStatistics describes observations across all names matching the row.
type FieldStatistics struct {
	Width        int              `json:"fixed_width,omitempty"`
	CompleteDays bool             `json:"-"`
	Timestamp    bool             `json:"calendar_timestamp,omitempty"`
	Distinct     int              `json:"distinct,omitempty"`
	MoreThan     int              `json:"distinct_more_than,omitempty"`
	Top          []ValueFrequency `json:"top,omitempty"`
	IntegerSpan  json.Number      `json:"integer_span,omitempty"`
	Range        string           `json:"range_status,omitempty"`
}

type fieldCounter struct {
	// Consecutive names commonly repeat a directory capture or timestamp.
	// Own the spelling here so the cache cannot pin an inventory reader block.
	last               [16]byte
	lastLength         int
	lastCount          *int64
	invalidTimestamp   bool
	counts             map[string]*int64
	blocks             map[uint64]uint64
	capped, provenGap  bool
	anchor             uint64
	observations       int64
	minWidth, maxWidth int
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
	s.counts[strings.Clone(v)] = &n
}

func (s *fieldCounter) block(k, mask uint64) {
	if s.provenGap {
		return
	}
	if s.blocks == nil {
		s.blocks = make(map[uint64]uint64)
	}
	s.blocks[k] |= mask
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
	if !numeric || seen || s.provenGap {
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
	if s.blocks == nil {
		s.anchor = n
	}
	// Circular distance is a lower bound on the distance between the original integers.
	if min(n-s.anchor, s.anchor-n) >= scopeNames {
		s.provenGap = true
		s.blocks = nil
		return
	}
	s.block(n/64, 1<<(n%64))
}

func (s *fieldCounter) merge(b fieldCounter) {
	s.invalidTimestamp = s.invalidTimestamp || b.invalidTimestamp
	if b.observations > 0 && (s.observations == 0 || b.minWidth < s.minWidth) {
		s.minWidth = b.minWidth
	}
	s.observations += b.observations
	s.maxWidth = max(s.maxWidth, b.maxWidth)
	if b.capped {
		s.capped = true
		s.counts = nil
	}
	for v, n := range b.counts {
		s.count(v, *n)
	}
	if b.provenGap {
		s.provenGap = true
		s.blocks = nil
	}
	for k, m := range b.blocks {
		s.block(k, m)
	}
}

func (s fieldCounter) summary(f Evidence) *FieldStatistics {
	r := &FieldStatistics{}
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
	r.Range = "incomplete"
	if s.provenGap || span.Cmp(big.NewInt(s.observations)) > 0 {
		return r
	}
	var n int64
	for _, mask := range s.blocks {
		n += int64(bits.OnesCount64(mask))
	}
	if span.Cmp(big.NewInt(n)) == 0 {
		r.Range = "complete"
	}
	return r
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
