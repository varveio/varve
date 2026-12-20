// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"crypto/sha256"
	"slices"
	"strings"
)

type tally struct {
	stats []fieldCounter
	equal []capturePair

	m        Measure
	fields   []Evidence
	examples []string
	bag      bags

	// members counts a repeated-folder row's files by member folder.
	members map[string]int64

	// files is an estimate's files in the row, unrounded; m counts them
	// rounded (Rules.Summarize).
	files float64
}

type capturePair struct {
	first, second int
}

// Only an equal pair on the first path can survive a complete recount.
func (t *tally) checkEquality(dirs []part, leaf []string, fixed []string) {
	if len(fixed) < 2 || t.m.Count > 0 && len(t.equal) == 0 {
		return
	}

	var values [TemplateMaxFields]string
	n := 0
	for _, dir := range dirs {
		n += copy(values[n:], dir.values)
	}
	copy(values[n:], leaf)

	if t.m.Count == 0 {
		for j, guard := range fixed {
			if guard != "" {
				continue
			}
			for i := range j {
				if fixed[i] == "" && values[i] == values[j] {
					t.equal = append(t.equal, capturePair{i, j})
				}
			}
		}
		return
	}

	t.equal = slices.DeleteFunc(t.equal, func(p capturePair) bool { return values[p.first] != values[p.second] })
}

func join(a, b Evidence) Evidence {
	if a.Type == "" {
		return b
	}
	if a.Type == "SHORT_CODE" && a.Codes != b.Codes {
		a.Codes = joinCodes(a.Codes, b.Codes)
	}
	a.Type = widen(a.Type, b.Type)
	if a.Type != "SHORT_CODE" {
		a.Codes = ""
	}
	a.Multiple = a.Multiple || b.Multiple || a.Complete != b.Complete || a.Min != b.Min || a.Max != b.Max || a.longDigest != b.longDigest
	a.Complete = a.Complete && b.Complete
	if !a.Complete {
		a.Min = ""
		a.Max = ""
		if slices.Compare(b.longDigest[:], a.longDigest[:]) < 0 {
			a.longDigest = b.longDigest
		}
		return a
	}
	if lessValue(b.Min, a.Min) {
		a.Min = b.Min
	}
	if lessValue(a.Max, b.Max) {
		a.Max = b.Max
	}
	return a
}

// includeBytes keeps the byte order alongside number and instant order.
// The fixed-width decimal fast path leaves both nil: seed them from the
// ordinary endpoints as soon as any other spelling joins the field.
func (s *fieldCounter) includeBytes(prev Evidence, lo, hi string) {
	if s.byteMin == nil {
		s.byteMin, s.byteMax = []byte(prev.Min), []byte(prev.Max)
	}
	if lo < string(s.byteMin) {
		s.byteMin = append(s.byteMin[:0], lo...)
	}
	if hi > string(s.byteMax) {
		s.byteMax = append(s.byteMax[:0], hi...)
	}
}

func (t *tally) merge(b *tally) {
	// A lane that counted none has no evidence to hold the others to.
	if b.m.Count == 0 && !b.m.bad {
		return
	}
	if t.m.Count == 0 {
		t.equal = b.equal
	} else {
		t.equal = slices.DeleteFunc(t.equal, func(pair capturePair) bool { return !slices.Contains(b.equal, pair) })
	}

	if t.stats == nil {
		t.stats = b.stats
	} else {
		for i, s := range b.stats {
			t.stats[i].merge(s)
			if t.stats[i].maxWidth > TemplateValueBytes {
				continue
			}
			if s.byteMin != nil {
				t.stats[i].includeBytes(t.fields[i], string(s.byteMin), string(s.byteMax))
			} else {
				t.stats[i].includeBytes(t.fields[i], b.fields[i].Min, b.fields[i].Max)
			}
		}
	}

	addM(&t.m, b.m)
	t.files += b.files
	for member, n := range b.members {
		if t.members == nil {
			t.members = map[string]int64{}
		}
		t.members[member] += n
	}
	for _, s := range b.examples {
		t.examples = example(t.examples, s)
	}
	t.bag.merge(b.bag)
	if t.fields == nil {
		t.fields = slices.Clone(b.fields)
	} else {
		for i, f := range b.fields {
			t.fields[i] = join(t.fields[i], f)
		}
	}
}

var types = [256]string{'e': "SHORT_CODE", 'i': "COUNTER", oneDigit: "COUNTER", 'c': "SHORT_CODE", prefixCode: "SHORT_CODE", upperCode: "SHORT_CODE", 't': "ISO_TIMESTAMP", 'l': "LOCAL_TIMESTAMP", 'n': "COUNTER", 's': "HEX_SHARD", 'h': "HEX_ID", 'g': "HEX_ID", 'u': "UUID", 'y': "YEAR", 'd': "DATE_ISO", 'D': "DATE_COMPACT", 'p': "VAR", 'w': "CATEGORICAL", 'f': "VAR", 'r': "RELATIVE_PATH", idKind: "VAR"}

// idValueType is the type of a value of an id capture, as the scan would
// type it whole: a hex id where it is one (hexID), a word where it has no
// digit, and a name otherwise. A field of ids takes the type its values
// share (widen), so that ids that are all hex show as hex ids do.
func idValueType(v string) string {
	switch {
	case hexID(v):
		return "HEX_ID"
	case !strings.ContainsAny(v, "0123456789"):
		return "CATEGORICAL"
	}
	return "VAR"
}

func observeFields(t *tally, parts []part, idx int) {
	for _, p := range parts {
		shape := p.shape
		for _, v := range p.values {
			i := strings.IndexByte(shape, 0)
			typ := types[shape[i+1]]
			if shape[i+1] == idKind {
				typ = idValueType(v)
			}
			if idx < len(t.fields) && shape[i+1] == 'n' && (t.stats == nil || t.stats[idx].byteMin == nil) {
				f := &t.fields[idx]
				if f.Complete && typ == f.Type && len(v) == len(f.Min) && len(v) == len(f.Max) {
					f.Multiple = f.Multiple || v != f.Min
					if v < f.Min {
						f.Min = strings.Clone(v)
					}
					if v > f.Max {
						f.Max = strings.Clone(v)
					}
					idx++
					shape = shape[i+2:]
					continue
				}
			}
			f := constant(v, typ)
			if t.stats != nil && typ == "COUNTER" && !f.Complete {
				f = Evidence{Type: typ, Complete: true, Min: v, Max: v}
			}
			if shape[i+1] == 'p' {
				n := strings.TrimSuffix(shape[:i], "=")
				f.Name = &n
			}
			if idx == len(t.fields) {
				if f.Complete {
					f.Min = strings.Clone(v)
					f.Max = f.Min
				}
				t.fields = append(t.fields, f)
			} else {
				prev := t.fields[idx]
				next := join(prev, f)
				if t.stats != nil && next.Complete && len(v) <= TemplateValueBytes {
					t.stats[idx].includeBytes(prev, v, v)
				}
				if next.Min != prev.Min {
					next.Min = strings.Clone(next.Min)
				}
				if next.Max != prev.Max {
					next.Max = strings.Clone(next.Max)
				}
				t.fields[idx] = next
			}
			idx++
			shape = shape[i+2:]
		}
	}
}

// A blank list after overflow stays blank on every later merge.
func joinCodes(a, b string) string {
	if a == "" || b == "" {
		return ""
	}
	v := strings.Split(a+","+b, ",")
	slices.Sort(v)
	v = slices.Compact(v)
	if len(v) > 4 {
		return ""
	}
	return strings.Join(v, ",")
}

func constant(v, typ string) Evidence {
	if typ == "DATE_ISO" && strings.Contains(v, "T") {
		typ = "TIMESTAMP_TEXT"
	}
	if typ == "SHORT_CODE" {
		return Evidence{Type: typ, Min: v, Max: v, Complete: true, Codes: strings.Clone(v)}
	}
	if len(v) > TemplateValueBytes {
		return Evidence{Type: typ, longDigest: sha256.Sum256([]byte(v))}
	}
	return Evidence{Type: typ, Min: v, Max: v, Complete: true}
}

func widen(a, b string) string {
	if a == b {
		return a
	}
	numeric := func(t string) bool { return t == "COUNTER" || t == "YEAR" || t == "DATE_COMPACT" || t == "HEX_ID" }
	if numeric(a) && numeric(b) {
		if a == "HEX_ID" || b == "HEX_ID" {
			return "HEX_ID"
		}
		return "COUNTER"
	}
	return "VAR"
}
