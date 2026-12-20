// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// numberDistinct is the distinct values that a one-digit number must take
// at one place before it is a field without a wider value beside it, where
// two may be unrelated names. numberDistinct one-digit folders must also
// hold one relative shape, as chunk coordinates and pyramid levels do.
const numberDistinct = 3

// The entire deterministic discovery sample is available here. Inspect all
// sibling names before grouping them, including at a node wider than L.
// Cursors reference owned sample strings, never the inventory reader.
type cursor struct{ index, pos int }

func segmentAt(s string, at int) (string, int) {
	i := strings.IndexByte(s[at:], '/')
	if i < 0 {
		return s[at:], -1
	}
	return s[at : at+i], at + i + 1
}

// pairEvidenceMin is the per-value depth required before a two-value
// provisional capture opens: four distinct counters per prefix in
// prefixEvidence, or four sibling files per 3-letter uppercase code in a
// single parent folder.
const pairEvidenceMin = 4

// A short filename field must vary inside each literal parent. Combining sets
// from different folders can conceal distinct layouts (such as map/reduce output).
type siblingCodes map[string]map[string]int

func (parents siblingCodes) corroborated(kind byte) bool {
	var first map[string]int
	for _, values := range parents {
		if len(values) < 2 {
			return false
		}
		if first == nil {
			first = values
		}
		if len(values) != len(first) {
			return false
		}
		for v, n := range values {
			if first[v] == 0 {
				return false
			}
			if len(parents) == 1 {
				switch kind {
				case upperCode:
					if n < pairEvidenceMin {
						return false
					}
				case 'i':
					if n < 2 && len(values) < 3 {
						return false
					}
				default:
					if n < 2 {
						return false
					}
				}
			}
		}
	}
	return first != nil
}

// place is a capture of a route shape among sibling names.
type place struct {
	shape string
	field int
}

// position is a place among sibling names: a capture of a route shape, and
// for one-digit evidence the kind of name it is in ('i' a file name, 'd'
// a folder name).
type position struct {
	shape string
	field int
	kind  byte
}

// formLimit bounds the relative shapes that one-digit folders at one place
// of the walk are compared by; past it, a shape not yet seen is not
// recorded.
const formLimit = 4096

// digitEvidence is what siblings show of their one-digit numbers: the
// values at each place, up to numberDistinct, and under one-digit folders
// the relative shapes, each with the digits whose folders hold it.
type digitEvidence struct {
	values    map[position]map[string]bool
	forms     map[position]map[string]map[string]bool
	formsLeft int
	// formed holds the places where numberDistinct folders hold one
	// relative shape.
	formed map[position]bool
}

func newDigitEvidence() *digitEvidence {
	return &digitEvidence{values: map[position]map[string]bool{}, forms: map[position]map[string]map[string]bool{}, formsLeft: formLimit, formed: map[position]bool{}}
}

// see records a one-digit value at pos.
func (e *digitEvidence) see(pos position, v string) {
	if e.values[pos] == nil {
		e.values[pos] = map[string]bool{}
	}
	if len(e.values[pos]) < numberDistinct {
		e.values[pos][v] = true
	}
}

// seeForm records that the folder of digit v at pos holds relative shape
// tail.
func (e *digitEvidence) seeForm(pos position, v, tail string) {
	f := e.forms[pos]
	if f == nil {
		f = map[string]map[string]bool{}
		e.forms[pos] = f
	}
	if f[tail] == nil {
		if e.formsLeft == 0 {
			return
		}
		e.formsLeft--
		f[tail] = map[string]bool{}
	}
	if len(f[tail]) < numberDistinct {
		f[tail][v] = true
		e.formed[pos] = e.formed[pos] || len(f[tail]) == numberDistinct
	}
}

// varied reports whether the one-digit number at pos is a field: it takes
// numberDistinct values, and in a folder name numberDistinct of those
// folders hold one relative shape.
func (e *digitEvidence) varied(pos position) bool {
	if len(e.values[pos]) < numberDistinct {
		return false
	}
	return pos.kind != 'd' || e.formed[pos]
}

// prefixCounters holds up to pairEvidenceMin distinct counter values seen
// after one uppercase prefix at a prefixedCounter place.
type prefixCounters struct {
	n      uint8
	values [pairEvidenceMin]string
}

// prefixEvidence tracks distinct uppercase prefixes and their following
// counter values at each prefixedCounter place among siblings. A place opens
// by breadth (at least 3 prefixes each with >= 2 distinct counters) or by
// depth (at least 2 prefixes each with >= pairEvidenceMin distinct counters).
type prefixEvidence struct {
	seen  map[position]map[string]prefixCounters
	qual2 map[position]int
	qual4 map[position]int
	open  map[position]bool
}

func (e *prefixEvidence) see(pos position, prefix, counter string) {
	if e.open[pos] {
		return
	}
	if e.seen == nil {
		e.seen = map[position]map[string]prefixCounters{}
		e.qual2 = map[position]int{}
		e.qual4 = map[position]int{}
		e.open = map[position]bool{}
	}
	m := e.seen[pos]
	if m == nil {
		m = map[string]prefixCounters{}
		e.seen[pos] = m
	}
	pc := m[prefix]
	if pc.n >= pairEvidenceMin {
		return
	}
	for i := range pc.n {
		if pc.values[i] == counter {
			return
		}
	}
	pc.values[pc.n] = counter
	pc.n++
	m[prefix] = pc
	switch pc.n {
	case 2:
		e.qual2[pos]++
	case pairEvidenceMin:
		e.qual4[pos]++
	}
	if e.qual2[pos] >= 3 || e.qual4[pos] >= 2 {
		e.open[pos] = true
		delete(e.seen, pos)
		delete(e.qual2, pos)
		delete(e.qual4, pos)
	}
}

func (e *prefixEvidence) varied(pos position) bool {
	return e.open[pos]
}

// codeEvidence tracks distinct 3-letter uppercase codes at each upperCode or
// hyphenated 'e' place among leaf siblings. A place varies when at least 6
// distinct 3-letter uppercase codes appear, or at least 3 distinct codes with
// at least 2 of them repeated; for hyphenated 'e' places, uppercase codes must
// also account for at least 80% of observed siblings (upperFiles >= 4*otherFiles)
// so lowercase tokens cannot hitchhike on a small set of uppercase codes while
// stray outliers or 1-2 letter uppercase codes do not veto large collections.
type codeEvidence struct {
	counts     map[place]map[string]uint8
	open       map[place]bool
	upperFiles map[place]int
	otherFiles map[place]int
}

func (e *codeEvidence) see(pl place, v string) {
	if e.open[pl] {
		return
	}
	if e.counts == nil {
		e.counts = map[place]map[string]uint8{}
		e.open = map[place]bool{}
	}
	m := e.counts[pl]
	if m == nil {
		m = map[string]uint8{}
		e.counts[pl] = m
	}
	if m[v] < 2 {
		m[v]++
	}
	if len(m) >= 6 {
		e.open[pl] = true
		delete(e.counts, pl)
		return
	}
	if len(m) >= 3 {
		rep := 0
		for _, n := range m {
			if n >= 2 {
				rep++
			}
		}
		if rep >= 2 {
			e.open[pl] = true
			delete(e.counts, pl)
		}
	}
}

func (e *codeEvidence) seeHyphen(pl place, v string) {
	if uppercase(v) {
		if e.upperFiles == nil {
			e.upperFiles = map[place]int{}
		}
		e.upperFiles[pl]++
		if len(v) == 3 {
			e.see(pl, v)
		}
		return
	}
	if e.otherFiles == nil {
		e.otherFiles = map[place]int{}
	}
	e.otherFiles[pl]++
}

func (e *codeEvidence) varied(pl place) bool {
	if !e.open[pl] {
		return false
	}
	other := e.otherFiles[pl]
	return other == 0 || e.upperFiles[pl] >= 4*other
}

// componentShapes reads the relative shapes below the one-digit folders
// of the sample: the routes of the components of a key, joined by
// slashes, read once however many of its folders ask.
type componentShapes struct {
	items  sampleHeap
	shapes map[int]string
}

// shape is the relative shape of item index's key from byte at, which
// follows a slash, as tailShape reads it with no member name, or false
// where it has none.
func (c *componentShapes) shape(index, at int) (string, bool) {
	key := c.items[index].x.Key
	if strings.Contains(key[at:], ownName) {
		return "", false
	}
	shapes, ok := c.shapes[index]
	if !ok {
		var b strings.Builder
		for from := 0; ; {
			s, next := segmentAt(key, from)
			b.WriteString(routeShape(spellProvisional(scanSegment(s, next >= 0))))
			if next < 0 {
				break
			}
			b.WriteByte('/')
			from = next
		}
		shapes = b.String()
		c.shapes[index] = shapes
	}
	// A route holds no slash, so the shape from the component at follows
	// as many slashes as key[:at] holds.
	for range strings.Count(key[:at], "/") {
		shapes = shapes[strings.IndexByte(shapes, '/')+1:]
	}
	return shapes, true
}

func visitSample(items sampleHeap, reasons map[string]bool, refused map[string]bool, emit func(*model)) {
	// A small category needs complete discovery and repeated observations of every name.
	fanout := TemplateFanoutK
	if !reasons["sample_limit"] {
		fanout = 2
	}
	w := &sampleWalk{items: items, reasons: reasons, refused: refused, emit: emit, fanout: fanout, below: componentShapes{items: items, shapes: map[int]string{}}}
	set := make([]cursor, len(items))
	for i := range set {
		set[i].index = i
	}
	w.visit(set, nil, 0, nil)
}

// sampleWalk is one walk of the sample's folders (visitSample): the
// sample, the reasons it adds to, where it emits the rows of file names
// it finds, the fanout a category needs and the shapes below one-digit
// folders.
type sampleWalk struct {
	items   sampleHeap
	reasons map[string]bool
	// refused holds the rules of groups of ids not to take, by the path
	// that ends in them and the pinned captures above them (groupKey).
	refused map[string]bool
	emit    func(*model)
	fanout  int
	below   componentShapes
}

// pathKey names a path of rules, or the beginning of one.
func pathKey(path []rule) string {
	data, _ := json.Marshal(path)
	return string(data)
}

// groupKey names the group of ids that path ends in, below folders whose
// pinned captures hold pins, by capture ("" for one not pinned): groups
// of one path below folders pinned apart are groups of their own.
func groupKey(path []rule, pins []string) string {
	key := pathKey(path)
	if slices.ContainsFunc(pins, func(v string) bool { return v != "" }) {
		data, _ := json.Marshal(pins)
		key += string(data)
	}
	return key
}

// siblings is what the names at one place of the walk show of each other:
// the leaves and the folder names, each folder once, the folder of each
// name (folderOf, -1 for a leaf), and the evidence that decides which of
// their captures are fields and which folder names make a category.
type siblings struct {
	leaves, dirs     []leafEntry
	folderOf         []int
	wide, leafWide   map[place]bool
	openEnum         map[position]bool
	oneDigits        *digitEvidence
	prefixes         prefixEvidence
	codes            codeEvidence
	mask             int
	literal          map[string]int
	counts, repeated map[string]int
}

// visit groups the names at set, which share path, by the rule of their
// segment here, emits the rows of file names, and walks on into folders.
// pinned is the captures of path that are pinned, and pins their values,
// by capture.
func (w *sampleWalk) visit(set []cursor, path []rule, pinned uint16, pins []string) {
	items := w.items
	sb := w.siblings(set)
	groups := map[branchKey][]cursor{}
	for j := range sb.leaves {
		sb.leafKey(&sb.leaves[j])
	}
	pathFields := 0
	for _, r := range path {
		pathFields += strings.Count(r.Shape, mark)
	}
	// A group of ids that owned too few ids in a count of the sample is
	// refused here (claimSample).
	refused := func(r rule) bool {
		return len(w.refused) > 0 && w.refused[groupKey(append(path[:len(path):len(path)], r), pins)]
	}
	idFamilies(sb.leaves, pathFields, false, refused)
	for _, l := range sb.leaves {
		groups[l.key] = append(groups[l.key], l.cursor)
	}
	for j := range sb.dirs {
		sb.dirs[j].key = sb.dirKey(&sb.dirs[j], w.fanout)
	}
	idFamilies(sb.dirs, pathFields, true, refused)
	for i, c := range set {
		if d := sb.folderOf[i]; d >= 0 {
			groups[sb.dirs[d].key] = append(groups[sb.dirs[d].key], c)
		}
	}
	var reader tokenReader
	for key, rows := range groups {
		delete(groups, key)
		edge, leaf := key.rule, key.leaf
		mask := pinned
		if key.mask != 0 {
			mask |= key.mask << pathFields
		}
		if !leaf {
			// The values of the folder's pinned captures, which every
			// folder of the group shares, read against edge so pinned
			// provisional captures stay aligned with edge.Shape.
			below := append(slices.Clone(pins), make([]string, strings.Count(edge.Shape, mark))...)
			if key.mask != 0 {
				name, _ := segmentAt(items[rows[0].index].x.Key, rows[0].pos)
				seg := folderSegment(name)
				p, _ := reader.folderPart(&seg, edge)
				for i, v := range p.values {
					if key.mask&(1<<i) != 0 {
						below[len(pins)+i] = v
					}
				}
			}
			for i, c := range rows {
				_, rows[i].pos = segmentAt(items[c.index].x.Key, c.pos)
			}
			w.visit(rows, append(path, edge), mask, below)
			continue
		}
		w.emitLeaves(append(slices.Clone(path), edge), rows, mask, pathFields, &reader)
	}
}

// siblings reads the names at set.
func (w *sampleWalk) siblings(set []cursor) *siblings {
	items := w.items
	sb := &siblings{wide: map[place]bool{}, leafWide: map[place]bool{}, openEnum: map[position]bool{}, oneDigits: newDigitEvidence(), literal: map[string]int{}, counts: map[string]int{}, repeated: map[string]int{}}
	enums := map[position]siblingCodes{}
	// The entries of the file names are large: they are made at once.
	files := 0
	for _, c := range set {
		if strings.IndexByte(items[c.index].x.Key[c.pos:], '/') < 0 {
			files++
		}
	}
	sb.leaves = make([]leafEntry, 0, files)
	// The folder names read, and the last, which the next name mostly
	// shares, as the names are in key order; below a folder of the walk
	// that joins several parents, a folder name may come back.
	sb.folderOf = make([]int, len(set))
	folders := map[string]int{}
	var lastDir string
	d, numeric := -1, false
	for ci, c := range set {
		s, next := segmentAt(items[c.index].x.Key, c.pos)
		sb.folderOf[ci] = -1
		if next < 0 {
			w.observeFile(sb, enums, c, s)
			continue
		}
		if d < 0 || s != lastDir {
			var seen bool
			if d, seen = folders[s]; !seen {
				d = len(sb.dirs)
				folders[s] = d
				p := folderSegment(s).scan
				route := routeShape(p.shape)
				sb.dirs = append(sb.dirs, leafEntry{name: s, cursor: c, scan: p, route: route})
				for i, cp := range captures(p.shape) {
					if cp.kind == prefixCode && i+1 < len(p.values) {
						sb.prefixes.see(position{route, i, 'd'}, p.values[i], p.values[i+1])
					}
				}
			}
			lastDir, numeric = s, numericDirectory(s)
		}
		sb.folderOf[ci] = d
		w.observeFolder(sb, d, numeric, c, next)
	}
	sb.finish(enums)
	return sb
}

// observeFile reads file name s, at cursor c: the places where it shows a
// wide number, its one-digit numbers, prefixed counters, uppercase codes, and
// the values of its short fields in its parent, in enums, where the sample is
// complete.
func (w *sampleWalk) observeFile(sb *siblings, enums map[position]siblingCodes, c cursor, s string) {
	p := scanSegment(s, false)
	shape := routeShape(p.shape)
	sb.leaves = append(sb.leaves, leafEntry{name: s, cursor: c, scan: p, route: shape})
	recordEnum := func(i int, kind byte, v string) {
		if w.reasons["sample_limit"] {
			return
		}
		key := position{shape, i, kind}
		if enums[key] == nil {
			enums[key] = siblingCodes{}
		}
		parent := w.items[c.index].x.Key[:c.pos]
		if enums[key][parent] == nil {
			enums[key][parent] = map[string]int{}
		}
		enums[key][parent][v]++
	}
	for i, cp := range captures(p.shape) {
		v := p.values[i]
		switch cp.kind {
		case 'n', 'y', 'D', 'h':
			// The ordinary numeric route already admits this position.
			sb.leafWide[place{shape, i}] = true
		case prefixCode:
			if i+1 < len(p.values) {
				sb.prefixes.see(position{shape, i, 'i'}, v, p.values[i+1])
			}
		case oneDigit:
			sb.oneDigits.see(position{shape, i, 'i'}, v)
		case 'i':
			sb.oneDigits.see(position{shape, i, 'i'}, v)
			// Only open a one-digit counter at the end of the basename.
			if cp.rest == suffix(s) {
				recordEnum(i, cp.kind, v)
			}
		case upperCode:
			sb.codes.see(place{shape, i}, v)
			recordEnum(i, cp.kind, v)
		case 'e':
			sb.codes.seeHyphen(place{shape, i}, v)
			recordEnum(i, cp.kind, v)
		}
	}
}

// observeFolder reads a name under folder d of the siblings, at cursor c,
// whose relative path begins at next: with numeric the folder's wide and
// one-digit numbers and the relative shape under them, and where the
// folder is literal one more name of it.
func (w *sampleWalk) observeFolder(sb *siblings, d int, numeric bool, c cursor, next int) {
	dir := &sb.dirs[d]
	if numeric {
		var tail string
		formed := false
		for i, v := range dir.scan.values {
			if len(v) > 1 {
				sb.wide[place{dir.route, i}] = true
				continue
			}
			sb.oneDigits.see(position{dir.route, i, 'd'}, v)
			if tail == "" {
				tail, formed = w.below.shape(c.index, next)
			}
			if formed {
				sb.oneDigits.seeForm(position{dir.route, i, 'd'}, v, tail)
			}
		}
	}
	if shortHex(dir.name) || len(dir.scan.values) == 0 {
		sb.literal[dir.name]++
	}
}

// finish settles what the names read show: the short fields that
// matching sibling vocabularies open, the widths of hex folder names that
// are shards, and the classes of the literal folder names that may make a
// category.
func (sb *siblings) finish(enums map[position]siblingCodes) {
	// Vary a short field only with matching sibling vocabularies in a complete sample.
	for pos, parents := range enums {
		sb.openEnum[pos] = parents.corroborated(pos.kind)
	}
	var hexCount, letters, counters [5]int
	for s := range sb.literal {
		if shortHex(s) {
			hexCount[len(s)]++
			if !digits(s) {
				letters[len(s)]++
				if letterThenDigits(s) {
					counters[len(s)]++
				}
			}
		}
	}
	for width, n := range hexCount {
		// Require at least one letter-bearing shortHex sibling that is not a
		// letter+digits counter (such as A01..F12 in a 96-well plate) before
		// treating width-w names as hex shards.
		if letters[width] > counters[width] && (n >= 4 || width >= 2 && n > letters[width]) {
			sb.mask |= 1 << width
		}
	}
	for s, n := range sb.literal {
		if !categoryName(s, sb.mask) {
			delete(sb.literal, s)
			continue
		}
		class := classify(s)
		sb.counts[class]++
		if n > 1 {
			sb.repeated[class]++
		}
	}
}

// dirRule is the rule of folder name s, whose scan's route is route, among
// its siblings: a hex shard, a category of names that repeat, or the
// route.
func (sb *siblings) dirRule(s, route string, fanout int) rule {
	r := rule{Shape: route}
	if shortHex(s) && sb.mask&(1<<len(s)) != 0 {
		return rule{Shape: mark + "s", Width: len(s)}
	}
	if shortHexRoute(r.Shape) {
		r.HexMask = sb.mask
	}
	if sb.literal[s] == 0 {
		return r
	}
	class := classify(s)
	if sb.counts[class] > TemplateFanoutK || sb.counts[class] > fanout && sb.counts[class] == sb.repeated[class] {
		return rule{Shape: mark + "w", Category: class, HexMask: sb.mask}
	}
	return r
}

// dirKey is the key that groups folder l: its rule, with uncorroborated
// prefixed-counter prefixes spelled literally and unvaried one-digit numbers
// pinned.
func (sb *siblings) dirKey(l *leafEntry, fanout int) branchKey {
	r := sb.dirRule(l.name, l.route, fanout)
	if r.Category != "" || r.Width != 0 {
		return branchKey{rule: r}
	}
	p, route := l.scan, l.route
	numeric := numericDirectory(l.name)
	if !numeric && !hasProvisional(p.shape) {
		return branchKey{rule: r}
	}
	key := branchKey{rule: r}
	var shape strings.Builder
	kept := 0
	tail := p.shape
	for i, c := range captures(p.shape) {
		v, kind := p.values[i], c.kind
		shape.WriteString(c.literal)
		tail = c.rest
		if kind == prefixCode && !sb.prefixes.varied(position{route, i, 'd'}) {
			shape.WriteString(v)
			continue
		}
		shape.WriteByte(0)
		shape.WriteByte(routeKind(kind))
		if numeric && len(v) == 1 && digit(v[0]) && !sb.wide[place{route, i}] && !sb.oneDigits.varied(position{route, i, 'd'}) {
			key.mask |= 1 << kept
			key.singles += v
		}
		kept++
	}
	shape.WriteString(tail)
	key.rule.Shape = shape.String()
	if shortHexRoute(key.rule.Shape) {
		key.rule.HexMask = sb.mask
	}
	return key
}

// leafKey sets the key of leaf l: its route, with unvaried one-digit numbers,
// prefixed-counter prefixes, and short codes pinned. Pinned provisional
// captures are spelled literally into the rule and take no capture slot.
func (sb *siblings) leafKey(l *leafEntry) {
	p, route := l.scan, l.route
	hasAnchor := false
	for i, c := range captures(p.shape) {
		switch c.kind {
		case upperCode, 'e', prefixCode:
			continue
		case 'i', oneDigit:
			if (c.kind == 'i' && sb.openEnum[position{route, i, 'i'}]) || sb.leafWide[place{route, i}] || sb.oneDigits.varied(position{route, i, 'i'}) {
				hasAnchor = true
			}
		default:
			hasAnchor = true
		}
	}
	key := branchKey{leaf: true}
	var shape strings.Builder
	kept := 0
	tail := p.shape
	for i, c := range captures(p.shape) {
		v, kind := p.values[i], c.kind
		shape.WriteString(c.literal)
		tail = c.rest
		var pin, spell bool
		switch kind {
		case prefixCode:
			pin = !sb.prefixes.varied(position{route, i, 'i'})
			spell = pin
		case upperCode:
			pin = !hasAnchor || (!sb.codes.varied(place{route, i}) && !sb.openEnum[position{route, i, upperCode}])
			spell = pin
		case oneDigit:
			pin = !sb.leafWide[place{route, i}] && !sb.oneDigits.varied(position{route, i, 'i'})
			spell = pin
		case 'e':
			pin = !sb.openEnum[position{route, i, 'e'}] && !(hasAnchor && sb.codes.varied(place{route, i}))
		case 'i':
			pin = !sb.openEnum[position{route, i, 'i'}] && !sb.leafWide[place{route, i}] && !sb.oneDigits.varied(position{route, i, 'i'})
		}
		if spell {
			shape.WriteString(v)
			continue
		}
		shape.WriteByte(0)
		shape.WriteByte(routeKind(kind))
		if pin {
			key.mask |= 1 << kept
			key.singles += v + "/"
		}
		kept++
	}
	shape.WriteString(tail)
	key.rule.Shape = shape.String()
	l.key = key
}

// emitLeaves emits the row of file names that rules, the path to a leaf
// rule, makes of rows, the names grouped by it, where it has captures
// within the limit and a field that varies, or a partition.
func (w *sampleWalk) emitLeaves(rules []rule, rows []cursor, mask uint16, pathFields int, reader *tokenReader) {
	items := w.items
	nfields := pathFields + strings.Count(rules[len(rules)-1].Shape, mark)
	partition := false
	for _, r := range rules {
		partition = partition || strings.Contains(r.Shape, mark+"p")
	}
	if nfields > TemplateMaxFields {
		w.reasons["field_limit"] = true
		return
	}
	if nfields == 0 || len(rows) == 1 && !partition {
		return
	}
	var g tally
	// The folders of the last name and their parts, which the next name
	// mostly shares, as the names are in key order.
	var folders []string
	var folderParts []part
	// The segments and parts of each name, in buffers reused for the next.
	var raw []string
	var ps []part
	for _, c := range rows {
		it := items[c.index]
		raw = raw[:0]
		for k, more := it.x.Key, true; more; {
			var s string
			s, k, more = strings.Cut(k, "/")
			raw = append(raw, s)
		}
		ps = slices.Grow(ps[:0], len(raw))[:len(raw)]
		last := len(raw) - 1
		for i, s := range raw {
			if i < last && i < len(folders) && folders[i] == s {
				ps[i] = folderParts[i]
				continue
			}
			// Each segment's rule is the one discovery made of it, so the
			// segment fits it.
			if i < last {
				seg := folderSegment(s)
				ps[i], _ = reader.folderPart(&seg, rules[i])
			} else {
				seg := segment{name: s, scan: scanSegment(s, false)}
				ps[i], _ = reader.fit(&seg, rules[i])
			}
			if i < last {
				folders = append(folders[:i], s)
				folderParts = append(folderParts[:i], ps[i])
			}
		}
		addM(&g.m, it.measure())
		observeFields(&g, ps, 0)
	}
	row := renderRow(rules, &g)
	if len(row.Fields) > 0 && (partition || slices.ContainsFunc(g.fields, func(f Evidence) bool { return f.Multiple })) {
		w.emit(&model{path: rules, guards: g.fields, pinned: mask, row: row})
	}
}

// Prefer the better sampled family when different scanner predicates share a title.
func preferModel(a, b *model, by rankOrder) bool {
	if rankedBefore(a.row.Measure, b.row.Measure, a.row.Template, b.row.Template, by) {
		return true
	}
	if rankedBefore(b.row.Measure, a.row.Measure, b.row.Template, a.row.Template, by) {
		return false
	}
	return pathKey(a.path) < pathKey(b.path)
}

// discoverRefusing discovers the rows of file names of the sample, taking
// no group of ids whose path refused holds (sampleWalk.refused).
func discoverRefusing(items sampleHeap, reasons map[string]bool, refused map[string]bool) ([]*model, int) {
	counts := map[string]int{}
	var models, large []*model
	limit := FrozenRouteLimit
	retain := func(list []*model, m *model, by rankOrder) []*model {
		i := sort.Search(len(list), func(i int) bool { return preferModel(m, list[i], by) })
		if i >= limit {
			return list
		}
		for j, old := range list {
			if old.row.Template == m.row.Template {
				if !preferModel(m, old, by) {
					return list
				}
				list = slices.Delete(list, j, j+1)
				break
			}
		}
		list = slices.Insert(list, i, m)
		return list[:min(len(list), limit)]
	}
	admit := func(m *model) {
		models = retain(models, m, rankByCountThenBytes)
		large = retain(large, m, rankByBytes)
	}

	visitSample(items, reasons, refused, func(m *model) {
		counts[m.row.Template]++
		admit(m)
	})
	if len(models) == FrozenRouteLimit {
		models = models[:FrozenRouteLimit-12]
		for _, m := range large {
			if !slices.ContainsFunc(models, func(old *model) bool { return old.row.Template == m.row.Template }) {
				models = append(models, m)
			}
			if len(models) == FrozenRouteLimit {
				break
			}
		}
	}
	if len(counts) > FrozenRouteLimit {
		reasons["model_limit"] = true
	}
	// Only revisit titles actually entering the bounded shortlist. Keep paths
	// correlated across segments: taking their Cartesian product would also
	// admit mixed paths that neither original predicate accepted.
	collisions := map[string]*model{}
	for _, m := range models {
		if counts[m.row.Template] > 1 {
			collisions[m.row.Template] = m
		}
	}
	if len(collisions) > 0 {
		visitSample(items, reasons, refused, func(other *model) {
			primary := collisions[other.row.Template]
			if primary == nil || slices.Equal(primary.path, other.path) {
				return
			}
			if counts[other.row.Template] > FrozenRouteLimit || !compatibleCaptures(primary, other) {
				reasons["ambiguous_title"] = true
				return
			}
			primary.alternatives = append(primary.alternatives, learnedPath{other.path, other.pinned})
		})
		// Each alternative's encoding is made once, not at each comparison.
		type keyed struct {
			key  string
			path learnedPath
		}
		for _, m := range collisions {
			paths := make([]keyed, len(m.alternatives))
			for i, a := range m.alternatives {
				paths[i] = keyed{pathKey(a.rules), a}
			}
			slices.SortFunc(paths, func(a, b keyed) int { return strings.Compare(a.key, b.key) })
			for i, k := range paths {
				m.alternatives[i] = k.path
			}
		}
	}
	return models, len(counts)
}

// A single published field must occupy the same position in every alternative.
func compatibleCaptures(a, b *model) bool {
	if len(a.path) != len(b.path) || !slices.Equal(frozenConstraints(a), frozenConstraints(b)) {
		return false
	}
	for i, r := range a.path {
		if strings.Count(r.Shape, mark) != strings.Count(b.path[i].Shape, mark) {
			return false
		}
	}
	for i, g := range a.guards {
		other := b.guards[i]
		if (g.Name == nil) != (other.Name == nil) || g.Name != nil && *g.Name != *other.Name {
			return false
		}
	}
	return true
}

// numericDirectory reports whether the one-digit numbers of a folder name
// are pinned until siblings vary them (digitEvidence.varied) or show a
// wider number at their place: a bare decimal, a dotted version or a
// trailing counter.
func numericDirectory(name string) bool {
	i := strings.LastIndexAny(name, "_-") + 1
	if trailingDirectoryCounter(name, i, len(name), true) && digits(name[i:]) {
		return true
	}
	return len(name) > 0 && digit(name[0]) && (digits(name) || strings.ContainsRune(name, '.'))
}

func frozenConstraints(m *model) []string {
	if m.row.Rule != nil {
		return m.row.Rule.Fixed
	}
	return m.predicate().Fixed
}
