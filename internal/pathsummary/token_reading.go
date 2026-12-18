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
// short codes ('e'): a date, a year or a hex id stays. A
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
// literally (an id place that did not vary, a pinned oneDigit) must be
// that text, and becomes literal. It reports false where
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
			case (kind == idKind || kind == oneDigit) && strings.HasPrefix(shape[ri:], v):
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

// leafEntry is a file name at one place of the walk with its scan, the
// cursor that reached it and the key that groups it.
type leafEntry struct {
	name   string
	cursor cursor
	key    branchKey
	scan   part
}

// idPlace is what a family of the id reading shows at one of its id
// places: its distinct values, up to tokenDistinct, and their count.
type idPlace struct {
	distinct map[string]bool
	count    idCount
}

func (p *idPlace) add(v string) {
	if p.distinct == nil {
		p.distinct = map[string]bool{}
	}
	if len(p.distinct) < tokenDistinct {
		p.distinct[v] = true
	}
	p.count.add(v)
}

// varies reports whether the family's groups read the place as a field:
// it takes tokenDistinct values or more, which may be ids (shaped).
func (p *idPlace) varies() bool {
	return len(p.distinct) >= tokenDistinct && p.count.shaped()
}

// idGroup is the names of one family that share a shape once the places
// that do not vary are spelled: their indexes among the leaves, the values
// of their captures, the indexes of the id places among those, and the
// names of each key of the scan among them.
type idGroup struct {
	members []int
	values  [][]string
	ids     []int
	keys    map[branchKey]int
}

// scanKey is the names of one key of the scan, and whether they would
// make a row by themselves.
type scanKey struct {
	n      int
	first  []string
	varies bool
}

// idFamilies takes leaves into groups of the id reading, setting their
// keys. A family is the names of one route in the reading. An id place in
// it is a field where it takes tokenDistinct values or more, of one width
// and mostly with a digit across the family; at another the name keeps
// its token literally, and names that differ there are in different
// groups. A group is taken only where every id place holds ids among the
// group's own names (idValues), it holds every name of each key of the
// scan that it touches, so that the scan keeps no rule for any of them,
// it joins two such keys or more, and no key that would make a row by
// itself holds half of it. pathFields is the captures of the folders
// above; a group with more captures than a rule holds is not taken.
func idFamilies(leaves []leafEntry, pathFields int) {
	readings, places := idReadings(leaves)
	groups, order := idGroups(leaves, readings, places)
	if len(order) == 0 {
		return
	}
	scans := map[branchKey]*scanKey{}
	for _, l := range leaves {
		k := scans[l.key]
		if k == nil {
			scans[l.key] = &scanKey{n: 1, first: l.scan.values}
			continue
		}
		k.n++
		k.varies = k.varies || !slices.Equal(k.first, l.scan.values)
	}
	for _, shape := range order {
		g := groups[shape]
		if !g.taken(scans, pathFields) {
			continue
		}
		key := branchKey{leaf: true, rule: rule{Shape: shape}}
		for _, j := range g.members {
			leaves[j].key = key
		}
	}
}

// idReadings reads each leaf in the id reading, and counts the values of
// the id places of each family. A leaf that the reading does not change,
// or reads into more than twice the captures a rule holds, has no reading
// (a zero part) and no family.
func idReadings(leaves []leafEntry) ([]part, [][]idPlace) {
	readings := make([]part, len(leaves))
	places := make([][]idPlace, len(leaves))
	families := map[string][]idPlace{}
	for j, l := range leaves {
		t := idReading(l.name, l.scan)
		if t.shape == l.scan.shape || len(t.values) > 2*TemplateMaxFields {
			continue
		}
		route := routeShape(t.shape)
		f := families[route]
		if f == nil {
			f = make([]idPlace, len(t.values))
			families[route] = f
		}
		readings[j], places[j] = t, f
		for i, kind := range captureKinds(t.shape) {
			if kind == idKind {
				f[i].add(t.values[i])
			}
		}
	}
	return readings, places
}

// idGroups groups the leaves that have a reading by their shape with each
// id place that does not vary in their family spelled, leaving out those
// with no id place that varies. It returns the groups by shape and the
// shapes in the order of their first leaf.
func idGroups(leaves []leafEntry, readings []part, places [][]idPlace) (map[string]*idGroup, []string) {
	groups := map[string]*idGroup{}
	var order []string
	for j, t := range readings {
		if places[j] == nil {
			continue
		}
		var shape strings.Builder
		var values []string
		var ids []int
		tail := t.shape
		for i, v := range t.values {
			at := strings.IndexByte(tail, 0)
			kind := tail[at+1]
			shape.WriteString(tail[:at])
			tail = tail[at+2:]
			if kind == idKind && !places[j][i].varies() {
				shape.WriteString(v)
				continue
			}
			if kind == idKind {
				ids = append(ids, len(values))
			}
			shape.WriteByte(0)
			shape.WriteByte(routeKind(kind))
			values = append(values, v)
		}
		if len(ids) == 0 {
			continue
		}
		shape.WriteString(tail)
		key := shape.String()
		g := groups[key]
		if g == nil {
			g = &idGroup{ids: ids, keys: map[branchKey]int{}}
			groups[key] = g
			order = append(order, key)
		}
		g.members = append(g.members, j)
		g.values = append(g.values, values)
		g.keys[leaves[j].key]++
	}
	return groups, order
}

// taken reports whether discovery takes the group (idFamilies).
func (g *idGroup) taken(scans map[branchKey]*scanKey, pathFields int) bool {
	if pathFields+len(g.values[0]) > TemplateMaxFields || len(g.keys) < 2 {
		return false
	}
	for _, i := range g.ids {
		values := make([]string, len(g.values))
		seen := map[string]bool{}
		for m, vals := range g.values {
			values[m] = vals[i]
			seen[vals[i]] = true
		}
		if len(seen) < tokenDistinct || !idValues(values) {
			return false
		}
	}
	largest := 0
	for k, n := range g.keys {
		s := scans[k]
		if n != s.n {
			return false
		}
		if s.n >= 2 && (s.varies || pathFields > 0) {
			largest = max(largest, n)
		}
	}
	return 2*largest < len(g.members)
}

// captureKinds is the kind of each capture of shape, in order.
func captureKinds(shape string) []byte {
	var kinds []byte
	for i := 0; i+1 < len(shape); i++ {
		if shape[i] == 0 {
			kinds = append(kinds, shape[i+1])
			i++
		}
	}
	return kinds
}
