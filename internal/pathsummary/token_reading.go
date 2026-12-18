// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A token is a run of letters, marks and ASCII digits in a file name's
// stem or a folder name, bounded by any other character. The scanner reads numbers, dates, hex ids and codes
// inside tokens; what it leaves literal, or reads in pieces, can still be
// one id that varies along a family of names: an id in an alphabet that is
// not hexadecimal (9VXXA7HFT3RT5S69), a tile (01GDM), a short hex id (39f,
// bef, 391). The id reading, kind 'k', reads each token whole as one
// capture, so that such siblings share a shape. Discovery takes a family
// in it only where the values are ids (idFamilies); a row learned in it
// matches a name read the same way and projected on it, in discovery and
// in a count alike (tokenReader.fit).
const idKind = 'k'

// tokenBytes appends to dst, for each byte of s, whether it is in a
// token: an ASCII digit or letter, or a byte of a character that Unicode
// calls a letter or a mark. Punctuation, symbols, emoji and digits of
// other scripts stay literal and bound tokens. A character is never
// split.
func tokenBytes(dst []bool, s string) []bool {
	n := len(dst)
	dst = slices.Grow(dst, len(s))[:n+len(s)]
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			dst[n+i] = asciiToken[c]
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		in := r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsMark(r))
		for k := range size {
			dst[n+i+k] = in
		}
		i += size
	}
	return dst
}

// asciiToken reports whether each ASCII byte is in a token: a digit or a
// letter.
var asciiToken = func() (t [utf8.RuneSelf]bool) {
	for c := range byte(utf8.RuneSelf) {
		t[c] = digit(c) || letter(c)
	}
	return t
}()

// captureSpan is a capture of a name's scan: its bytes in the name, its
// kind and value, and whether it crosses a byte outside a token.
type captureSpan struct {
	at, end int
	kind    byte
	value   string
	crosses bool
}

// numberKind reports whether a capture of the scan is a plain number,
// which the id reading takes into a token.
func numberKind(kind byte) bool { return kind == 'n' || kind == 'i' || kind == oneDigit }

// tokenReader reads names in the id reading (read) and projects them on
// rules (project), keeping its buffers from one name to the next. A name
// may be borrowed: each call first clears the strings that the buffers
// hold of the name before, so that they do not keep its memory alive, as
// tokenBuffer.scanTokens does. A part either call returns holds the
// reader's buffers until its next call of the same method, and the last
// shape it made, so that consecutive names of one shape share it: a
// caller that keeps the values clones them. The zero value is ready to
// use.
type tokenReader struct {
	inToken []bool
	spans   []captureSpan
	shape   []byte
	values  []string
	// readShape is the shape read last made.
	readShape string

	kinds     []byte
	projected []string
	// projectedShape is the shape project last made of kinds.
	projectedShape string
}

// read is the id reading of s, a file name, or with dir a folder name,
// whose scan is p: each token of the stem, all of a folder name, becomes
// one 'k' capture, letters, digits or both, unless the scan reads it
// whole as captures other than plain numbers and short codes ('e'): a
// date, a year or a hex id stays. A capture of p that spans more than one
// token (a date, a UUID) stays, and the reading reads around it. A
// key=value folder is not read so: its key names its field. Where no
// token changes it returns p. It reads s and p only, so a name has one
// reading in every sample and count.
func (r *tokenReader) read(s string, p part, dir bool) part {
	if !readable(s) {
		return p
	}
	if _, ok := partition(s); ok && dir {
		// A key=value folder names its field by its key, which stays.
		return p
	}
	clear(r.spans)
	clear(r.values)
	r.inToken = tokenBytes(r.inToken[:0], s)
	in := r.inToken
	spans := r.spans[:0]
	at, k := 0, 0
	for i := 0; i < len(p.shape); i++ {
		if p.shape[i] != 0 {
			at++
			continue
		}
		v := p.values[k]
		spans = append(spans, captureSpan{at, at + len(v), p.shape[i+1], v, slices.Contains(in[at:at+len(v)], false)})
		at += len(v)
		k++
		i++
	}
	r.spans = spans
	end := len(s)
	if !dir {
		end -= len(suffix(s))
	}

	b := r.shape[:0]
	values := r.values[:0]
	changed := false
	si := 0
	for i := 0; i < len(s); {
		if i >= end {
			// The extension, which the scan leaves literal.
			b = append(b, s[i:]...)
			break
		}
		if si < len(spans) && spans[si].at == i && spans[si].crosses {
			b = append(b, 0, spans[si].kind)
			values = append(values, spans[si].value)
			i = spans[si].end
			si++
			continue
		}
		if !in[i] {
			b = append(b, s[i])
			i++
			continue
		}
		// The token runs to the next byte outside one, or to a capture
		// that spans tokens.
		j := i
		for j < end && in[j] {
			j++
		}
		for x := si; x < len(spans) && spans[x].at < j; x++ {
			if spans[x].at >= i && spans[x].crosses {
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
				b = append(b, 0, sp.kind)
				values = append(values, sp.value)
			}
		} else {
			b = append(b, 0, idKind)
			values = append(values, s[i:j])
			changed = true
		}
		i = j
	}
	r.shape, r.values = b, values
	if !changed {
		return p
	}
	if string(b) != r.readShape {
		r.readShape = string(b)
	}
	return part{shape: r.readShape, values: values}
}

// readable reports whether the id reading reads file name s: not a hidden
// file (.gitignore, .zattrs), nor a descriptor (README, LICENSE).
func readable(s string) bool {
	return !strings.HasPrefix(s, ".") && !isDesc(s)
}

// The marks of an id capture and of a oneDigit capture in a shape.
const (
	idMark       = mark + string(rune(idKind))
	oneDigitMark = mark + string(rune(oneDigit))
)

// hasIDCapture reports whether a rule's shape is in the id reading: it has
// an id capture.
func hasIDCapture(shape string) bool {
	return strings.Contains(shape, idMark)
}

// idCount counts the distinct values of one place of the id reading.
type idCount struct {
	seen map[string]bool
	// n is the distinct values, width the width of the first in
	// characters; withDigit, numbers and mixed are those that have a
	// digit, that are digits alone, and that are neither digits alone nor
	// a word and a counter.
	n, width, withDigit, numbers, mixed int
	// mixedWidths reports values of more than one width, wide a value
	// of more than one character.
	mixedWidths, wide bool
	// first is the first value, and same the places at which every value
	// of its width has its character (shortCode).
	first string
	same  uint32
}

// add counts v where it is a value not yet counted, and reports its
// width in characters and whether it was not yet counted.
func (c *idCount) add(v string) (int, bool) {
	if c.seen[v] {
		return 0, false
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	c.seen[v] = true
	return c.count(v), true
}

// count counts v, a value not yet counted, and returns its width.
func (c *idCount) count(v string) int {
	// One pass over v: its width in characters, which a token holds whole
	// (tokenBytes), whether it has a digit, and whether it has a letter,
	// and one after a digit, so that it is neither digits alone nor a word
	// and a counter: letters then digits (fig1), or letters alone.
	w := 0
	withDigit, letters, afterDigit := false, false, false
	for i := range len(v) {
		if v[i]&0xC0 != 0x80 {
			w++
		}
		if digit(v[i]) {
			withDigit = true
			continue
		}
		letters = true
		afterDigit = afterDigit || withDigit
	}
	if c.n == 0 {
		c.width, c.first = w, v
		if w < 32 {
			c.same = 1<<w - 1
		}
	}
	if w != c.width {
		c.same = 0
	}
	// The characters of v and of the first value, place by place.
	a, b := v, c.first
	for i := 0; c.same>>i != 0; i++ {
		x, n := utf8.DecodeRuneInString(a)
		y, m := utf8.DecodeRuneInString(b)
		if x != y {
			c.same &^= 1 << i
		}
		a, b = a[n:], b[m:]
	}
	c.n++
	c.mixedWidths = c.mixedWidths || w != c.width
	c.wide = c.wide || w > 1
	if withDigit {
		c.withDigit++
	}
	switch {
	case !letters:
		c.numbers++
	case afterDigit && !yearQuarter(v):
		c.mixed++
	}
	return w
}

// yearQuarter reports whether v is a year and a quarter glued together,
// 2023Q1 or 1Q2023: a date, no id.
func yearQuarter(v string) bool {
	if len(v) != 6 {
		return false
	}
	year := func(y string) bool { return digits(y) && y >= "1900" && y <= "2099" }
	quarter := func(q, n byte) bool { return (q == 'Q' || q == 'q') && n >= '1' && n <= '4' }
	return year(v[:4]) && quarter(v[4], v[5]) || year(v[2:]) && quarter(v[1], v[0])
}

// shortCode reports whether the values are a short code rather than ids:
// shorter than tokenDistinct characters, with a character that every
// value has at one place, as S in S1A to S9B.
func (c *idCount) shortCode() bool {
	return c.width < tokenDistinct && c.same != 0
}

// shaped reports whether the values may be ids: tokenDistinct of them or
// more, of one width, at least half of them with a digit. The values of
// one width at a family's place are read so (idPlace); a group's must be
// ids.
func (c *idCount) shaped() bool {
	return c.n >= tokenDistinct && !c.mixedWidths && 2*c.withDigit >= c.n
}

// ids reports whether the values are ids: shaped, no short code, and at
// least two and a quarter of them neither digits alone, a word and a
// counter nor a year and a quarter, so that one stray name among numbers
// or words is no id.
func (c *idCount) ids() bool {
	return c.shaped() && !c.shortCode() && c.mixed >= 2 && 4*c.mixed >= c.n
}

// number reports whether the values are digits alone: a number, which
// varies as the scan's numbers do, where numberDistinct values or one of
// more than one digit appear (counter).
func (c *idCount) number() bool {
	return c.n > 0 && c.numbers == c.n
}

// counter reports whether the values are a number that is a field: one
// of them is wider than a digit, or numberDistinct of them appear.
func (c *idCount) counter() bool {
	return c.number() && (c.wide || c.n >= numberDistinct)
}

// project reads t, the id reading of a name or its scan, against shape,
// the shape of a rule: a capture of t where shape spells it literally (an
// id place that did not vary, a pinned oneDigit) must be that text, and
// becomes literal. It reports false where they disagree. The result's
// shape has the rule's route where it reports true.
func (r *tokenReader) project(t part, shape string) (part, bool) {
	clear(r.projected)
	values := r.projected[:0]
	defer func() { r.projected = values }()
	// The result's shape is shape with the kinds of t's captures; kinds
	// is a copy of shape once one of them differs.
	var kinds []byte
	ti, ri, k := 0, 0, 0
	for ti < len(t.shape) {
		if t.shape[ti] != 0 {
			if ri >= len(shape) || shape[ri] != t.shape[ti] {
				return part{}, false
			}
			ti++
			ri++
			continue
		}
		kind, v := t.shape[ti+1], t.values[k]
		k++
		ti += 2
		switch {
		case ri+1 < len(shape) && shape[ri] == 0:
			if kind == idKind && shape[ri+1] == routeKind('n') && digits(v) {
				// A token of digits alone at a number place.
				kind = 'n'
			}
			if routeKind(kind) != shape[ri+1] {
				return part{}, false
			}
			if kind != shape[ri+1] {
				if kinds == nil {
					kinds = append(r.kinds[:0], shape...)
					r.kinds = kinds
				}
				kinds[ri+1] = kind
			}
			values = append(values, v)
			ri += 2
		case (kind == idKind || kind == oneDigit) && strings.HasPrefix(shape[ri:], v):
			ri += len(v)
		default:
			return part{}, false
		}
	}
	if ri != len(shape) {
		return part{}, false
	}
	if kinds != nil {
		if string(kinds) != r.projectedShape {
			r.projectedShape = string(kinds)
		}
		shape = r.projectedShape
	}
	return part{shape: shape, values: values}, true
}

// segment is a component of a key as rules read it: its text, its scan,
// whether it is a folder name, and its id reading, read once, when the
// first rule learned in that reading asks for it.
type segment struct {
	name    string
	scan    part
	dir     bool
	reading part
	read    bool

	// fit is a folder's part as the rule of shape fitShape takes it, or
	// fitOK false where it does not (tokenReader.folderPart).
	fit           part
	fitShape      string
	fitted, fitOK bool
}

// fit is the reading of seg that a rule of shape asks for: the id reading
// projected on it where the shape is one learned in that reading, the
// scan projected on it where the scan has a oneDigit capture the rule may
// spell, and the scan otherwise. A projection reports false where the
// segment does not fit the rule, and otherwise has the rule's route; the
// scan need not. Every reading of a segment against a rule, in discovery
// and in a count, is made here. A projection holds the reader's buffers
// until its next projection. A folder's id reading is kept for every rule
// of its folder, so it owns its values; a file name's holds the reader's
// buffers until it reads another name.
func (r *tokenReader) fit(seg *segment, shape string) (part, bool) {
	if hasIDCapture(shape) {
		if !seg.read {
			seg.reading, seg.read = r.read(seg.name, seg.scan, seg.dir), true
			if seg.dir {
				seg.reading.values = slices.Clone(seg.reading.values)
			}
		}
		return r.project(seg.reading, shape)
	}
	if !hasOneDigit(seg.scan.shape) {
		return seg.scan, true
	}
	return r.project(seg.scan, shape)
}

// hasOneDigit reports whether a scan's shape holds a oneDigit capture, which a
// rule may spell (tokenReader.project).
func hasOneDigit(shape string) bool {
	return strings.Contains(shape, oneDigitMark)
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

// leafEntry is a file name at one place of the walk with the cursor that
// reached it, its scan and the scan's route, and the key that groups it.
type leafEntry struct {
	name   string
	cursor cursor
	scan   part
	route  string
	key    branchKey
}

// idGroup is the names of one family that share a shape once the places
// that do not vary are spelled: their indexes among the leaves, the values
// of their captures, the token of the reading that each capture is, the
// indexes of the id places and of the number places among the captures,
// and the names of each key of the scan among them.
type idGroup struct {
	members      []int
	values       [][]string
	tokens       []int
	ids, numbers []int
	keys         map[branchKey]int
}

// scanKey is the names of one key of the scan, and whether they would
// make a row by themselves: their scans' values vary, or their names do
// where the key's rule captures the whole name, as a hex shard's does.
type scanKey struct {
	n      int
	names  []int
	first  []string
	name   string
	varies bool
}

// idPlace counts the distinct values of one place of a family: all of
// them, which tell whether the place is a number, and those of each width
// in characters, which tell whether a value of that width may be an id.
// So a value of another width, such as logs/ beside folders of ids, is
// left to the scan without taking the ids with it.
type idPlace struct {
	all    idCount
	widths map[int]*idCount
}

// add counts v where it is a value not yet counted.
func (p *idPlace) add(v string) {
	w, added := p.all.add(v)
	if !added {
		return
	}
	if p.widths == nil {
		p.widths = map[int]*idCount{}
	}
	c := p.widths[w]
	if c == nil {
		c = new(idCount)
		p.widths[w] = c
	}
	c.count(v)
}

// shaped reports whether the values of v's width may be ids.
func (p *idPlace) shaped(v string) bool {
	c := p.widths[utf8.RuneCountInString(v)]
	return c != nil && c.shaped()
}

// mayHoldIDs reports whether the place may hold ids: it is no number, and
// the values of some width may be ids.
func (p *idPlace) mayHoldIDs() bool {
	if p.all.number() {
		return false
	}
	for _, c := range p.widths {
		if c.shaped() {
			return true
		}
	}
	return false
}

// idFamilies takes leaves into groups of the id reading, setting their
// keys. A family is the names of one route in the reading. A token is an
// id where the family's distinct values of its width at its place may be
// ids (idPlace); a place of digits alone is a number, a field where it is
// a counter (idCount.counter) across the family and among the group's own
// names; elsewhere the name keeps its token literally, and names that
// differ there are in different groups.
// A group is taken only where every id place holds ids among the group's
// own names (idCount.ids); where it joins two keys of the scan or more;
// where no key of two names or more that would make a row by itself, its
// names varying or the folders above holding captures, holds half of it,
// unless it is a category of folder names, which is a field of names as a
// field of ids is; and where a count would keep its names in its row
// (idGroup.taken): it takes each name of a key it touches that its rule
// fits, such as logs/ beside folders of ids, and leaves to the scan the
// names its rule does not fit, such as 2024.fgb or hex ids beside the ids
// x7k2.fgb and 1234.fgb, only where the key's rule claims after the
// group's (claimsFirst). pathFields is the captures of the folders above;
// a group with more captures than a rule holds is not taken. With dir the
// names are folder names, read whole, and a group's key is a folder's.
func idFamilies(leaves []leafEntry, pathFields int, dir bool) {
	if !mayHoldIDs(leaves) {
		return
	}
	readings, places := idReadings(leaves, dir)
	// A family with no place that may hold ids makes no group. Its
	// places are its identity.
	qualifies := map[*idPlace]bool{}
	some := false
	for j, f := range places {
		if f == nil {
			continue
		}
		q, ok := qualifies[&f[0]]
		if !ok {
			q = slices.ContainsFunc(f, func(p idPlace) bool { return p.mayHoldIDs() })
			qualifies[&f[0]] = q
		}
		if !q {
			places[j] = nil
		}
		some = some || q
	}
	if !some {
		return
	}
	groups, order := idGroups(leaves, readings, places)
	if len(order) == 0 {
		return
	}
	scans := map[branchKey]*scanKey{}
	for j, l := range leaves {
		k := scans[l.key]
		if k == nil {
			k = &scanKey{first: l.scan.values, name: l.name}
			scans[l.key] = k
		}
		k.n++
		k.names = append(k.names, j)
		k.varies = k.varies || !slices.Equal(k.first, l.scan.values) || l.key.rule.Width != 0 && l.name != k.name
	}
	for _, shape := range order {
		g := groups[shape]
		if !g.taken(shape, leaves, scans, pathFields, dir) {
			continue
		}
		key := branchKey{leaf: !dir, rule: rule{Shape: shape}}
		for _, j := range g.members {
			leaves[j].key = key
		}
	}
}

// mayHoldIDs reports whether discovery may take a group of leaves: they
// are tokenDistinct names or more, two of them readable with a digit
// before a letter, the least that an id place needs (idCount.ids) to
// hold two values that are neither digits alone nor a word and a
// counter. It reads the names alone, so that most folders are not read
// in the id reading.
func mayHoldIDs(leaves []leafEntry) bool {
	if len(leaves) < tokenDistinct {
		return false
	}
	n := 0
	for _, l := range leaves {
		if readable(l.name) && digitBeforeLetter(l.name) {
			n++
			if n == 2 {
				return true
			}
		}
	}
	return false
}

// digitBeforeLetter reports whether s holds an ASCII digit followed by an
// ASCII letter or by a byte of a character that is not ASCII, which may
// be a letter (tokenBytes).
func digitBeforeLetter(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if digit(s[i]) && (letter(s[i+1]) || s[i+1] >= utf8.RuneSelf) {
			return true
		}
	}
	return false
}

// idReadings reads each leaf in the id reading, a folder name with dir,
// and counts the distinct values of the id places of each family. A leaf
// that the reading does not change, or reads into more than twice the
// captures a rule holds, has no reading (a zero part) and no family.
func idReadings(leaves []leafEntry, dir bool) ([]part, [][]idPlace) {
	readings := make([]part, len(leaves))
	places := make([][]idPlace, len(leaves))
	families := map[string][]idPlace{}
	var reader tokenReader
	// The family of the last shape read, which consecutive names share.
	var last string
	var f []idPlace
	for j, l := range leaves {
		t := reader.read(l.name, l.scan, dir)
		if t.shape == l.scan.shape || len(t.values) > 2*TemplateMaxFields {
			continue
		}
		t.values = slices.Clone(t.values)
		if f == nil || t.shape != last {
			route := routeShape(t.shape)
			last, f = t.shape, families[route]
			if f == nil {
				f = make([]idPlace, len(t.values))
				families[route] = f
			}
		}
		readings[j], places[j] = t, f
		i := 0
		for at := 0; at+1 < len(t.shape); at++ {
			if t.shape[at] != 0 {
				continue
			}
			if t.shape[at+1] == idKind {
				f[i].add(t.values[i])
			}
			i++
			at++
		}
	}
	return readings, places
}

// idGroups groups the leaves that have a reading by their shape with each
// id place that does not vary in their family spelled, leaving out those
// with no id place that varies. A place of digits alone is a number: a
// field where it is a counter across the family and among the names of
// its group, spelled where it is not, which splits the group by it. It
// returns the groups by shape and the shapes in the order of their first
// leaf.
func idGroups(leaves []leafEntry, readings []part, places [][]idPlace) (map[string]*idGroup, []string) {
	spelled := make([][]bool, len(readings))
	for {
		groups, order := groupReadings(leaves, readings, places, spelled)
		split := false
		for _, key := range order {
			g := groups[key]
			for _, n := range g.numbers {
				var c idCount
				for _, vals := range g.values {
					c.add(vals[n])
				}
				if c.counter() {
					continue
				}
				for _, j := range g.members {
					if spelled[j] == nil {
						spelled[j] = make([]bool, len(readings[j].values))
					}
					spelled[j][g.tokens[n]] = true
				}
				split = true
			}
		}
		if !split {
			return groups, order
		}
	}
}

// groupReadings groups the leaves that have a reading as idGroups says,
// spelling too the number places that spelled marks for each leaf.
func groupReadings(leaves []leafEntry, readings []part, places [][]idPlace, spelled [][]bool) (map[string]*idGroup, []string) {
	groups := map[string]*idGroup{}
	var order []string
	// The shape and places of each leaf are made in buffers, and kept
	// only by the first leaf of a group.
	var shape []byte
	var tokens, ids, numbers []int
	for j, t := range readings {
		if places[j] == nil {
			continue
		}
		shape, tokens, ids, numbers = shape[:0], tokens[:0], ids[:0], numbers[:0]
		var values []string
		tail := t.shape
		for i, v := range t.values {
			at := strings.IndexByte(tail, 0)
			kind := tail[at+1]
			shape = append(shape, tail[:at]...)
			tail = tail[at+2:]
			if kind == idKind {
				c := &places[j][i]
				switch {
				case c.all.counter() && (spelled[j] == nil || !spelled[j][i]):
					kind = 'n'
					numbers = append(numbers, len(values))
				case c.all.number() || !c.shaped(v):
					shape = append(shape, v...)
					continue
				default:
					ids = append(ids, len(values))
				}
			}
			shape = append(shape, 0, routeKind(kind))
			values = append(values, v)
			tokens = append(tokens, i)
		}
		if len(ids) == 0 {
			continue
		}
		shape = append(shape, tail...)
		g := groups[string(shape)]
		if g == nil {
			key := string(shape)
			g = &idGroup{tokens: slices.Clone(tokens), ids: slices.Clone(ids), numbers: slices.Clone(numbers), keys: map[branchKey]int{}}
			groups[key] = g
			order = append(order, key)
		}
		g.members = append(g.members, j)
		g.values = append(g.values, values)
		g.keys[leaves[j].key]++
	}
	return groups, order
}

// taken reports whether discovery takes the group of shape (idFamilies),
// and takes into it each name of a key it touches that its rule fits, as
// a count would, where such names are fewer than a quarter of its own. The names of such a key that its rule does not fit stay
// with the scan, where the key's rule claims a name after the group's
// rule does (claimsFirst), so that a count puts the group's names in its
// row.
func (g *idGroup) taken(shape string, leaves []leafEntry, scans map[branchKey]*scanKey, pathFields int, dir bool) bool {
	if pathFields+len(g.values[0]) > TemplateMaxFields || len(g.keys) < 2 {
		return false
	}
	for _, i := range g.ids {
		var c idCount
		for _, vals := range g.values {
			c.add(vals[i])
		}
		if !c.ids() {
			return false
		}
	}
	in := make(map[int]bool, len(g.members))
	for _, j := range g.members {
		in[j] = true
	}
	own := len(g.members)
	var reader tokenReader
	for k, n := range g.keys {
		s := scans[k]
		if n == s.n {
			continue
		}
		for _, j := range s.names {
			if in[j] {
				continue
			}
			seg := segment{name: leaves[j].name, scan: leaves[j].scan, dir: dir}
			if _, ok := reader.fit(&seg, shape); ok {
				in[j] = true
				g.members = append(g.members, j)
				g.keys[k]++
				continue
			}
			if !claimsFirst(shape, k) {
				return false
			}
		}
	}
	// The names taken so are strays: fewer than a quarter of the group's
	// own, as the values that are no ids among ids are (idCount.ids).
	if 4*(len(g.members)-own) >= own {
		return false
	}
	largest := 0
	for k, n := range g.keys {
		s := scans[k]
		// A category of folder names is a field of names, as a field of
		// ids is, wherever its parent: it never keeps a group apart.
		if s.n >= 2 && k.rule.Category == "" && (s.varies || pathFields > 0) {
			largest = max(largest, n)
		}
	}
	return 2*largest < len(g.members)
}

// claimsFirst reports whether a count offers a name to a rule of shape, a
// group's, before the rule of scan key k, as claimOrder ranks the paths of
// a row of each that differ only there: fewer captures first, then the
// lesser encoding. A key that pins a value claims first.
func claimsFirst(shape string, k branchKey) bool {
	if k.mask != 0 {
		return false
	}
	if a, b := strings.Count(shape, mark), strings.Count(k.rule.Shape, mark); a != b {
		return a < b
	}
	x, _ := json.Marshal(rule{Shape: shape})
	y, _ := json.Marshal(k.rule)
	return string(x) < string(y)
}
