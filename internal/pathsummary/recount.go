// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import "strings"

type directoryRow struct {
	leafShape     string
	index, fields int
	parts         []part
	matches       int64
}

type dirCache struct {
	scopeNames       uint64
	leaf             leafRun
	lastShape, route string
	prefix           string
	ready            bool
	fields           int
	rows             []directoryRow

	// claims holds the rules' paths in claimOrder, so that a file two
	// rules match is counted by the first.
	claims []claim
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
	parts := make([]part, len(raw))
	for i, s := range raw {
		parts[i] = scanSegment(s, true)
		if shortHex(s) {
			parts[i] = part{shape: s}
		}
		d.fields += len(parts[i].values)
	}
	if d.claims == nil && len(models) > 0 {
		predicates := make([]*Predicate, len(models))
		for i, m := range models {
			predicates[i] = m.row.Rule
		}
		d.claims = claimOrder(predicates)
	}
	for _, c := range d.claims {
		if models[c.index].row.Rule.Folder != nil {
			continue
		}
		last := len(c.path) - 1
		matched, ok := matchSegments(c.path[:last], models[c.index].row.Rule.Fixed, parts, raw, false)
		if !ok {
			continue
		}
		n := 0
		for _, p := range matched {
			n += len(p.values)
		}
		d.rows = append(d.rows, directoryRow{index: c.index, fields: n, parts: matched, leafShape: c.path[last].Shape})
	}
}

// lookup is the directory row of the first row of file names that
// accepts k, with the scanned file name, or nil; over reports a name with
// more fields than a template holds.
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
	}
	if d.fields+len(leaf.values) > TemplateMaxFields {
		return nil, leaf, true
	}
	for i := range d.rows {
		r := &d.rows[i]
		if models[r.index].row.Rule.acceptsLeaf(r.leafShape, d.route, leaf.values, r.fields) {
			return r, leaf, false
		}
	}
	return nil, leaf, false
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
		if r.matches == 0 {
			observeFields(t, r.parts, 0)
		}
		r.matches++
		observeFields(t, []part{leaf}, r.fields)
		addM(&t.m, m)
		t.examples = example(t.examples, k)
		t.bag.addMatched(x)
		if under := routes(); under != nil {
			under.add(r.index, m)
		}
		return true
	}
	return false
}

// flush counts each constant directory capture once with its matched path multiplicity.
func (d *dirCache) flush(models []*model, tallies []tally) {
	for _, row := range d.rows {
		if row.matches > 0 {
			tallies[row.index].countFields(row.parts, 0, models[row.index].row.Rule.Fixed, d.scopeNames, row.matches)
		}
	}
}
