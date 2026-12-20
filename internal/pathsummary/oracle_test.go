// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

// Exhaustive fixture oracle. Retains source records and every field value.
// It learns directory decisions by repeatedly scanning a cohort of raw paths,
// then classifies each full input against the frozen candidates independently.
import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

type refEntry struct {
	x     Example
	raw   []string
	parts []part
}

type refRule struct {
	kind, text      string
	Width, excluded int
	// widths is the widths of the id captures of text, comma separated.
	widths string
}

func (r refRule) apply(s string, leaf bool) (part, bool) {
	p := scanSegment(s, !leaf)
	if leaf {
		if routeShape(p.shape) == r.text {
			return p, true
		}
		if strings.Contains(r.text, mark+string(rune(idKind))) {
			// A rule learned in the id reading, read here without the
			// production readings (refRead).
			values, ok := refRead(s, r.text, r.widths, false)
			return part{shape: r.text, values: values}, ok
		}
		if hasProvisional(p.shape) {
			return refProject(p, r.text)
		}
		return p, false
	}
	switch r.kind {
	case "hex":
		return part{mark + "s", []string{s}}, len(s) == r.Width && shortHex(s)
	case "Category":
		return part{mark + "w", []string{s}}, classify(s) == r.text && !isDesc(s) && (len(p.values) == 0 || shortHex(s)) && !(shortHex(s) && (r.excluded&(1<<len(s)) != 0 || refScannedShortHex(s)))
	default:
		if strings.Contains(r.text, mark+string(rune(idKind))) {
			// A folder of a group of ids.
			values, ok := refRead(s, r.text, r.widths, true)
			return part{shape: r.text, values: values}, ok
		}
		if shortHex(s) && r.excluded&(1<<len(s)) != 0 {
			return part{}, false
		}
		if shortHex(s) && !refScannedShortHex(s) {
			p = part{shape: s}
		}
		if routeShape(p.shape) == r.text {
			return p, true
		}
		if hasProvisional(p.shape) {
			return refProject(p, r.text)
		}
		return p, false
	}
}

type refRoute struct {
	rules  []refRule
	values [][]string
	row    Row
	keys   []Example
	fixed  []bool
}

func refSummarize(entries []refEntry, rules []refRule, recount bool) *refRoute {
	// A rule whose claims leave every capture with one value has a row
	// with no fields, as production renders it.
	g := &refRoute{rules: rules, row: Row{Fields: []Evidence{}}}
	var previous [][]string
	a := entries[0]
	var b strings.Builder
	for i, p := range a.parts {
		if i > 0 {
			b.WriteByte('/')
		}
		s := p.shape
		for j := range p.values {
			v := make([]string, len(entries))
			for n, e := range entries {
				v[n] = e.parts[i].values[j]
			}
			ordered := slices.Clone(v)
			sort.Slice(v, func(i, j int) bool { return lessValue(v[i], v[j]) })
			g.values = append(g.values, v)
			pos := strings.IndexByte(s, 0)
			prefix := s[:pos]
			b.WriteString(prefix)
			kind := s[pos+1]
			s = s[pos+2:]
			complete := true
			for _, x := range v {
				complete = complete && (len(x) <= TemplateValueBytes || recount && kind == 'n')
			}
			fixed := kind != 'p' && complete && v[0] == v[len(v)-1]
			g.fixed = append(g.fixed, fixed)
			if fixed {
				b.WriteString(v[0])
				continue
			}
			f := Evidence{Position: len(g.row.Fields), Type: types[kind], Complete: complete, Multiple: v[0] != v[len(v)-1], Min: v[0], Max: v[len(v)-1]}
			for _, e := range entries {
				other := e.parts[i].shape
				for h := 0; h < j; h++ {
					other = other[strings.IndexByte(other, 0)+2:]
				}
				f.Type = widen(f.Type, types[other[strings.IndexByte(other, 0)+1]])
			}
			if !complete {
				f.Min = ""
				f.Max = ""
			}
			if f.Type == "SHORT_CODE" {
				codes := slices.Compact(slices.Clone(v))
				if len(codes) <= 4 {
					f.Codes = strings.Join(codes, ",")
				}
			}
			if kind == 'p' {
				name := strings.TrimSuffix(prefix, "=")
				f.Name = &name
			}
			if recount && f.Multiple {
				for i, values := range previous {
					if slices.Equal(values, ordered) {
						f.SameAsField = i + 1
						break
					}
				}
			}
			previous = append(previous, ordered)
			f.Statistics = referenceStats(v, f)
			g.row.Fields = append(g.row.Fields, f)
			fmt.Fprintf(&b, "{%d}", len(g.row.Fields))
		}
		b.WriteString(s)
	}
	g.row.Template = b.String()
	for _, e := range entries {
		g.keys = append(g.keys, e.x)
		g.row.Measure.Count++
		g.row.Measure.Size += e.x.Size
		g.row.Examples = append(g.row.Examples, e.x.Key)
	}
	slices.Sort(g.row.Examples)
	g.row.Examples = slices.Compact(g.row.Examples)
	g.row.Examples = g.row.Examples[:min(3, len(g.row.Examples))]
	return g
}

func refLearn(rows []refEntry, fanout int) []*refRoute {
	var routes []*refRoute
	var walk func([]refEntry, []refRule, int)
	walk = func(rows []refEntry, path []refRule, depth int) {
		leaves := map[string][]refEntry{}
		names := map[string]int{}
		for _, e := range rows {
			p := e.parts[depth]
			if depth == len(e.parts)-1 {
				key := routeShape(p.shape)
				leaves[key] = append(leaves[key], e)
			} else if len(p.values) == 0 {
				names[p.shape]++
			}
		}
		for _, cohort := range leaves {
			// Derive guards from every sibling at this literal stem.
			open := make([]bool, len(cohort[0].parts[depth].values))
			upperOnly := make([]bool, len(open))
			for j := range open {
				counts := map[string]int{}
				upperCounts := map[string]int{}
				upperFiles, otherFiles := 0, 0
				parents := map[string]map[string]bool{}
				ones := map[string]bool{}
				prefixCounters := map[string]map[string]bool{}
				for _, e := range cohort {
					p := e.parts[depth]
					k := strings.Split(p.shape, mark)[j+1][0]
					if strings.ContainsRune("nyDh", rune(k)) {
						open[j] = true
					}
					if k == prefixCode && j+1 < len(p.values) {
						if prefixCounters[p.values[j]] == nil {
							prefixCounters[p.values[j]] = map[string]bool{}
						}
						prefixCounters[p.values[j]][p.values[j+1]] = true
					}
					// Three one-digit values at a place make it vary.
					if k == 'i' || k == oneDigit {
						ones[p.values[j]] = true
						open[j] = open[j] || len(ones) >= 3
					}
					v := p.values[j]
					switch {
					case k == upperCode:
						counts[v]++
						upperCounts[v]++
						parent := strings.Join(e.raw[:depth], "/")
						if parents[parent] == nil {
							parents[parent] = map[string]bool{}
						}
						parents[parent][v] = true
					case k == 'e':
						counts[v]++
						if uppercase(v) {
							upperFiles++
							if len(v) == 3 {
								upperCounts[v]++
							}
						} else {
							otherFiles++
						}
						parent := strings.Join(e.raw[:depth], "/")
						if parents[parent] == nil {
							parents[parent] = map[string]bool{}
						}
						parents[parent][v] = true
					case k == 'i' && strings.HasSuffix(p.shape, mark+"i"+suffix(e.raw[depth])) && j == len(p.values)-1:
						counts[v]++
						parent := strings.Join(e.raw[:depth], "/")
						if parents[parent] == nil {
							parents[parent] = map[string]bool{}
						}
						parents[parent][v] = true
					}
				}
				if len(prefixCounters) >= 2 {
					qual2, qual4 := 0, 0
					for _, counters := range prefixCounters {
						if len(counters) >= 2 {
							qual2++
						}
						if len(counters) >= pairEvidenceMin {
							qual4++
						}
					}
					open[j] = open[j] || qual2 >= 3 || qual4 >= 2
				}
				firstKind := strings.Split(cohort[0].parts[depth].shape, mark)[j+1][0]
				upperOpen := false
				if (firstKind == upperCode || firstKind == 'e') && (otherFiles == 0 || upperFiles >= 4*otherFiles) {
					rep := 0
					for _, n := range upperCounts {
						if n >= 2 {
							rep++
						}
					}
					upperOpen = len(upperCounts) >= 6 || len(upperCounts) >= 3 && rep >= 2
				}
				enumOpen := false
				if fanout == 2 && len(counts) >= 2 {
					allRepeated := true
					if len(parents) == 1 {
						for _, n := range counts {
							switch firstKind {
							case upperCode:
								allRepeated = allRepeated && n >= pairEvidenceMin
							case 'i':
								allRepeated = allRepeated && (n >= 2 || len(counts) >= 3)
							default:
								allRepeated = allRepeated && n >= 2
							}
						}
					}
					for _, values := range parents {
						allRepeated = allRepeated && len(values) == len(counts)
					}
					enumOpen = allRepeated
				}
				if enumOpen {
					open[j] = true
				}
				if upperOpen && !open[j] {
					open[j] = true
					upperOnly[j] = true
				}
			}
			hasAnchor := false
			for j := range open {
				k := strings.Split(cohort[0].parts[depth].shape, mark)[j+1][0]
				switch k {
				case upperCode, 'e', prefixCode:
				case 'i', oneDigit:
					if open[j] {
						hasAnchor = true
					}
				default:
					hasAnchor = true
				}
			}
			if !hasAnchor {
				for j := range open {
					k := strings.Split(cohort[0].parts[depth].shape, mark)[j+1][0]
					if k == upperCode || (k == 'e' && upperOnly[j]) {
						open[j] = false
					}
				}
			}
			byGuard := map[string][]refEntry{}
			for _, e := range cohort {
				var parts []string
				p := e.parts[depth]
				for j, v := range p.values {
					k := strings.Split(p.shape, mark)[j+1][0]
					if !open[j] && (k == 'e' || k == 'i' || provisionalKind(k)) {
						parts = append(parts, fmt.Sprintf("%d=%s", j, v))
					}
				}
				key := strings.Join(parts, "/")
				byGuard[key] = append(byGuard[key], e)
			}
			for _, es := range byGuard {
				samplePart := es[0].parts[depth]
				var sb strings.Builder
				rest := samplePart.shape
				for j, c := range captures(samplePart.shape) {
					sb.WriteString(c.literal)
					rest = c.rest
					if !open[j] && provisionalKind(c.kind) {
						sb.WriteString(samplePart.values[j])
					} else {
						sb.WriteByte(0)
						sb.WriteByte(routeKind(c.kind))
					}
				}
				sb.WriteString(rest)
				ruleShape := sb.String()
				projected := make([]refEntry, len(es))
				for idx, e := range es {
					e.parts = slices.Clone(e.parts)
					if hasProvisional(e.parts[depth].shape) && routeShape(e.parts[depth].shape) != ruleShape {
						p, ok := refProject(e.parts[depth], ruleShape)
						if !ok {
							panic("oracle leaf projection failed: " + e.raw[depth])
						}
						e.parts[depth] = p
					}
					projected[idx] = e
				}
				g := refSummarize(projected, append(slices.Clone(path), refRule{text: ruleShape}), false)
				if len(g.row.Fields) > 0 && len(g.values) <= TemplateMaxFields {
					routes = append(routes, g)
				}
			}
		}
		buckets := map[string]int{}
		singles := map[string]bool{}
		var widths, alpha, counters [5]int
		for s := range names {
			if shortHex(s) {
				widths[len(s)]++
				if !digits(s) {
					alpha[len(s)]++
					if refLetterThenDigits(s) {
						counters[len(s)]++
					}
				}
			}
		}
		mask := 0
		for w, n := range widths {
			if alpha[w] > counters[w] && (n >= 4 || w >= 2 && n > alpha[w]) {
				mask |= 1 << w
			}
		}
		for s, count := range names {
			if isDesc(s) ||
				shortHex(s) && (mask&(1<<len(s)) != 0 || refScannedShortHex(s)) {
				continue
			}
			buckets[classify(s)]++
			if count == 1 {
				singles[classify(s)] = true
			}
		}

		type branch struct {
			rule      refRule
			constants string
		}
		wide := map[string]map[int]bool{}
		ones := map[string]map[int]map[string]bool{}
		// forms: by place, the relative shapes under one-digit folders and
		// the digits whose folders hold each.
		forms := map[string]map[int]map[string]map[string]bool{}
		dirPrefixes := map[string]map[int]map[string]map[string]bool{}
		seenDirs := map[string]bool{}
		for _, e := range rows {
			if depth+1 == len(e.parts) {
				continue
			}
			name := e.raw[depth]
			if !seenDirs[name] {
				seenDirs[name] = true
				dp := folderSegment(name).scan
				droute := routeShape(dp.shape)
				for i, c := range captures(dp.shape) {
					if c.kind == prefixCode && i+1 < len(dp.values) {
						if dirPrefixes[droute] == nil {
							dirPrefixes[droute] = map[int]map[string]map[string]bool{}
						}
						if dirPrefixes[droute][i] == nil {
							dirPrefixes[droute][i] = map[string]map[string]bool{}
						}
						if dirPrefixes[droute][i][dp.values[i]] == nil {
							dirPrefixes[droute][i][dp.values[i]] = map[string]bool{}
						}
						dirPrefixes[droute][i][dp.values[i]][dp.values[i+1]] = true
					}
				}
			}
			if !numericDirectory(name) {
				continue
			}
			p := scanSegment(name, true)
			shape := routeShape(p.shape)
			if wide[shape] == nil {
				wide[shape] = map[int]bool{}
				ones[shape] = map[int]map[string]bool{}
				forms[shape] = map[int]map[string]map[string]bool{}
			}
			var below []string
			for k := depth + 1; k < len(e.raw); k++ {
				below = append(below, routeShape(refLiteralOnes(scanSegment(e.raw[k], k+1 < len(e.raw)))))
			}
			tail := strings.Join(below, "/")
			for i, v := range p.values {
				if len(v) > 1 {
					wide[shape][i] = true
					continue
				}
				if ones[shape][i] == nil {
					ones[shape][i] = map[string]bool{}
					forms[shape][i] = map[string]map[string]bool{}
				}
				ones[shape][i][v] = true
				if forms[shape][i][tail] == nil {
					forms[shape][i][tail] = map[string]bool{}
				}
				forms[shape][i][tail][v] = true
			}
		}
		openDirPrefix := map[string]map[int]bool{}
		for droute, places := range dirPrefixes {
			for i, byPref := range places {
				qual2, qual4 := 0, 0
				for _, cs := range byPref {
					if len(cs) >= 2 {
						qual2++
					}
					if len(cs) >= pairEvidenceMin {
						qual4++
					}
				}
				if qual2 >= 3 || qual4 >= 2 {
					if openDirPrefix[droute] == nil {
						openDirPrefix[droute] = map[int]bool{}
					}
					openDirPrefix[droute][i] = true
				}
			}
		}
		// Three one-digit folders at a place make it vary where three of
		// them hold one relative shape.
		for shape, places := range ones {
			for i, values := range places {
				if len(values) < 3 {
					continue
				}
				for _, digits := range forms[shape][i] {
					if len(digits) >= 3 {
						wide[shape][i] = true
					}
				}
			}
		}
		bins := map[branch][]refEntry{}
		for _, e := range rows {
			if len(e.parts) == depth+1 {
				continue
			}
			s := e.raw[depth]
			p := e.parts[depth]
			rawRoute := routeShape(p.shape)
			r := refRule{text: rawRoute, excluded: mask}
			if len(p.values) == 0 {
				switch {
				case shortHex(s) && mask&(1<<len(s)) != 0:
					r = refRule{kind: "hex", Width: len(s)}
				case shortHex(s) && refScannedShortHex(s):
					rawRoute = routeShape(scanSegment(s, true).shape)
					r.text = rawRoute
				case (buckets[classify(s)] > TemplateFanoutK || !singles[classify(s)] && buckets[classify(s)] > fanout) && !isDesc(s):
					r = refRule{kind: "Category", text: classify(s), excluded: mask}
				}
			} else if hasProvisional(p.shape) {
				var sb strings.Builder
				rest := p.shape
				for i, c := range captures(p.shape) {
					sb.WriteString(c.literal)
					rest = c.rest
					if c.kind == prefixCode && !openDirPrefix[rawRoute][i] {
						sb.WriteString(p.values[i])
					} else {
						sb.WriteByte(0)
						sb.WriteByte(routeKind(c.kind))
					}
				}
				sb.WriteString(rest)
				r.text = sb.String()
			}
			if v, ok := r.apply(s, false); ok {
				e.parts = slices.Clone(e.parts)
				e.parts[depth] = v
			} else {
				panic("oracle route rejected training key " + s)
			}
			key := branch{rule: r}
			if indices, ok := wide[rawRoute]; ok && r.kind == "" && numericDirectory(s) {
				scan := p
				if len(scan.values) == 0 {
					scan = scanSegment(s, true)
				}
				kept := 0
				for i, c := range captures(scan.shape) {
					if c.kind == prefixCode && !openDirPrefix[rawRoute][i] {
						continue
					}
					v := e.parts[depth].values[kept]
					if len(v) == 1 && digit(v[0]) && !indices[i] {
						key.constants += v
					}
					kept++
				}
			}
			bins[key] = append(bins[key], e)
		}
		for r, es := range bins {
			walk(es, append(path, r.rule), depth+1)
		}
	}
	if len(rows) > 0 {
		walk(rows, nil, 0)
	}
	return routes
}

func refInput(in []Example) []refEntry {
	var rows []refEntry
	for _, x := range in {
		if _, ok := eligible(x.Key, x.Size); !ok {
			continue
		}
		raw := strings.Split(x.Key, "/")
		ps := make([]part, len(raw))
		for i, s := range raw {
			dir := i < len(raw)-1
			ps[i] = scanSegment(s, dir)
			if dir && shortHex(s) {
				ps[i] = part{shape: s}
			}
		}
		rows = append(rows, refEntry{x, raw, ps})
	}
	return rows
}

func refGroup(routes []*refRoute, by rankOrder) []Row {
	byTitle := map[string]Row{}
	for _, g := range routes {
		r := g.row
		if prev, ok := byTitle[r.Template]; ok {
			prev.Measure.Count += r.Measure.Count
			prev.Measure.Size += r.Measure.Size
			prev.Examples = append(prev.Examples, r.Examples...)
			slices.Sort(prev.Examples)
			prev.Examples = slices.Compact(prev.Examples)
			prev.Examples = prev.Examples[:min(3, len(prev.Examples))]
			for j, f := range r.Fields {
				prev.Fields[j] = join(prev.Fields[j], f)
			}
			byTitle[r.Template] = prev
		} else {
			r.Examples = slices.Clone(r.Examples)
			r.Fields = slices.Clone(r.Fields)
			byTitle[r.Template] = r
		}
	}
	var out []Row
	for _, r := range byTitle {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if by == rankByCountThenBytes && a.Measure.Count != b.Measure.Count {
			return a.Measure.Count > b.Measure.Count
		}
		if (by == rankByCountThenBytes || by == rankByBytes) && a.Measure.Size != b.Measure.Size {
			return a.Measure.Size > b.Measure.Size
		}
		return a.Template < b.Template
	})
	return out
}

func referenceSelect(rows []Row, by rankOrder, limit, reserve int, total independentCount, in []Example, routes []*refRoute) []Row {
	if len(rows) <= limit {
		numberGroups(rows)
		return rows
	}
	if by == rankByCountThenBytes {
		tail := rows[limit-reserve:]
		sort.Slice(tail, func(i, j int) bool {
			if limit == TemplateMaxRows {
				score := func(m Measure) float64 {
					if total.size == 0 {
						return float64(m.Count)
					}
					return float64(m.Count)/float64(total.count) + float64(m.Size)/float64(total.size)
				}
				if a, b := score(tail[i].Measure), score(tail[j].Measure); a != b {
					return a > b
				}
				if tail[i].Measure.Count != tail[j].Measure.Count {
					return tail[i].Measure.Count > tail[j].Measure.Count
				}
			}
			if tail[i].Measure.Size != tail[j].Measure.Size {
				return tail[i].Measure.Size > tail[j].Measure.Size
			}
			return tail[i].Template < tail[j].Template
		})
	}
	if limit == TemplateMaxRows {
		groups := TableGroups(rows)
		indexes := make([]int, len(rows))
		byTitle := map[string]int{}
		for i, r := range rows {
			indexes[i] = i
			byTitle[r.Template] = i
		}
		branches := map[string]*branchTally{}
		measure := Measure{Count: total.count, Size: total.size}
		for _, x := range in {
			d, _, ok := strings.Cut(x.Key, "/")
			if ok {
				if branches[d] == nil {
					branches[d] = new(branchTally)
				}
				branches[d].total.Size += x.Size
			}
		}
		for _, route := range routes {
			for _, x := range route.keys {
				if d, _, ok := strings.Cut(x.Key, "/"); ok {
					branches[d].matched.add(byTitle[route.row.Template], Measure{Size: x.Size})
				}
			}
		}
		groupOf := make([]int, len(rows))
		for i := range groupOf {
			groupOf[i] = -1
		}
		selected := selectGroups(groups, rows, indexes, branches, measure)
		for g, group := range selected {
			for _, i := range group {
				groupOf[i] = g
			}
		}
		groupNum := make([]int, len(selected))
		nextGroup := 0
		var result []Row
		for i, row := range rows {
			g := groupOf[i]
			if g < 0 {
				continue
			}
			if groupNum[g] == 0 {
				nextGroup++
				groupNum[g] = nextGroup
			}
			row.Group = groupNum[g]
			result = append(result, row)
		}
		return result
	}
	out := rows[:limit]
	numberGroups(out)
	return out
}

func refOrderingKey(g *refRoute) string {
	var path []SegmentRule
	for _, r := range g.rules {
		s := SegmentRule{Shape: r.text}
		switch r.kind {
		case "hex":
			s.Shape = mark + "s"
			s.Width = r.Width
		case "Category":
			s.Shape = mark + "w"
			s.Category = r.text
			s.HexMask = r.excluded
		default:
			if refShortHexRoute(s.Shape) {
				s.HexMask = r.excluded
			}
		}
		path = append(path, s)
	}
	data, _ := json.Marshal(path)
	return string(data)
}

func refCompatible(a, b *refRoute) bool {
	if len(a.rules) != len(b.rules) || !slices.Equal(a.fixed, b.fixed) {
		return false
	}
	for i, fixed := range a.fixed {
		if fixed && a.values[i][0] != b.values[i][0] {
			return false
		}
	}
	for i, r := range a.rules {
		captures := func(r refRule) int {
			if r.kind != "" {
				return 1
			}
			return strings.Count(r.text, mark)
		}
		if captures(r) != captures(b.rules[i]) {
			return false
		}
	}
	for i, f := range a.row.Fields {
		if !reflect.DeepEqual(f.Name, b.row.Fields[i].Name) {
			return false
		}
	}
	return true
}

func reference(t *testing.T, in []Example, rank rankOrder) ([]Row, int, Measure, map[string]bool) {
	t.Helper()
	var total independentCount
	for _, x := range in {
		total.add(x)
	}
	all := refInput(in)
	sample := slices.Clone(all)
	{
		hashes := make(map[string][32]byte, len(all))
		for _, r := range all {
			hashes[r.x.Key] = sha256.Sum256([]byte(r.x.Key))
		}
		priority := func(a, b refEntry) int {
			x, y := hashes[a.x.Key], hashes[b.x.Key]
			if c := slices.Compare(x[:], y[:]); c != 0 {
				return c
			}
			return strings.Compare(a.x.Key, b.x.Key)
		}
		slices.SortFunc(sample, priority)
		sample = sample[:min(len(sample), InferenceSampleK)]
		if len(sample) < len(all) {
			big := slices.Clone(all)
			slices.SortFunc(big, func(a, b refEntry) int {
				if a.x.Size > b.x.Size {
					return -1
				}
				if a.x.Size < b.x.Size {
					return 1
				}
				return priority(a, b)
			})
			big = big[:min(32, len(big))]
			for _, r := range big {
				i := slices.IndexFunc(sample, func(e refEntry) bool { return e.x == r.x })
				if i >= 0 {
					sample = slices.Delete(sample, i, i+1)
				}
			}
			sample = append(slices.Clone(big), sample[:min(len(sample), InferenceSampleK-len(big))]...)
		}

	}
	fanout := TemplateFanoutK
	if len(sample) == len(all) {
		fanout = 2
	}
	routes := refLearn(sample, fanout)
	// Independently shortlist the best family per title in both rankings.
	byTitle := map[string][]*refRoute{}
	for _, g := range routes {
		byTitle[g.row.Template] = append(byTitle[g.row.Template], g)
	}
	distinct := len(byTitle)
	ranked := func(bytesFirst bool) []*refRoute {
		items := slices.Clone(routes)
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if !bytesFirst && a.row.Measure.Count != b.row.Measure.Count {
				return a.row.Measure.Count > b.row.Measure.Count
			}
			if a.row.Measure.Size != b.row.Measure.Size {
				return a.row.Measure.Size > b.row.Measure.Size
			}
			if a.row.Template != b.row.Template {
				return a.row.Template < b.row.Template
			}
			return refOrderingKey(a) < refOrderingKey(b)
		})
		seen := map[string]bool{}
		return slices.DeleteFunc(items, func(g *refRoute) bool {
			title := g.row.Template
			duplicate := seen[title]
			seen[title] = true
			return duplicate
		})
	}
	chosen := ranked(false)
	if len(chosen) >= FrozenRouteLimit {
		chosen = chosen[:FrozenRouteLimit-12]
		for _, g := range ranked(true) {
			if !slices.ContainsFunc(chosen, func(old *refRoute) bool { return old.row.Template == g.row.Template }) {
				chosen = append(chosen, g)
			}
			if len(chosen) == FrozenRouteLimit {
				break
			}
		}
	}
	owner := map[*refRoute]*refRoute{}
	routes = nil
	for _, g := range chosen {
		for _, other := range byTitle[g.row.Template] {
			if g != other && (len(byTitle[g.row.Template]) > FrozenRouteLimit || !refCompatible(g, other)) {
				continue
			}
			owner[other] = g
			routes = append(routes, other)
		}
	}
	for _, g := range routes {
		last := len(g.rules) - 1
		if len(byTitle[g.row.Template]) != 1 {
			continue
		}
		for _, base := range chosen {
			if len(byTitle[base.row.Template]) != 1 || len(base.rules) != len(g.rules) || !slices.Equal(g.rules[:last], base.rules[:last]) {
				continue
			}
			stem := func(name string) string {
				for _, side := range []string{".bai", ".bas", ".tbi", ".crai"} {
					name = strings.TrimSuffix(name, side)
				}
				ext := suffix(name)
				if ext == "" {
					return ""
				}
				return strings.TrimSuffix(name, ext)
			}
			name, other := g.rules[last].text, base.rules[last].text
			if name == other || stem(name) == "" || stem(name) != stem(other) || len(g.values) != len(base.values) {
				continue
			}
			for i, values := range base.values {
				if values[0] != values[len(values)-1] {
					g.fixed[i] = false
				}
			}
		}
	}
	// A record belongs to the first fitting route with the fewest free
	// captures, then the most pinned ones, then the least ordering key,
	// then the least pinned values in capture order.
	sort.SliceStable(routes, func(i, j int) bool {
		count := func(g *refRoute, fixed bool) int {
			n := 0
			for _, f := range g.fixed {
				if f == fixed {
					n++
				}
			}
			return n
		}
		a, b := routes[i], routes[j]
		if x, y := count(a, false), count(b, false); x != y {
			return x < y
		}
		if x, y := count(a, true), count(b, true); x != y {
			return x > y
		}
		if x, y := refOrderingKey(a), refOrderingKey(b); x != y {
			return x < y
		}
		pins := func(g *refRoute) []string {
			v := make([]string, len(g.fixed))
			for i, f := range g.fixed {
				if f {
					v[i] = g.values[i][0]
				}
			}
			return v
		}
		return slices.Compare(pins(a), pins(b)) < 0
	})
	var rows []Row
	{
		hits := map[*refRoute][]refEntry{}
		for _, e := range all {
			for _, g := range routes {
				if len(g.rules) != len(e.parts) {
					continue
				}
				idx := 0
				fits := true
				ps := make([]part, len(e.parts))
				for i, r := range g.rules {
					p, ok := r.apply(e.raw[i], i+1 == len(e.parts))
					if !ok {
						fits = false
						break
					}
					ps[i] = p
					for _, v := range p.values {
						if g.fixed[idx] && g.values[idx][0] != v {
							fits = false
							break
						}
						idx++
					}
					if !fits {
						break
					}
				}
				if fits {
					primary := owner[g]
					hits[primary] = append(hits[primary], refEntry{e.x, e.raw, ps})
					break
				}
			}
		}
		routes = nil
		for g, es := range hits {
			routes = append(routes, refSummarize(es, g.rules, true))
		}
		rows = refGroup(routes, rank)
		rows = referenceSelect(rows, rank, TemplateMaxRows, 3, total, in, routes)
	}
	kept := map[string]bool{}
	for _, r := range rows {
		kept[r.Template] = true
	}
	covered := map[string]bool{}
	for _, g := range routes {
		if kept[g.row.Template] {
			for _, x := range g.keys {
				covered[x.Key] = true
			}
		}
	}
	var loose independentCount
	for _, x := range in {
		if !covered[x.Key] {
			loose.add(x)
		}
	}
	return rows, distinct, Measure{Count: loose.count, Size: loose.size}, covered
}

func fromRows(in []Example) Scan {
	return func(add func(string, int64) error) error {
		for _, x := range in {
			if err := add(x.Key, x.Size); err != nil {
				return err
			}
		}
		return nil
	}
}

func verifyOracle(t *testing.T, in []Example) {
	t.Helper()
	const rank = rankByCountThenBytes
	want, d, loose, assigned := reference(t, in, rank)
	got, err := Compute(context.Background(), fromRows(in))
	if err != nil {
		t.Fatal(err)
	}
	checkReferenceSidebars(t, in, assigned, got, rank)
	if err := got.AuditBucket(fromRows(in)); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(got.Top) || d != got.Distinct || loose != got.Outside.Measure {
		t.Fatalf("C want %d/%d %+v got %d/%d %+v", len(want), d, loose, len(got.Top), got.Distinct, got.Outside.Measure)
	}
	for i := range want {
		actual := got.Top[i]

		actual.Rule = nil // Membership is checked independently above.
		if !reflect.DeepEqual(want[i], actual) {
			t.Fatalf("C row %d\nwant %+v\ngot  %+v", i, want[i], got.Top[i])
		}
	}
}

func fixture() []Example {
	var a []Example
	for i := range 75 {
		a = append(a, Example{Key: fmt.Sprintf("runs/run-%03d/checkpoints/x86_64-step-%05d.tar.gz", i, i*10), Size: int64(i + 1)}, Example{Key: fmt.Sprintf("part/year=2024/month=%02d/x-%04d.snappy.parquet", i%12+1, i), Size: int64(i * i)}, Example{Key: fmt.Sprintf("tenants/org-%c%c/out/%02x/file.dat", 'a'+rune(i/26), 'a'+rune(i%26), i), Size: int64(i)})
	}
	for i, s := range []string{"README.md", "runs/run-042/manifest.json", "a//b/./name 旅-001.jpg", "a//b/./name 旅-002.jpg", "bad\x00file", "bad\xff", "marker/", "nonzero/", "literal{1}", "weird\nname", "weird\tname", strings.Repeat("z", 1025), strings.Repeat("d/", 33) + "x"} {
		n := int64(i + 1)
		if s == "marker/" {
			n = 0
		}
		a = append(a, Example{Key: s, Size: n})
	}
	return a
}

func TestReference(t *testing.T) {
	verifyOracle(t, fixture())
	var many []Example
	for i := range 9000 {
		many = append(many, Example{Key: fmt.Sprintf("group/%s/step-%05d.bin", strconv.Itoa(10+i%30), i), Size: int64(i % 819)})
	}
	many = append(many, Example{Key: "dump.tar", Size: 1 << 50})
	verifyOracle(t, many)
}

func checkReferenceSidebars(t *testing.T, in []Example, assigned map[string]bool, r Summary, rank rankOrder) {
	t.Helper()
	var loose []Example

	var total, covered, descriptors Measure
	var unnamed int64
	desc := map[string][]Example{}
	folders := map[string][]Example{}
	type refLargest struct {
		fullKey string
		example Example
	}
	var all []refLargest
	for _, x := range in {
		total.Count++
		total.Size += x.Size
		if assigned[x.Key] {
			covered.Count++
			covered.Size += x.Size
		}
		if d, _, ok := strings.Cut(x.Key, "/"); ok && len(d) <= TemplateKeyBytes && utf8.ValidString(d) {
			folders[d] = append(folders[d], x)
		}
		why, _ := eligible(x.Key, x.Size)
		if why == "unnamed" || len(x.Key) > TemplateKeyBytes {
			all = append(all, refLargest{
				fullKey: x.Key,
				example: Example{Size: x.Size, omitted: sha256.Sum256([]byte(x.Key))},
			})
		}
		if why == "unnamed" {
			unnamed++
			continue
		}
		if len(x.Key) > TemplateKeyBytes {
			continue
		}
		all = append(all, refLargest{fullKey: x.Key, example: x})
		if !assigned[x.Key] {
			loose = append(loose, x)
		}
		if isDesc(x.Key) {
			descriptors.Count++
			descriptors.Size += x.Size
			n := x.Key[strings.LastIndexByte(x.Key, '/')+1:]
			desc[n] = append(desc[n], x)
		}
	}
	top := func(a []Example, n int, cmp func(Example, Example) int) []Example {
		a = slices.Clone(a)
		slices.SortFunc(a, cmp)
		a = slices.CompactFunc(a, func(a, b Example) bool { return a.Key == b.Key && a.omitted == b.omitted })
		return a[:min(n, len(a))]
	}
	slices.SortFunc(all, func(a, b refLargest) int {
		if a.example.Size != b.example.Size {
			if a.example.Size > b.example.Size {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.fullKey, b.fullKey); c != 0 {
			return c
		}
		return slices.Compare(a.example.omitted[:], b.example.omitted[:])
	})
	all = slices.CompactFunc(all, func(a, b refLargest) bool {
		return a.fullKey == b.fullKey && a.example.omitted == b.example.omitted
	})
	largest := make([]Example, 0, min(4, len(all)))
	for _, x := range all[:min(4, len(all))] {
		largest = append(largest, x.example)
	}

	sample := slices.Clone(top(loose, 4, byDepth))
	for _, x := range top(loose, 4, bySize) {
		if !slices.Contains(sample, x) {
			sample = append(sample, x)
		}
	}
	if !slices.Equal(sample, r.Outside.Sample) || !slices.Equal(largest, r.Largest) || r.Outside.Unnamed != unnamed || total != r.Total || descriptors != r.Descriptors {
		t.Fatal("oracle loose samples, descriptors, largest files or totals disagree", r)
	}
	group := func(m map[string][]Example, kind string) []NamedMeasure {
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := []NamedMeasure{}
		limit := DescriptorCap
		if kind == "folder" {
			limit = folderCap
		}
		for _, k := range keys[:min(limit, len(keys))] {
			v := NamedMeasure{Name: k, Kind: kind, Nearest: k}
			if kind == "descriptor" {
				v.Nearest = top(m[k], 1, byDepth)[0].Key
			}
			for _, x := range m[k] {
				v.Measure.Count++
				v.Measure.Size += x.Size
			}
			out = append(out, v)
		}
		if kind == "folder" {
			sort.Slice(out, func(i, j int) bool {
				return rankedBefore(out[i].Measure, out[j].Measure, out[i].Name, out[j].Name, rank)
			})
		}
		if kind == "folder" {
			return out
		}
		return out[:min(8, len(out))]
	}
	if !reflect.DeepEqual(group(desc, "descriptor"), r.DescriptorFiles) || !reflect.DeepEqual(group(folders, "folder"), r.Folders) {
		t.Fatal("oracle descriptor or immediate folder rows disagree")
	}
	if total.Count > 0 && float64(covered.Count)/float64(total.Count) != r.Covered.Count || total.Size > 0 && float64(covered.Size)/float64(total.Size) != r.Covered.Size || r.Abstain != (total.Count == 0 || 2*(covered.Count-int64(len(r.Top))) < total.Count || float64(covered.Size) < float64(total.Size)*0.25) {
		t.Fatal("oracle coverage disagrees")
	}
}

func TestSnapshotOracles(t *testing.T) {
	for _, path := range []string{"eval/release.tsv", "eval/1000G_2504_high_coverage.tsv", "eval/revised/bids.tsv", "eval/revised/cmip6.tsv"} {
		t.Run(path, func(t *testing.T) {
			f, e := os.Open(path)
			if os.IsNotExist(e) {
				t.Skip("frozen TSV missing")
			}
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			var in []Example
			for sc.Scan() {
				s, k, _ := strings.Cut(sc.Text(), "\t")
				n, e := strconv.ParseInt(s, 10, 64)
				if e != nil {
					t.Fatal(e)
				}
				in = append(in, Example{Key: k, Size: n})
			}
			if e := sc.Err(); e != nil {
				t.Fatal(e)
			}
			verifyOracle(t, in)
		})
	}
}

func referenceStats(values []string, f Evidence) *FieldStatistics {
	counts := map[string]int64{}
	ints := map[string]bool{}
	width := len(values[0])
	timestamp := true
	for _, v := range values {
		counts[v]++
		if len(v) != width {
			width = 0
		}
		if _, err := time.Parse("20060102150405", v); err != nil {
			timestamp = false
		}
		n, ok := new(big.Int).SetString(v, 10)
		if ok {
			ints[n.String()] = true
		}
	}
	r := &FieldStatistics{Width: width, Timestamp: timestamp && f.Type == "COUNTER"}
	if len(counts) > distinctCap {
		r.MoreThan = distinctCap
	} else {
		r.Distinct = len(counts)
		for v, n := range counts {
			r.Top = append(r.Top, ValueFrequency{v, n})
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
	if f.Complete && (f.Type == "YEAR" || f.Type == "COUNTER" || f.Type == "DATE_COMPACT") {
		lo, _ := new(big.Int).SetString(f.Min, 10)
		hi, _ := new(big.Int).SetString(f.Max, 10)
		span := new(big.Int).Sub(hi, lo)
		r.IntegerSpan = json.Number(new(big.Int).Add(span, big.NewInt(1)).String())
		r.Range = "incomplete"
		if span.Cmp(big.NewInt(int64(len(ints)-1))) == 0 {
			r.Range = "complete"
		}
		// Every number of the range that no value is, a number spelled
		// two ways being one.
		missing := new(big.Int).Sub(span, big.NewInt(int64(len(ints)-1))).Int64()
		r.Missing = &missing
	}
	return r
}

// refRead reads file name s, or with dir folder name s, against a rule's
// shape as a pattern, independently of the production readings: an id
// place ('k') is a whole run of letters and digits, of a name that is no
// hidden file or descriptor, that the scanner does not keep whole as a
// year, a compact date or a hex id (refKept), which in a folder name it
// does only where the run is the whole name; a number place ('q') is
// ASCII digits; any other place is a text that the scanner reads whole as
// one capture of its kind; literal text is itself. It returns the values
// in order.
func refRead(s, shape, widths string, dir bool) ([]string, bool) {
	if strings.Contains(shape, mark+string(rune(idKind))) && (strings.HasPrefix(s, ".") || isDesc(s)) {
		return nil, false
	}
	var b strings.Builder
	var kinds []byte
	b.WriteString("^")
	for i := 0; i < len(shape); {
		if shape[i] != 0 {
			j := strings.IndexByte(shape[i:], 0)
			if j < 0 {
				j = len(shape) - i
			}
			b.WriteString(regexp.QuoteMeta(shape[i : i+j]))
			i += j
			continue
		}
		kind := shape[i+1]
		kinds = append(kinds, kind)
		switch kind {
		case 'k':
			b.WriteString(`([\p{L}\p{M}0-9]+)`)
		case 'q':
			b.WriteString(`([0-9]+)`)
		default:
			b.WriteString(`(.+?)`)
		}
		i += 2
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, false
	}
	m := re.FindStringSubmatchIndex(s)
	if m == nil {
		return nil, false
	}
	isLetter := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsMark(r) }
	before := func(at int) rune {
		if at == 0 {
			return ' '
		}
		r, _ := utf8.DecodeLastRuneInString(s[:at])
		return r
	}
	after := func(at int) rune {
		if at == len(s) {
			return ' '
		}
		r, _ := utf8.DecodeRuneInString(s[at:])
		return r
	}
	var values []string
	for g, kind := range kinds {
		lo, hi := m[2+2*g], m[3+2*g]
		v := s[lo:hi]
		switch kind {
		case 'k':
			kept := refKept(v)
			if dir {
				kept = lo == 0 && hi == len(s) && refKept(v) || refCommit(v, s)
			}
			kept = kept || refCompactTime(v)
			if a, z := before(lo), after(hi); isLetter(a) || a >= '0' && a <= '9' || isLetter(z) || z >= '0' && z <= '9' || kept {
				return nil, false
			}
			// An id place takes a value of its width alone.
			var w string
			w, widths, _ = strings.Cut(widths, ",")
			if strconv.Itoa(utf8.RuneCountInString(v)) != w {
				return nil, false
			}
		case 'q':
		default:
			if routeShape(scanSegment(v, false).shape) != mark+string(rune(kind)) {
				return nil, false
			}
		}
		values = append(values, v)
	}
	return values, true
}

// refProject projects a scanned part p onto rule shape target, allowing any
// provisional capture to match either its route capture or its literal value.
func refProject(p part, target string) (part, bool) {
	var shape strings.Builder
	var values []string
	pi, ti, k := 0, 0, 0
	for pi < len(p.shape) {
		if p.shape[pi] != 0 {
			if ti >= len(target) || target[ti] != p.shape[pi] {
				return part{}, false
			}
			shape.WriteByte(p.shape[pi])
			pi++
			ti++
			continue
		}
		kind, v := p.shape[pi+1], p.values[k]
		k++
		pi += 2
		switch {
		case ti+1 < len(target) && target[ti] == 0 && routeKind(kind) == target[ti+1]:
			shape.WriteByte(0)
			shape.WriteByte(kind)
			values = append(values, v)
			ti += 2
		case provisionalKind(kind) && strings.HasPrefix(target[ti:], v):
			shape.WriteString(v)
			ti += len(v)
		default:
			return part{}, false
		}
	}
	if ti != len(target) {
		return part{}, false
	}
	return part{shape: shape.String(), values: values}, true
}

// refKept reports whether the scanner keeps token v whole as a capture
// that is no plain number: four digits from 1900 to 2199, a year; eight
// digits that spell a valid Gregorian day from 1900 to 2199, a compact
// date; or eight hex digits or more with at least one digit, a hex id.
func refKept(v string) bool {
	allDigits := regexp.MustCompile(`^[0-9]+$`).MatchString(v)
	switch {
	case allDigits && len(v) == 4:
		return v >= "1900" && v <= "2199"
	case allDigits && len(v) == 8:
		if v[:4] < "1900" || v[:4] > "2199" {
			return false
		}
		_, err := time.Parse("20060102", v)
		return err == nil
	case allDigits:
		return false
	}
	return len(v) >= 8 && !(len(v) <= 16 && refPrefixedCounterRE.MatchString(v)) && regexp.MustCompile(`^[0-9a-fA-F]+$`).MatchString(v) && strings.ContainsAny(v, "0123456789")
}

// refCompactTime reports whether the scanner keeps token v whole as a
// compact timestamp: a valid Gregorian day, T, hours and minutes, seconds or not, and Z.
func refCompactTime(v string) bool {
	if len(v) < 14 {
		return false
	}
	for _, layout := range []string{"20060102T1504Z", "20060102T150405Z"} {
		if _, err := time.Parse(layout, v); err == nil && len(v) == len(layout) {
			return true
		}
	}
	return false
}

var (
	refPrefixedCounterRE  = regexp.MustCompile(`^[A-Z]{2,4}[0-9]{4,}$`)
	refLetterThenDigitsRE = regexp.MustCompile(`^[A-Za-z]+[0-9]{2,}$`)
	refShortHexRouteRE    = regexp.MustCompile(`^(?:[A-Fa-f]{1,2})?\x00q$`)
)

func refLetterThenDigits(s string) bool {
	return refLetterThenDigitsRE.MatchString(s)
}

func refScannedShortHex(s string) bool {
	return digits(s) || refLetterThenDigits(s)
}

func refShortHexRoute(shape string) bool {
	return refShortHexRouteRE.MatchString(shape)
}

// refCommit reports whether the scanner of folder name s keeps token v
// whole as a commit: 40 or 64 hex digits, where the name holds two digits
// in a row, which the scanner reads as a field without the commit.
func refCommit(v, s string) bool {
	return (len(v) == 40 || len(v) == 64) && regexp.MustCompile(`^[0-9a-fA-F]+$`).MatchString(v) && regexp.MustCompile(`[0-9]{2}`).MatchString(s)
}

// refLiteralOnes is the shape of p with its provisional captures spelled, as
// relative paths read them.
func refLiteralOnes(p part) string {
	var b strings.Builder
	k := 0
	for i := 0; i < len(p.shape); i++ {
		if p.shape[i] != 0 {
			b.WriteByte(p.shape[i])
			continue
		}
		if provisionalKind(p.shape[i+1]) {
			b.WriteString(p.values[k])
		} else {
			b.WriteString(p.shape[i : i+2])
		}
		k++
		i++
	}
	return b.String()
}
