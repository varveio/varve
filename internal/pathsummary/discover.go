// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// numberDistinct is the number of distinct values a one-digit number must
// take at one place, in a file name or a folder name, before it is read as
// a field without a wider value beside it: three versions, levels or chunk
// coordinates, where two may be a pair of unrelated names. Folders must
// also hold one form: numberDistinct of them share a relative shape, as
// chunk coordinates and pyramid levels do and unrelated subtrees do not.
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
			if first[v] == 0 || len(parents) == 1 && n < 2 && (kind != 'i' || len(values) < 3) {
				return false
			}
		}
	}
	return first != nil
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
}

func newDigitEvidence() *digitEvidence {
	return &digitEvidence{values: map[position]map[string]bool{}, forms: map[position]map[string]map[string]bool{}, formsLeft: formLimit}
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
	}
}

// varied reports whether the one-digit number at pos is a field: it takes
// numberDistinct values, and in a folder name numberDistinct of those
// folders hold one relative shape, as chunk coordinates and pyramid levels
// do and unrelated subtrees do not.
func (e *digitEvidence) varied(pos position) bool {
	if len(e.values[pos]) < numberDistinct {
		return false
	}
	if pos.kind != 'd' {
		return true
	}
	for _, held := range e.forms[pos] {
		if len(held) >= numberDistinct {
			return true
		}
	}
	return false
}

// componentShapes reads the relative shapes below the one-digit folders
// of the sample: the route of each component of a key, read once however
// many of its folders ask.
type componentShapes struct {
	items  sampleHeap
	shapes map[int][]string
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
		parts := strings.Split(key, "/")
		shapes = make([]string, len(parts))
		for j, p := range parts {
			shapes[j] = routeShape(literalOnes(scanSegment(p, j+1 < len(parts))))
		}
		c.shapes[index] = shapes
	}
	return strings.Join(shapes[strings.Count(key[:at], "/"):], "/"), true
}

func visitSample(items sampleHeap, reasons map[string]bool, emit func(*model)) {
	// A small category needs complete discovery and repeated observations of every name.
	fanout := TemplateFanoutK
	if !reasons["sample_limit"] {
		fanout = 2
	}

	below := componentShapes{items: items, shapes: map[int][]string{}}
	var visit func([]cursor, []rule, uint16)
	visit = func(set []cursor, path []rule, pinned uint16) {
		literal := map[string]int{}
		repeated := map[string]int{}
		counts := map[string]int{}
		var hexCount, letters [5]int
		// The places where a sibling shows a wider number, in folder
		// names and in file names.
		wide := map[position]bool{}
		leafWide := map[position]bool{}
		enums := map[position]siblingCodes{}
		ones := newDigitEvidence()
		// The leaves as the scan reads them; then the token families
		// that take some of them (idFamilies).
		var leaves []leafEntry
		for _, c := range set {
			s, next := segmentAt(items[c.index].x.Key, c.pos)
			if next < 0 {
				p := scanSegment(s, false)
				shape := routeShape(p.shape)
				leaves = append(leaves, leafEntry{name: s, cursor: c, scan: p, route: shape})
				tail := p.shape
				for i, v := range p.values {
					at := strings.IndexByte(tail, 0)
					switch tail[at+1] {
					case 'n', 'y', 'D', 'h':
						// The ordinary numeric route already admits this position.
						leafWide[position{shape, i, 0}] = true
					case oneDigit:
						ones.see(position{shape, i, 'i'}, v)
					case 'i':
						ones.see(position{shape, i, 'i'}, v)
						// Only open a one-digit counter at the end of the basename.
						if tail[at+2:] != suffix(s) {
							break
						}
						fallthrough
					case 'e':
						if reasons["sample_limit"] {
							break
						}
						key := position{shape, i, tail[at+1]}
						if enums[key] == nil {
							enums[key] = siblingCodes{}
						}
						parent := items[c.index].x.Key[:c.pos]
						if enums[key][parent] == nil {
							enums[key][parent] = map[string]int{}
						}
						enums[key][parent][v]++
					}
					tail = tail[at+2:]
				}
				continue
			}
			p := scanSegment(s, true)
			if numericDirectory(s) {
				shape := routeShape(p.shape)
				var tail string
				formed := false
				for i, v := range p.values {
					if len(v) > 1 {
						wide[position{shape, i, 0}] = true
						continue
					}
					ones.see(position{shape, i, 'd'}, v)
					if tail == "" {
						tail, formed = below.shape(c.index, next)
					}
					if formed {
						ones.seeForm(position{shape, i, 'd'}, v, tail)
					}
				}
			}
			if !shortHex(s) && len(p.values) != 0 {
				continue
			}
			literal[s]++
			if literal[s] > 1 {
				continue
			}
			if shortHex(s) {
				hexCount[len(s)]++
				if !digits(s) {
					letters[len(s)]++
				}
			}
		}
		// Vary a short field only with matching sibling vocabularies in a complete sample.
		openEnum := map[position]bool{}
		for pos, parents := range enums {
			openEnum[pos] = parents.corroborated(pos.kind)
		}
		mask := 0
		for w, n := range hexCount {
			if letters[w] > 0 && (n >= 4 || w >= 2 && n > letters[w]) {
				mask |= 1 << w
			}
		}
		for s, n := range literal {
			if !categoryName(s, mask) {
				delete(literal, s)
				continue
			}
			class := classify(s)
			counts[class]++
			if n > 1 {
				repeated[class]++
			}
		}

		dirRule := func(s string) rule {
			p := scanSegment(s, true)
			r := rule{Shape: routeShape(p.shape)}
			switch {
			case shortHex(s) && mask&(1<<len(s)) != 0:
				r = rule{Shape: mark + "s", Width: len(s)}
			case shortHex(s) && !digits(s):
				r.Shape = s
				fallthrough
			default:
				if r.Shape == mark+"q" {
					r.HexMask = mask
				}
				if literal[s] == 0 {
					break
				}
				class := classify(s)
				group := counts[class] > TemplateFanoutK || counts[class] > fanout && counts[class] == repeated[class]
				if group {
					r = rule{Shape: mark + "w", Category: class, HexMask: mask}
				}
			}
			return r
		}
		groups := map[branchKey][]cursor{}
		var reader tokenReader
		for j := range leaves {
			l := &leaves[j]
			p, route := l.scan, l.route
			key := branchKey{leaf: true}
			// A pinned oneDigit capture is spelled in the rule, so that it
			// takes no place among a rule's captures; matching reads it
			// back (readTokens).
			var shape strings.Builder
			kept := 0
			tail := p.shape
			for i, v := range p.values {
				at := strings.IndexByte(tail, 0)
				kind := tail[at+1]
				shape.WriteString(tail[:at])
				tail = tail[at+2:]
				open := openEnum[position{route, i, kind}]
				pin := !open && (kind == 'e' || (kind == 'i' || kind == oneDigit) && !leafWide[position{route, i, 0}] && !ones.varied(position{route, i, 'i'}))
				if pin && kind == oneDigit {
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
		pathFields := 0
		for _, r := range path {
			pathFields += strings.Count(r.Shape, mark)
		}
		idFamilies(leaves, pathFields)
		for _, l := range leaves {
			groups[l.key] = append(groups[l.key], l.cursor)
		}
		for _, c := range set {
			name, at := segmentAt(items[c.index].x.Key, c.pos)
			if at < 0 {
				continue
			}
			key := branchKey{rule: dirRule(name)}
			if key.rule.Category == "" && key.rule.Width == 0 && numericDirectory(name) {
				p := scanSegment(name, true)
				for i, v := range p.values {
					if len(v) == 1 && digit(v[0]) && !wide[position{key.rule.Shape, i, 0}] && !ones.varied(position{key.rule.Shape, i, 'd'}) {
						key.mask |= 1 << i
						key.singles += v
					}
				}
			}
			groups[key] = append(groups[key], c)
		}
		for key, rows := range groups {
			delete(groups, key)
			edge, leaf := key.rule, key.leaf
			mask := pinned
			if key.mask != 0 {
				mask |= key.mask << pathFields
			}
			if !leaf {
				for i, c := range rows {
					_, rows[i].pos = segmentAt(items[c.index].x.Key, c.pos)
				}
				visit(rows, append(path, edge), mask)
				continue
			}
			rules := append(slices.Clone(path), edge)
			nfields := pathFields + strings.Count(edge.Shape, mark)
			partition := false
			for _, r := range rules {
				partition = partition || strings.Contains(r.Shape, mark+"p")
			}
			if nfields > TemplateMaxFields {
				reasons["field_limit"] = true
				continue
			}
			if nfields == 0 || len(rows) == 1 && !partition {
				continue
			}
			var g tally
			for _, c := range rows {
				it := items[c.index]
				raw := strings.Split(it.x.Key, "/")
				ps := make([]part, len(raw))
				for i, s := range raw {
					r := rules[i]
					switch {
					case r.Width != 0:
						ps[i] = part{mark + "s", []string{s}}
					case r.Category != "":
						ps[i] = part{mark + "w", []string{s}}
					default:
						ps[i] = scanSegment(s, i+1 < len(raw))
						if shortHex(s) && !digits(s) && i+1 < len(raw) {
							ps[i] = part{shape: s}
						}
						if i+1 == len(raw) {
							// The leaf's rule is its key's, which discovery
							// made of this scan, or of this name's id reading,
							// spelling only values that every name of the key
							// shares; so the name projects on it, and ok is
							// always true.
							ps[i], _ = readTokens(&reader, s, ps[i], r.Shape)
						}
					}
				}
				addM(&g.m, it.measure())
				observeFields(&g, ps, 0)
			}
			row := renderRow(rules, &g)
			if len(row.Fields) > 0 && (partition || slices.ContainsFunc(g.fields, func(f Evidence) bool { return f.Multiple })) {
				indexes := make([]int32, len(rows))
				for i, c := range rows {
					indexes[i] = int32(c.index)
				}
				emit(&model{path: rules, guards: g.fields, pinned: mask, row: row, items: indexes})
			}
		}
	}
	set := make([]cursor, len(items))
	for i := range set {
		set[i].index = i
	}
	visit(set, nil, 0)
}

// Prefer the better sampled family when different scanner predicates share a title.
func preferModel(a, b *model, by string) bool {
	if rankedBefore(a.row.Measure, b.row.Measure, a.row.Template, b.row.Template, by) {
		return true
	}
	if rankedBefore(b.row.Measure, a.row.Measure, b.row.Template, a.row.Template, by) {
		return false
	}
	x, _ := json.Marshal(a.path)
	y, _ := json.Marshal(b.path)
	return string(x) < string(y)
}

func discoverSample(items sampleHeap, reasons map[string]bool) ([]*model, int) {
	counts := map[string]int{}
	var models, large []*model
	limit := FrozenRouteLimit
	retain := func(list []*model, m *model, by string) []*model {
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
		models = retain(models, m, "blended")
		large = retain(large, m, "bytes")
	}

	visitSample(items, reasons, func(m *model) {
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
		visitSample(items, reasons, func(other *model) {
			primary := collisions[other.row.Template]
			if primary == nil || slices.Equal(primary.path, other.path) {
				return
			}
			if counts[other.row.Template] > FrozenRouteLimit || !compatibleCaptures(primary, other) {
				reasons["ambiguous_title"] = true
				return
			}
			primary.alternatives = append(primary.alternatives, other.path)
			primary.items = append(primary.items, other.items...)
		})
		for _, m := range collisions {
			slices.SortFunc(m.alternatives, func(a, b []rule) int {
				x, _ := json.Marshal(a)
				y, _ := json.Marshal(b)
				return strings.Compare(string(x), string(y))
			})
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
