// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"strings"
)

type directoryRow struct {
	leafShape string
	// leaf is the rule of the file name, whose shape is leafShape.
	leaf rule
	// ids reports a row learned in the id reading (hasIDCapture).
	ids bool
	// prefix and suffix are the literal text before the first capture of
	// leafShape and after its last, which a name must have to match.
	prefix, suffix string
	index, fields  int
	parts          []part
	matches        int64
	// claim is the index of the row's path in the claims.
	claim int
}

type dirCache struct {
	scopeNames       uint64
	leaf             leafRun
	reader           tokenReader
	lastShape, route string
	// provisional is the provisional captures of lastShape.
	provisional int
	prefix      string
	ready       bool
	fields      int
	rows        []directoryRow
	// segs are the folders of prefix, read once for every rule, and
	// arena holds the parts of the rows that read them.
	segs  []segment
	arena []part

	// claims holds the rules' paths in claimOrder, so that a file two
	// rules match is counted by the first. folders gives each claim's
	// reading of the folders of a directory, which claims of the same
	// folder rules and fixed values share (dirCache.order), and reads
	// holds those of the directory prepared.
	claims  []claim
	folders []int
	reads   []folderRead
	// claimRows holds each claim's directory row as order makes it,
	// before a directory gives it its folders' parts.
	claimRows []directoryRow
}

// folderRead is how the claims of one reading of folders read those of a
// directory: the parts and their values, or ok false where they do not
// match.
type folderRead struct {
	done, ok bool
	parts    []part
	fields   int
}

// order sets the claims of models in claimOrder and the reading of folders
// that each shares with the claims of the same folder rules and the same
// fixed values of their captures.
func (d *dirCache) order(models []*model) {
	predicates := make([]*Predicate, len(models))
	for i, m := range models {
		predicates[i] = m.row.Rule
	}
	d.claims = claimOrder(predicates)
	d.folders = make([]int, len(d.claims))
	reads := map[string]int{}
	for ci, c := range d.claims {
		last := max(len(c.path)-1, 0)
		n := 0
		for _, r := range c.path[:last] {
			n += strings.Count(r.Shape, mark)
		}
		key, _ := json.Marshal(struct {
			Path  []rule
			Fixed []string
		}{c.path[:last], c.fixed[:min(n, len(c.fixed))]})
		i, ok := reads[string(key)]
		if !ok {
			i = len(reads)
			reads[string(key)] = i
		}
		d.folders[ci] = i
	}
	d.reads = make([]folderRead, len(reads))
	d.claimRows = make([]directoryRow, len(d.claims))
	for ci, c := range d.claims {
		if len(c.path) == 0 {
			continue
		}
		leaf := c.path[len(c.path)-1]
		d.claimRows[ci] = directoryRow{index: c.index, claim: ci, leaf: leaf, leafShape: leaf.Shape, ids: hasIDCapture(leaf.Shape), prefix: literalPrefix(leaf.Shape), suffix: literalSuffix(leaf.Shape)}
	}
}

func (d *dirCache) prepare(prefix string, models []*model) {
	d.ready = true
	d.prefix = strings.Clone(prefix)
	clear(d.rows)
	d.rows = d.rows[:0]
	d.fields = 0
	var raw []string
	if prefix != "" {
		raw = strings.Split(d.prefix[:len(d.prefix)-1], "/")
	}
	clear(d.segs)
	d.segs = d.segs[:0]
	clear(d.arena)
	d.arena = d.arena[:0]
	for i, s := range raw {
		d.segs = append(d.segs, folderSegment(s))
		d.fields += len(d.segs[i].scan.values) - countProvisional(d.segs[i].scan.shape)
	}
	if d.claims == nil && len(models) > 0 {
		d.order(models)
	}
	clear(d.reads)
	for ci, c := range d.claims {
		if models[c.index].row.Rule.Folder != nil {
			continue
		}
		last := len(c.path) - 1
		read := &d.reads[d.folders[ci]]
		if !read.done {
			read.done = true
			at := len(d.arena)
			d.arena, read.ok = matchSegments(c.path[:last], models[c.index].row.Rule.Fixed, d.segs, &d.reader, d.arena)
			read.parts = d.arena[at:len(d.arena):len(d.arena)]
			for _, p := range read.parts {
				read.fields += len(p.values)
			}
		}
		if !read.ok {
			continue
		}
		row := d.claimRows[ci]
		row.fields, row.parts = read.fields, read.parts
		d.rows = append(d.rows, row)
	}
}

// lookup is the directory row of the first row of file names that
// accepts k, with the file name as the row reads it, or nil; over reports
// a name that no row accepts with more fields in its scan than a template
// holds. Each row reads the name with the captures of its own folders,
// which may be fewer than their scans hold.
func (d *dirCache) lookup(k string, models []*model, tallies []tally) (row *directoryRow, leaf part, over bool) {
	i := strings.LastIndexByte(k, '/') + 1
	if !d.ready || k[:i] != d.prefix {
		d.flush(models, tallies)
		d.prepare(k[:i], models)
	}
	leaf = d.leaf.scan(k[i:])
	if d.lastShape != leaf.shape {
		d.lastShape = strings.Clone(leaf.shape)
		d.route = routeShape(d.lastShape)
		d.provisional = countProvisional(d.lastShape)
	}
	provisional := d.provisional > 0
	base := segment{name: k[i:], scan: leaf}
	for i := range d.rows {
		r := &d.rows[i]
		rule := models[r.index].row.Rule
		if !r.ids && (!provisional || r.leafShape == d.route) {
			if rule.acceptsLeaf(r.leafShape, d.route, leaf.values, r.fields) {
				return r, leaf, false
			}
			continue
		}
		// A row learned in the id reading, or one that may spell a pinned
		// provisional capture of the scan, takes the name projected on it,
		// where the name has the row's literal ends.
		if !strings.HasPrefix(base.name, r.prefix) || !strings.HasSuffix(base.name, r.suffix) {
			continue
		}
		if p, ok := d.reader.fit(&base, r.leaf); ok && rule.acceptsLeaf(r.leafShape, r.leafShape, p.values, r.fields) {
			return r, p, false
		}
	}
	// A provisional capture, which a rule may spell, need take no place.
	return nil, leaf, d.fields+len(leaf.values)-d.provisional > TemplateMaxFields
}

func (d *dirCache) record(k string, x Example, m Measure, models []*model, tallies []tally, reasons map[string]bool, routes func() *routeMeasures) bool {
	r, leaf, over := d.lookup(k, models, tallies)
	if over {
		reasons["field_limit"] = true
	}
	if r != nil {
		p := models[r.index].row.Rule
		t := &tallies[r.index]
		if t.stats == nil {
			t.stats = make([]fieldCounter, len(p.Fixed))
		}
		t.checkEquality(r.parts, leaf.values, p.Fixed)
		t.countFields([]part{leaf}, r.fields, p.Fixed, d.scopeNames, 1)
		r.observe(t, leaf, m)
		t.examples = example(t.examples, k)
		t.bag.addMatched(x)
		if under := routes(); under != nil {
			under.add(r.index, m)
		}
		return true
	}
	return false
}

// observe counts in t a file that r takes, of measure m: the captures of
// its name, leaf, and where it is the row's first in its directory those
// of the row's folders, which a directory's files share. It reports
// whether it is the first.
func (r *directoryRow) observe(t *tally, leaf part, m Measure) bool {
	first := r.matches == 0
	if first {
		observeFields(t, r.parts, 0)
	}
	r.matches++
	observeFields(t, []part{leaf}, r.fields)
	addM(&t.m, m)
	return first
}

// flush counts each constant directory capture once with its matched path multiplicity.
func (d *dirCache) flush(models []*model, tallies []tally) {
	if tallies == nil {
		// A lookup alone counts nothing.
		return
	}
	for _, row := range d.rows {
		if row.matches > 0 {
			tallies[row.index].countFields(row.parts, 0, models[row.index].row.Rule.Fixed, d.scopeNames, row.matches)
		}
	}
}

// literalPrefix is the literal text of shape before its first capture.
func literalPrefix(shape string) string {
	if i := strings.IndexByte(shape, 0); i >= 0 {
		return shape[:i]
	}
	return shape
}

// literalSuffix is the literal text of shape after its last capture, or
// shape where it ends in a bare mark, which no rule's shape does.
func literalSuffix(shape string) string {
	if i := strings.LastIndexByte(shape, 0); i >= 0 && i+1 < len(shape) {
		return shape[i+2:]
	}
	return shape
}
