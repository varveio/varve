// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

type rule = SegmentRule

// SegmentRule uses the versioned scanner shape. NUL followed by a type byte marks a capture.
// IDWidths, for a shape with id captures, is the width in characters of
// each id capture in order, comma separated: an id capture takes only a
// token of its width, the width of the ids it was learned from.
type SegmentRule struct {
	Shape    string `json:"shape"`
	Category string `json:"category,omitempty"`
	Width    int    `json:"hex_width,omitempty"`
	HexMask  int    `json:"excluded_hex_widths,omitempty"`
	IDWidths string `json:"id_widths,omitempty"`
}

// Predicate matches each segment independently. Nonempty Fixed entries constrain scanner captures in path order.
type Predicate struct {
	Segments []SegmentRule `json:"segments"`
	// Alternatives are complete segment paths with the same capture positions
	// and fixed constraints. Matching any one of them admits the record.
	Alternatives [][]SegmentRule `json:"alternative_segments,omitempty"`
	Fixed        []string        `json:"fixed"`

	// Folder, when set, is the whole predicate of a repeated-folder row,
	// which has no Segments. No row of file names in the same answer
	// accepts a file that it accepts.
	Folder *FolderRule `json:"folder,omitempty"`
}

// wellFormed reports whether a count can apply p: a repeated folder whose
// Fixed pins nothing, or segments whose paths each hold one capture of a
// segment kind for each entry of Fixed, within the limits on fields, depth
// and alternatives, and render one template and one set of partitions.
// Loading refuses any other.
func (p *Predicate) wellFormed() bool {
	if len(p.Fixed) > TemplateMaxFields {
		return false
	}
	if p.Folder != nil {
		return len(p.Segments) == 0 && len(p.Alternatives) == 0 && !slices.ContainsFunc(p.Fixed, func(v string) bool { return v != "" }) && p.Folder.wellFormed(len(p.Fixed))
	}
	if len(p.Fixed) == 0 || len(p.Segments) == 0 || len(p.Segments) > TemplateDepthLimit || len(p.Alternatives) > FrozenRouteLimit {
		return false
	}
	for _, path := range append([][]SegmentRule{p.Segments}, p.Alternatives...) {
		if len(path) != len(p.Segments) {
			return false
		}
		n := 0
		for i, r := range path {
			c, ok := shapeCaptures(r.Shape)
			want, _ := shapeCaptures(p.Segments[i].Shape)
			if !ok || c != want || r.Width < 0 || r.Width != 0 && r.Shape != mark+"s" || r.Category != "" && r.Shape != mark+"w" || !r.idWidthsWellFormed() {
				return false
			}
			n += c
		}
		if n != len(p.Fixed) {
			return false
		}
	}
	// A partition's capture is a field named by its key, which no value
	// pins, at the same place in every path.
	named := partitions(p.Segments)
	for i, v := range p.Fixed {
		if named[i] && v != "" {
			return false
		}
	}
	if len(p.Alternatives) > 0 {
		template := p.template(p.Segments)
		for _, path := range p.Alternatives {
			if p.template(path) != template || !slices.Equal(partitions(path), named) {
				return false
			}
		}
	}
	return true
}

// partitions reports, for each capture of path in order, whether it is a
// partition's value, a field named by its key.
func partitions(path []SegmentRule) []bool {
	var named []bool
	for _, r := range path {
		for _, c := range captures(r.Shape) {
			named = append(named, c.kind == 'p')
		}
	}
	return named
}

// template is the template that path renders to with p's fixed values,
// as a row renders it: each fixed capture spelled, each free one a field.
// path holds one capture for each entry of Fixed.
func (p *Predicate) template(path []SegmentRule) string {
	g := tally{fields: make([]Evidence, len(p.Fixed))}
	for i, v := range p.Fixed {
		g.fields[i] = Evidence{Complete: v != "", Min: v, Max: v, Multiple: v == ""}
	}
	return renderRow(path, &g).Template
}

// idWidthsWellFormed reports whether r has one width, a positive number,
// for each id capture of its shape, and none where it has none.
func (r rule) idWidthsWellFormed() bool {
	n := strings.Count(r.Shape, idMark)
	if n == 0 {
		return r.IDWidths == ""
	}
	widths := strings.Split(r.IDWidths, ",")
	if len(widths) != n {
		return false
	}
	for _, w := range widths {
		if v, err := strconv.Atoi(w); err != nil || v < 1 || strconv.Itoa(v) != w {
			return false
		}
	}
	return true
}

// shapeCaptures is the number of captures of a segment rule's shape, or
// false where a mark is not followed by a kind that a segment rule holds
// (segmentKind).
func shapeCaptures(shape string) (int, bool) {
	n, rest := 0, shape
	for _, c := range captures(shape) {
		if !segmentKind(c.kind) {
			return 0, false
		}
		n, rest = n+1, c.rest
	}
	if strings.Contains(rest, mark) {
		// A mark with no kind.
		return 0, false
	}
	return n, true
}

// segmentKind reports whether a segment rule's capture may have kind k:
// a kind of the scan or the id reading that routeKind keeps.
func segmentKind(k byte) bool {
	return k == 'q' || types[k] != "" && routeKind(k) == k && k != 'r' && k != 'f'
}

func (m *model) predicate() *Predicate {
	if m.folder != nil {
		return &Predicate{Folder: m.folder, Fixed: make([]string, len(m.guards))}
	}
	p := &Predicate{Segments: m.path, Alternatives: m.alternativeRules(), Fixed: make([]string, len(m.guards))}
	for i, g := range m.guards {
		if g.Complete && !g.Multiple && g.Name == nil {
			p.Fixed[i] = g.Min
		}
	}
	return p
}

// learnedPath is a path of a model's rule and the captures of it that the
// walk of the sample pinned; loaded rules pin none.
type learnedPath struct {
	rules  []rule
	pinned uint16
}

type model struct {
	// pinned is the captures of path that the walk of the sample pinned.
	pinned       uint16
	alternatives []learnedPath
	path         []rule
	guards       []Evidence
	group        tally
	row          Row

	// items are the sampled names that a count of the sample gives the
	// model (claimSample), by their index in the sample.
	items []int32

	// folder is the predicate of a repeated-folder row, nil for a row of
	// file names. While the search for repeated folders runs, members are
	// its folders in the sample and displaced the rows of file names, by
	// group, that leave the answer where it stays (folderSearch.admit).
	folder    *FolderRule
	members   []*sibling
	displaced [][]int32
}

// alternativeRules is the rules of m's alternatives, or nil where it has
// none.
func (m *model) alternativeRules() [][]rule {
	if len(m.alternatives) == 0 {
		return nil
	}
	paths := make([][]rule, len(m.alternatives))
	for i, a := range m.alternatives {
		paths[i] = a.rules
	}
	return paths
}

// A claim is one path of a rule's predicate, ranked for the files that more
// than one learned rule matches.
type claim struct {
	index        int
	path         []SegmentRule
	fixed        []string
	free, pinned int
	// alternative is the path's place among the predicate's paths: 0 for
	// Segments, i for Alternatives[i-1].
	alternative int
	// ids is the captures of ids of the path.
	ids       int
	encoded   string
	predicate string
}

// claimOrder lists every path of each predicate in the order the paths claim
// a file: fewer free captures first, then more pinned ones, then fewer
// captures of ids, which are the broadest, then by the JSON encodings of the
// path, the pinned values and the predicate. The order is total, so it does
// not depend on the order of predicates.
func claimOrder(predicates []*Predicate) []claim {
	var claims []claim
	for i, p := range predicates {
		free := 0
		for _, f := range p.Fixed {
			if f == "" {
				free++
			}
		}
		whole, _ := json.Marshal(p)
		for a, path := range append([][]SegmentRule{p.Segments}, p.Alternatives...) {
			ids := 0
			for _, r := range path {
				ids += strings.Count(r.Shape, idMark)
			}
			claims = append(claims, claim{index: i, path: path, fixed: p.Fixed, free: free, pinned: len(p.Fixed) - free, alternative: a, ids: ids, encoded: pathKey(path), predicate: string(whole)})
		}
	}
	slices.SortStableFunc(claims, func(a, b claim) int {
		return cmp.Or(
			cmp.Compare(a.free, b.free),
			cmp.Compare(b.pinned, a.pinned),
			cmp.Compare(a.ids, b.ids),
			strings.Compare(a.encoded, b.encoded),
			slices.Compare(a.fixed, b.fixed),
			strings.Compare(a.predicate, b.predicate),
		)
	})
	return claims
}

// Matches tests a key against the published capture constraints.
func (p *Predicate) Matches(key string, size int64) bool {
	if _, ok := eligible(key, size); !ok {
		return false
	}
	return p.match(splitPath(key), strings.Split(key, "/"))
}

func (p *Predicate) acceptsLeaf(ruleShape, shape string, values []string, offset int) bool {
	if ruleShape != shape || offset+len(values) != len(p.Fixed) {
		return false
	}
	for i, v := range values {
		if fixed := p.Fixed[offset+i]; fixed != "" && fixed != v {
			return false
		}
	}
	return true
}

// match reports whether p accepts the key whose segments are raw, and
// their scans parts (splitPath).
func (p *Predicate) match(parts []part, raw []string) bool {
	if p == nil {
		return false
	}
	if p.Folder != nil {
		_, _, ok := p.Folder.match(strings.Join(raw, "/"))
		return ok
	}
	return p.matchPath(p.Segments, parts, raw) || slices.ContainsFunc(p.Alternatives, func(path []rule) bool { return p.matchPath(path, parts, raw) })
}

func (p *Predicate) matchPath(path []rule, parts []part, raw []string) bool {
	if len(parts) == 0 || len(parts) != len(path) {
		return false
	}
	segs := make([]segment, len(parts))
	for i := range parts {
		segs[i] = segment{name: raw[i], scan: parts[i], dir: i+1 < len(parts)}
	}
	var reader tokenReader
	last := len(parts) - 1
	dirs, ok := matchSegments(path[:last], p.Fixed, segs[:last], &reader, nil)
	if !ok {
		return false
	}
	offset := 0
	for _, d := range dirs {
		offset += len(d.values)
	}
	leaf, ok := reader.fit(&segs[last], path[last])
	return ok && p.acceptsLeaf(path[last].Shape, routeShape(leaf.shape), leaf.values, offset)
}

// categoryName excludes names already assigned to shards or reserved as literal folders.
func categoryName(s string, hexMask int) bool {
	return !(shortHex(s) && (hexMask&(1<<len(s)) != 0 || scannedShortHex(s))) &&
		!isDesc(s) && !slices.Contains(vocabulary.reserved, s)
}

// matchSegments reads the folder segments segs against the rules of a
// path's folders (tokenReader.folderPart), and the values they capture
// against fixedValues. It appends to arena the part that each rule takes,
// which owns its values, and returns arena, or arena as it was and false,
// with the parts it appended cleared, so that the capacity past it holds
// no part of a read that failed. A caller that reads many paths reuses
// arena.
func matchSegments(segments []rule, fixedValues []string, segs []segment, reader *tokenReader, arena []part) ([]part, bool) {
	n := len(arena)
	if len(segs) != len(segments) {
		return arena, false
	}
	idx := 0
	for i, r := range segments {
		p, ok := reader.folderPart(&segs[i], r)
		if !ok {
			clear(arena[n:])
			return arena[:n], false
		}
		for _, v := range p.values {
			if idx >= len(fixedValues) || fixedValues[idx] != "" && fixedValues[idx] != v {
				clear(arena[n:])
				return arena[:n], false
			}
			idx++
		}
		arena = append(arena, p)
	}
	return arena, true
}

// folderSegment is folder name s as every rule and every reading reads
// it: its scan, except that a short hex name that is neither digits alone
// nor a letter+digits counter stays whole as a literal shape.
func folderSegment(s string) segment {
	p := scanSegment(s, true)
	if shortHex(s) && !scannedShortHex(s) {
		p = part{shape: s}
	}
	return segment{name: s, scan: p, dir: true}
}

// fitFolder projects seg onto rl and caches the cloned values on seg when seg
// has the rule's literal prefix and suffix.
func (r *tokenReader) fitFolder(seg *segment, rl rule) (part, bool) {
	if !strings.HasPrefix(seg.name, literalPrefix(rl.Shape)) || !strings.HasSuffix(seg.name, literalSuffix(rl.Shape)) {
		return part{}, false
	}
	// Rows of one folder rule share its projection; cache the last rule asked for.
	if !seg.fitted || seg.fitRule != rl {
		f, ok := r.fit(seg, rl)
		seg.fit, seg.fitOK = part{f.shape, slices.Clone(f.values)}, ok
		seg.fitRule, seg.fitted = rl, true
	}
	return seg.fit, seg.fitOK
}

// folderPart reads folder segment seg, made by folderSegment, against rl,
// the rule of its place in a path, as discovery and a count both do. It
// returns the part rl takes, which owns its values, or false.
func (r *tokenReader) folderPart(seg *segment, rl rule) (part, bool) {
	s, p := seg.name, seg.scan
	switch {
	case rl.Width != 0:
		if len(s) != rl.Width || !shortHex(s) {
			return part{}, false
		}
		return part{rl.Shape, []string{s}}, true
	case rl.Category != "":
		if len(p.values) != 0 || classify(s) != rl.Category || !categoryName(s, rl.HexMask) {
			return part{}, false
		}
		return part{rl.Shape, []string{s}}, true
	case hasIDCapture(rl.Shape):
		return r.fitFolder(seg, rl)
	}
	if shortHex(s) && rl.HexMask&(1<<len(s)) != 0 {
		return part{}, false
	}
	if matchesRoute(p.shape, rl.Shape) {
		return p, true
	}
	if hasProvisional(p.shape) {
		return r.fitFolder(seg, rl)
	}
	return part{}, false
}

// Recount sidecars and other sibling extensions against the same stem.
// Protect the single-digit constants used to split sampled directory branches.
func widenSiblingFields(models []*model) {
	type leafInfo struct {
		leaf string
		stem string
	}
	info := make(map[*model]leafInfo, len(models))
	for _, m := range models {
		if len(m.alternatives) > 0 || m.folder != nil {
			continue
		}
		leaf := m.path[len(m.path)-1].Shape
		ext := suffix(leaf)
		if ext == "" {
			ext = lexicalExt(leaf)
		}
		if ext == "" {
			continue
		}
		info[m] = leafInfo{leaf: leaf, stem: strings.TrimSuffix(leaf, ext)}
	}
	isSidecar := func(base, sidecar leafInfo) bool {
		rest, ok := strings.CutPrefix(sidecar.leaf, base.leaf)
		return ok && rest != "" && lexicalExt(sidecar.leaf) == rest
	}
	for changed := true; changed; {
		changed = false
		for m, mi := range info {
			last := len(m.path) - 1
			for sibling, si := range info {
				if si.leaf == mi.leaf || len(sibling.path) != len(m.path) ||
					!slices.Equal(m.path[:last], sibling.path[:last]) || len(m.guards) != len(sibling.guards) {
					continue
				}
				if mi.stem != si.stem && !isSidecar(mi, si) && !isSidecar(si, mi) {
					continue
				}
				for i, g := range sibling.guards {
					if (g.Multiple || sibling.row.Rule.Fixed[i] == "") && m.pinned&(1<<i) == 0 && m.row.Rule.Fixed[i] != "" {
						m.row.Rule.Fixed[i] = ""
						changed = true
					}
				}
			}
		}
	}
}
