// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func readTruth(t *testing.T, path string) []Example {
	t.Helper()
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		t.Skip("inventory fixture absent:", path)
	}
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var records []Example
	integer := func(s string) int64 {
		v, e := strconv.ParseInt(s, 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	for sc.Scan() {
		size, tail, _ := strings.Cut(sc.Text(), "\t")
		n := integer(size)
		records = append(records, Example{Key: tail, Size: n})
	}
	if e := sc.Err(); e != nil {
		t.Fatal(e)
	}
	return records
}

type independentCount struct {
	count, size int64
}

func (c *independentCount) add(x Example) {
	c.count++
	c.size += x.Size
}

func (c independentCount) check(t *testing.T, group string, m Measure) {
	t.Helper()
	if c.count != m.Count || c.size != m.Size {
		t.Fatalf("reference %s %v differs from measured %+v", group, c, m)
	}
}

type replayRule struct {
	parts  []refRule
	fixed  map[int]string
	row    int
	folder *replayFolder
}

// replayFolder is a repeated-folder predicate decoded from the wire and
// matched without the production matcher: a member name, then a remainder
// whose relative shape, the member's name masked where no letter or digit
// adjoins it, is one of the tails.
type replayFolder struct {
	parent string
	names  map[string]bool
	tails  map[string]bool

	// template is the row's template as a pattern, one capture for each
	// placeholder; sameAs is each placeholder's same_as_field, and values
	// the spellings each one captured.
	template *regexp.Regexp
	sameAs   []int
	values   []map[string]bool
}

var placeholder = regexp.MustCompile(`\{[0-9]+\}`)

// pattern reads a row's template back as a path pattern: each literal
// part as itself, a placeholder as one component or part of one, and the
// last as a relative path of one component or more, newlines included.
func (f *replayFolder) pattern(row Row) {
	var b strings.Builder
	b.WriteString("^")
	at := 0
	marks := placeholder.FindAllStringIndex(row.Template, -1)
	for i, m := range marks {
		b.WriteString(regexp.QuoteMeta(row.Template[at:m[0]]))
		if i == len(marks)-1 {
			b.WriteString("((?s:.+))")
		} else {
			b.WriteString("([^/]*)")
		}
		at = m[1]
	}
	b.WriteString(regexp.QuoteMeta(row.Template[at:]))
	b.WriteString("$")
	f.template = regexp.MustCompile(b.String())
	for _, field := range row.Fields {
		f.sameAs = append(f.sameAs, field.SameAsField)
		f.values = append(f.values, map[string]bool{})
	}
}

// rebuild checks that the row's template gives key back from its
// captures, each same_as_field one equal to its field, and keeps the
// spellings for the field profiles.
func (f *replayFolder) rebuild(t *testing.T, key string) {
	t.Helper()
	m := f.template.FindStringSubmatch(key)
	if m == nil || len(m)-1 != len(f.sameAs) {
		t.Fatalf("template %s does not give %q back", f.template, key)
	}
	for i, v := range m[1:] {
		if same := f.sameAs[i]; same > 0 && m[same] != v {
			t.Fatalf("%q: field %d is %q, not field %d %q", key, i+1, v, same, m[same])
		}
		f.values[i][v] = true
	}
}

// checkFields compares the spellings each field captured with its profile.
func (f *replayFolder) checkFields(t *testing.T, row Row) {
	t.Helper()
	for i, field := range row.Fields {
		st := field.Statistics
		switch {
		case st == nil:
		case st.MoreThan > 0 && len(f.values[i]) <= st.MoreThan:
			t.Fatalf("%s field %d: more than %d spellings, have %d", row.Template, i+1, st.MoreThan, len(f.values[i]))
		case st.MoreThan == 0 && st.Distinct > 0 && st.Distinct != len(f.values[i]):
			t.Fatalf("%s field %d: %d spellings, have %d", row.Template, i+1, st.Distinct, len(f.values[i]))
		}
	}
}

func (f *replayFolder) accept(key string) bool {
	if !strings.HasPrefix(key, f.parent) {
		return false
	}
	member, inside, ok := strings.Cut(key[len(f.parent):], "/")
	if !ok || !f.names[member] || strings.Contains(inside, "\x01") {
		return false
	}
	word := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
	var masked []byte
	for i := 0; i < len(inside); {
		end := i + len(member)
		if member != "" && strings.HasPrefix(inside[i:], member) && (i == 0 || !word(inside[i-1])) && (end == len(inside) || !word(inside[end])) {
			masked = append(masked, 1)
			i = end
			continue
		}
		masked = append(masked, inside[i])
		i++
	}
	components := strings.Split(string(masked), "/")
	for i, c := range components {
		components[i] = routeShape(refLiteralOnes(scanSegment(c, i+1 < len(components))))
	}
	return f.tails[strings.Join(components, "/")]
}

// auditFolderSummary replays folder predicates and checks their disjointness
// before applying claim order to file-name predicates, including hidden rules.
func auditFolderSummary(s Summary, scan Scan) error {
	predicates := make([]*Predicate, 0, len(s.Top)+len(s.hidden))
	for _, row := range s.Top {
		predicates = append(predicates, row.Rule)
	}
	predicates = append(predicates, s.hidden...)
	claims := claimOrder(predicates)
	return s.checkAudit(func(y func(int, string, Measure) error) error {
		return scan(func(k string, n int64) error { return y(0, k, Measure{Count: 1, Size: n}) })
	}, func(k string) (int, error) {
		folder := -1
		for i, p := range predicates {
			if p.Folder == nil {
				continue
			}
			if _, _, ok := p.Folder.match(k); ok {
				if folder >= 0 {
					return -1, fmt.Errorf("overlapping repeated folders for %q", k)
				}
				folder = i
			}
		}
		parts, raw := splitPath(k), strings.Split(k, "/")
		for _, c := range claims {
			if predicates[c.index].matchPath(c.path, parts, raw) {
				if folder >= 0 {
					return -1, fmt.Errorf("overlapping folder and file-name routes for %q", k)
				}
				folder = c.index
				break
			}
		}
		if folder >= len(s.Top) {
			return -1, nil
		}
		return folder, nil
	})
}

// independentRoutes lists every path of the shown rows and of the hidden
// rules, whose row is -1, in claimOrder.
func independentRoutes(t *testing.T, s Summary) []replayRule {
	var out []replayRule
	var rules, predicates []*Predicate
	for _, row := range s.Top {
		rules = append(rules, row.Rule)
	}
	// Decode wire predicates without using the production matcher.
	for i, rule := range append(rules, s.hidden...) {
		data, err := json.Marshal(rule)
		if err != nil {
			t.Fatal(err)
		}
		var p Predicate
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		if p.Folder != nil {
			f := &replayFolder{parent: p.Folder.Parent, names: map[string]bool{}, tails: map[string]bool{}}
			for _, name := range p.Folder.Names {
				f.names[name] = true
			}
			for _, tail := range p.Folder.Tails {
				f.tails[tail] = true
			}
			if i < len(s.Top) {
				f.pattern(s.Top[i])
			}
			row := i
			if i >= len(s.Top) {
				row = -1
			}
			out = append(out, replayRule{row: row, folder: f})
		}
		predicates = append(predicates, &p)
	}
	for _, c := range claimOrder(predicates) {
		if predicates[c.index].Folder != nil {
			continue
		}
		row := c.index
		if row >= len(s.Top) {
			row = -1
		}
		r := replayRule{row: row, fixed: map[int]string{}}
		for _, seg := range c.path {
			part := refRule{text: seg.Shape, excluded: seg.HexMask, widths: seg.IDWidths}
			switch {
			case seg.Width > 0:
				part.kind = "hex"
				part.Width = seg.Width
			case seg.Category != "":
				part.kind = "Category"
				part.text = seg.Category
			}
			r.parts = append(r.parts, part)
		}
		for slot, value := range c.fixed {
			if value != "" {
				r.fixed[slot] = value
			}
		}
		out = append(out, r)
	}
	return out
}

func (r replayRule) accept(raw []string) bool {
	if len(raw) != len(r.parts) {
		return false
	}
	field := 0
	for i, p := range r.parts {
		v, ok := p.apply(raw[i], i+1 == len(raw))
		if !ok {
			return false
		}
		for _, s := range v.values {
			if want, yes := r.fixed[field]; yes && want != s {
				return false
			}
			field++
		}
	}
	return true
}

// Holds the listing, independently applies all emitted routes to each
// record, and deduplicates by device/inode once per compared figure.
func checkEveryRecord(t *testing.T, in []Example, s Summary) {
	t.Helper()
	rules := independentRoutes(t, s)
	counts := make([]independentCount, len(s.Top))
	var total, loose independentCount
	for _, r := range in {
		total.add(r)
		row := -1
		if _, ok := eligible(r.Key, r.Size); ok {
			raw := strings.Split(r.Key, "/")
			// Folder rules are disjoint. File-name rules use claim order.
			folderMatched := false
			for _, rule := range rules {
				if rule.folder != nil {
					if !rule.folder.accept(r.Key) {
						continue
					}
					if folderMatched {
						t.Fatalf("oracle found overlapping repeated folders for %q", r.Key)
					}
					folderMatched = true
					if rule.row >= 0 {
						rule.folder.rebuild(t, r.Key)
					}
					row = rule.row
				} else if rule.accept(raw) {
					if folderMatched {
						t.Fatalf("oracle found overlapping folder and file-name routes for %q", r.Key)
					}
					row = rule.row
					break
				}
			}
		}
		if row < 0 {
			loose.add(r)
		} else {
			counts[row].add(r)
		}
	}
	total.check(t, "total", s.Total)
	loose.check(t, "loose", s.Outside.Measure)
	for i, c := range counts {
		c.check(t, s.Top[i].Template, s.Top[i].Measure)
	}
	for _, rule := range rules {
		if rule.folder != nil {
			if rule.row < 0 {
				continue
			}
			rule.folder.checkFields(t, s.Top[rule.row])
		}
	}
}

func TestRealOracles(t *testing.T) {
	if os.Getenv("PTMPL_REAL_ORACLE") != "1" {
		t.Skip("set PTMPL_REAL_ORACLE=1 to hold all listing keys")
	}
	for _, name := range []string{"all", "phase3", "technical", "pilot_data", "data", "1000G_2504_high_coverage", "release", "bids", "cmip6"} {
		t.Run(name, func(t *testing.T) {

			path := "eval/" + name + ".tsv"
			if name == "bids" || name == "cmip6" {
				path = "eval/revised/" + name + ".tsv"
			}
			raw := readTruth(t, path)
			s, err := Compute(context.Background(), fromRows(raw))
			if err != nil {
				t.Fatal(err)
			}
			checkEveryRecord(t, raw, s)
			want, d, loose, _ := reference(t, raw, rankByCountThenBytes)
			if loose.Count != s.Outside.Measure.Count || loose.Size != s.Outside.Measure.Size {
				t.Fatal("reference unmatched measure differs", name, "C", loose, s.Outside.Measure)
			}
			if d != s.Distinct || len(want) != len(s.Top) {
				t.Fatalf("%s reference distinct/top %d/%d got %d/%d", "C", d, len(want), s.Distinct, len(s.Top))
			}
			for i, r := range want {
				g := s.Top[i]
				if g.Template != r.Template || g.Measure.Count != r.Measure.Count || g.Measure.Size != r.Measure.Size {
					t.Fatalf("%s independent discovery row %d: want %s (%d/%d) got %s (%d/%d)", "C", i, r.Template, r.Measure.Count, r.Measure.Size, g.Template, g.Measure.Count, g.Measure.Size)
				}
			}
		})
	}
}
