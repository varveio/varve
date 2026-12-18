// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A token is a run of letters and digits in a file name's stem, bounded by
// any other character. The scanner reads numbers, dates, hex ids and codes
// inside tokens; what it leaves literal, or reads in pieces, can still be
// one id that varies along a family of names: an id in an alphabet that is
// not hexadecimal (9VXXA7HFT3RT5S69), a tile (01GDM), a short hex id (39f,
// bef, 391). The id reading, kind 'k', reads each token whole as one
// capture, so that such siblings share a shape. Discovery takes a family
// in it only where the values are ids (idFamilies); a row learned in it
// matches a name read the same way (readTokens).
const idKind = 'k'

// Classes of the bytes of a name for the id reading.
const (
	otherByte  = 0
	letterByte = 'l'
	digitByte  = 'd'
)

// byteClasses classifies each byte of s: an ASCII digit, a letter (an
// ASCII letter, or every byte of a character that Unicode calls a letter
// or a mark), or other: punctuation, symbols, emoji, digits of other
// scripts, which stay literal and bound tokens. A character is never
// split.
func byteClasses(s string) []byte {
	cls := make([]byte, len(s))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case digit(c):
			cls[i] = digitByte
			i++
		case letter(c):
			cls[i] = letterByte
			i++
		case c < utf8.RuneSelf:
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsMark(r)) {
				for k := i; k < i+size; k++ {
					cls[k] = letterByte
				}
			}
			i += size
		}
	}
	return cls
}

type captureSpan struct {
	at, end int
	kind    byte
	value   string
}

// numberKind reports whether a capture of the scan is a plain number,
// which the id reading takes into a token.
func numberKind(kind byte) bool { return kind == 'n' || kind == 'i' || kind == oneDigit }

// idReading is the id reading of s, a file name whose scan is p: each
// token of the stem becomes one 'k' capture, letters, digits or both,
// unless the scan reads it whole as captures other than plain numbers and
// short codes ('e'): a date, a year, a hex id or an accession stays. A
// capture of p that spans more than one token (a date, a UUID) stays,
// and the reading reads around it. Where no token changes it returns p. It
// reads s and p only, so a name has one reading in every sample and count.
func idReading(s string, p part) part {
	if !readable(s) {
		return p
	}
	cls := byteClasses(s)
	var spans []captureSpan
	at, k := 0, 0
	for i := 0; i < len(p.shape); i++ {
		if p.shape[i] != 0 {
			at++
			continue
		}
		v := p.values[k]
		spans = append(spans, captureSpan{at, at + len(v), p.shape[i+1], v})
		at += len(v)
		k++
		i++
	}
	crossing := func(sp captureSpan) bool {
		for i := sp.at; i < sp.end; i++ {
			if cls[i] == otherByte {
				return true
			}
		}
		return false
	}
	end := len(s) - len(suffix(s))

	var b strings.Builder
	var values []string
	changed := false
	si := 0
	emit := func(sp captureSpan) {
		b.WriteByte(0)
		b.WriteByte(sp.kind)
		values = append(values, sp.value)
	}
	for i := 0; i < len(s); {
		if i >= end {
			// The extension, which the scan leaves literal.
			b.WriteString(s[i:])
			break
		}
		if si < len(spans) && spans[si].at == i && crossing(spans[si]) {
			emit(spans[si])
			i = spans[si].end
			si++
			continue
		}
		if cls[i] == otherByte {
			b.WriteByte(s[i])
			i++
			continue
		}
		// The token runs to the next byte outside one, or to a capture
		// that spans tokens.
		j := i
		for j < end && cls[j] != otherByte {
			j++
		}
		for x := si; x < len(spans) && spans[x].at < j; x++ {
			if spans[x].at >= i && crossing(spans[x]) {
				j = spans[x].at
				break
			}
		}
		first := si
		for si < len(spans) && spans[si].end <= j {
			si++
		}
		inner := spans[first:si]
		// A token that the scan reads whole as captures that are not plain
		// numbers or short codes keeps them.
		kept := len(inner) > 0
		covered := i
		for _, sp := range inner {
			kept = kept && sp.at == covered && sp.kind != 'e' && !numberKind(sp.kind)
			covered = sp.end
		}
		if kept && covered == j {
			for _, sp := range inner {
				emit(sp)
			}
		} else {
			b.WriteByte(0)
			b.WriteByte(idKind)
			values = append(values, s[i:j])
			changed = true
		}
		i = j
	}
	if !changed {
		return p
	}
	return part{shape: b.String(), values: values}
}

// readable reports whether the id reading reads file name s: not a hidden
// file (.gitignore, .zattrs), nor a descriptor (README, LICENSE).
func readable(s string) bool {
	return !strings.HasPrefix(s, ".") && !isDesc(s)
}

// tokens reports whether a row of file names was learned in the id
// reading.
func (m *model) tokens() bool {
	return m.folder == nil && len(m.path) > 0 && hasTokens(m.path[len(m.path)-1].Shape)
}

// hasTokens reports whether a rule's shape is in the id reading.
func hasTokens(shape string) bool {
	return strings.Contains(shape, mark+string(rune(idKind)))
}

// wordForm reports whether v is letters then digits, or letters alone: a
// word and a counter, which the scanner reads apart (fig1, tab2).
func wordForm(v string) bool {
	i := 0
	for i < len(v) && !digit(v[i]) {
		i++
	}
	return i > 0 && digits(v[i:]) || i == len(v)
}

// idValues reports whether values, the values of one place of a group,
// are ids: of one width in characters, at least half of them with a
// digit, at least two and a quarter of them with a letter, and at least
// two and a quarter of them neither digits alone nor a word and a counter.
// One stray name among numbers or words is no id.
func idValues(values []string) bool {
	var c idCount
	for _, v := range values {
		c.add(v)
	}
	return c.ids()
}

// idCount counts the values of one place for idValues.
type idCount struct {
	n, width, withDigit, withLetter, other int
	widths                                 bool
}

func (c *idCount) add(v string) {
	w := utf8.RuneCountInString(v)
	if c.n == 0 {
		c.width = w
	}
	c.widths = c.widths || w != c.width
	c.n++
	if strings.ContainsAny(v, "0123456789") {
		c.withDigit++
	}
	if strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsDigit(r) }) {
		c.withLetter++
	}
	if !digits(v) && !wordForm(v) {
		c.other++
	}
}

// shaped reports whether the values may be ids: of one width, at least
// half of them with a digit. A family's places are read so; a group's
// must be ids (ids).
func (c *idCount) shaped() bool {
	return c.n > 0 && !c.widths && 2*c.withDigit >= c.n
}

func (c *idCount) ids() bool {
	quarter := func(k int) bool { return k >= 2 && 4*k >= c.n }
	return c.n > 0 && !c.widths && 2*c.withDigit >= c.n && quarter(c.withLetter) && quarter(c.other)
}

// projectTokens reads t, the id reading of a name or its scan, against
// shape, the shape of a rule: a capture of t where shape spells it
// literally (an id place that did not vary, a short code, a pinned
// oneDigit) must be that text, and becomes literal. It reports false where
// they disagree. The result's shape has the rule's route where it reports
// true.
func projectTokens(t part, shape string) (part, bool) {
	var b strings.Builder
	var values []string
	ti, ri, k := 0, 0, 0
	for ti < len(t.shape) {
		if t.shape[ti] == 0 {
			kind, v := t.shape[ti+1], t.values[k]
			k++
			ti += 2
			switch {
			case ri+1 < len(shape) && shape[ri] == 0:
				if routeKind(kind) != shape[ri+1] {
					return part{}, false
				}
				b.WriteByte(0)
				b.WriteByte(kind)
				values = append(values, v)
				ri += 2
			case (kind == idKind || kind == 'e' || kind == oneDigit) && strings.HasPrefix(shape[ri:], v):
				b.WriteString(v)
				ri += len(v)
			default:
				return part{}, false
			}
			continue
		}
		if ri >= len(shape) || shape[ri] != t.shape[ti] {
			return part{}, false
		}
		b.WriteByte(t.shape[ti])
		ti++
		ri++
	}
	if ri != len(shape) {
		return part{}, false
	}
	return part{shape: b.String(), values: values}, true
}

// readTokens is the reading of a file name s, scanned as p, that a rule
// of shape asks for: the id reading projected on it where the shape is
// one learned in that reading, the scan projected on it where the scan
// has a oneDigit capture the rule may spell, and p otherwise.
func readTokens(s string, p part, shape string) (part, bool) {
	if hasTokens(shape) {
		return projectTokens(idReading(s, p), shape)
	}
	if !hasOnes(p.shape) {
		return p, true
	}
	return projectTokens(p, shape)
}

// hasOnes reports whether a scan's shape holds a oneDigit capture, which a
// rule may spell (projectTokens).
func hasOnes(shape string) bool {
	return strings.Contains(shape, mark+string(rune(oneDigit)))
}

// tokenDistinct is the number of distinct values an id place must take in
// a group before it is read as a field.
const tokenDistinct = 5

// branchKey groups the sample's names at one place of the walk: by the
// rule of their segment, and by the values of the captures pinned in it
// (mask, the captures by index; singles, their values).
type branchKey struct {
	rule    rule
	leaf    bool
	singles string
	mask    uint16
}

// leafEntry is a file name at one place of the walk with its scan and
// the key that groups it.
type leafEntry struct {
	name string
	key  branchKey
	scan part
}

// idFamilies takes leaves into groups of the id reading, setting their
// keys. A family is the names of one route in the reading. An id place in
// it is a field where it takes tokenDistinct values or more, of one width
// and mostly with a digit across the family; at another
// the name keeps its token literally, and names that differ there are in
// different groups. A one-digit number in a group is pinned unless three
// values, or a wider one, appear among the group's own names. A group is
// taken only where every place that is a field holds ids among the
// group's own names (idValues), it holds every name of each key of the
// scan that it touches, so that the scan keeps no rule for any of them,
// it joins two such keys or more, and no key that would make a row by
// itself holds half of it. pathFields is the captures of the folders
// above; a reading with more captures than a rule holds is not taken.
func idFamilies(leaves []leafEntry, pathFields int) {
	readings := make([]part, len(leaves))
	shapes := make([]string, len(leaves))
	distinct := map[string][]map[string]bool{}
	counts := map[string][]idCount{}
	for j, l := range leaves {
		t := idReading(l.name, l.scan)
		if t.shape == l.scan.shape || len(t.values) > 2*TemplateMaxFields {
			continue
		}
		readings[j] = t
		shapes[j] = routeShape(t.shape)
		d := distinct[shapes[j]]
		if d == nil {
			d = make([]map[string]bool, len(t.values))
			distinct[shapes[j]] = d
			counts[shapes[j]] = make([]idCount, len(t.values))
		}
		cs := counts[shapes[j]]
		tail := t.shape
		for i, v := range t.values {
			at := strings.IndexByte(tail, 0)
			kind := tail[at+1]
			tail = tail[at+2:]
			if kind != idKind {
				continue
			}
			if d[i] == nil {
				d[i] = map[string]bool{}
			}
			if len(d[i]) < tokenDistinct {
				d[i][v] = true
			}
			cs[i].add(v)
		}
	}
	if len(distinct) == 0 {
		return
	}

	// The keys of the scan: their names, and whether they would make a
	// row by themselves.
	type keyGroup struct {
		n      int
		first  []string
		varies bool
	}
	scans := map[branchKey]*keyGroup{}
	for _, l := range leaves {
		g := scans[l.key]
		if g == nil {
			scans[l.key] = &keyGroup{n: 1, first: l.scan.values}
			continue
		}
		g.n++
		g.varies = g.varies || !slices.Equal(g.first, l.scan.values)
	}
	rowForming := func(k branchKey) bool {
		g := scans[k]
		return g.n >= 2 && (g.varies || pathFields > 0)
	}

	// First the groups with every one-digit place still a capture; then,
	// within each, the one-digit places that do not vary among its own
	// names are pinned.
	type place struct {
		index int
		kind  byte
	}
	type group struct {
		members []int
		places  []place
		values  [][]string
	}
	groups := map[string]*group{}
	var order []string
	for j := range leaves {
		d := distinct[shapes[j]]
		if d == nil {
			continue
		}
		cs := counts[shapes[j]]
		t := readings[j]
		var shape strings.Builder
		var vals []string
		var places []place
		promoted := false
		tail := t.shape
		for i, v := range t.values {
			at := strings.IndexByte(tail, 0)
			kind := tail[at+1]
			shape.WriteString(tail[:at])
			tail = tail[at+2:]
			if kind == idKind && (len(d[i]) < tokenDistinct || !cs[i].shaped()) || kind == 'e' {
				// A token that does not vary enough stays literal, and so
				// does a short code, which the scan opens only where every
				// folder's siblings vary it.
				shape.WriteString(v)
				continue
			}
			shape.WriteByte(0)
			shape.WriteByte(routeKind(kind))
			promoted = promoted || kind == idKind
			places = append(places, place{len(vals), kind})
			vals = append(vals, v)
		}
		shape.WriteString(tail)
		if !promoted {
			continue
		}
		key := shape.String()
		g := groups[key]
		if g == nil {
			g = &group{places: places}
			groups[key] = g
			order = append(order, key)
		}
		g.members = append(g.members, j)
		g.values = append(g.values, vals)
	}

	type candidate struct {
		members []int
		vals    [][]string
		keys    map[branchKey]int
		places  []place
	}
	candidates := map[branchKey]*candidate{}
	var corder []branchKey
	keys := make([]branchKey, len(leaves))
	for _, gkey := range order {
		g := groups[gkey]
		// Which one-digit places vary among the group's own names.
		open := make([]bool, len(g.places))
		for p, pl := range g.places {
			if pl.kind != 'i' && pl.kind != oneDigit {
				continue
			}
			seen := map[string]bool{}
			for _, vals := range g.values {
				v := vals[pl.index]
				seen[v] = true
				open[p] = open[p] || len(v) > 1 || len(seen) >= numberDistinct
			}
		}
		for m, j := range g.members {
			vals := g.values[m]
			var shape strings.Builder
			key := branchKey{leaf: true}
			fields, p := 0, 0
			rest := gkey
			for {
				at := strings.IndexByte(rest, 0)
				if at < 0 {
					shape.WriteString(rest)
					break
				}
				shape.WriteString(rest[:at])
				pl, v := g.places[p], vals[g.places[p].index]
				rest = rest[at+2:]
				pinned := (pl.kind == 'i' || pl.kind == oneDigit) && !open[p]
				p++
				if pinned && pl.kind == oneDigit {
					shape.WriteString(v)
					continue
				}
				shape.WriteByte(0)
				shape.WriteByte(routeKind(pl.kind))
				if pinned && fields < 16 {
					key.mask |= 1 << fields
					key.singles += v + "/"
				}
				fields++
			}
			if pathFields+fields > TemplateMaxFields {
				continue
			}
			key.rule.Shape = shape.String()
			keys[j] = key
			c := candidates[key]
			if c == nil {
				c = &candidate{keys: map[branchKey]int{}, places: g.places}
				candidates[key] = c
				corder = append(corder, key)
			}
			c.members = append(c.members, j)
			c.vals = append(c.vals, vals)
			c.keys[leaves[j].key]++
		}
	}
	for _, key := range corder {
		c := candidates[key]
		ids := true
		for _, pl := range c.places {
			if pl.kind != idKind {
				continue
			}
			var values []string
			seen := map[string]bool{}
			for _, vals := range c.vals {
				v := vals[pl.index]
				values = append(values, v)
				seen[v] = true
			}
			ids = ids && len(seen) >= tokenDistinct && idValues(values)
		}
		largest, whole := 0, true
		for k, n := range c.keys {
			whole = whole && n == scans[k].n
			if rowForming(k) {
				largest = max(largest, n)
			}
		}
		if !ids || !whole || len(c.keys) < 2 || 2*largest >= len(c.members) {
			continue
		}
		for _, j := range c.members {
			leaves[j].key = keys[j]
		}
	}
}
