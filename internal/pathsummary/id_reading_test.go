// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// keysOf gives each name a size of 100.
func keysOf(names ...string) []Example {
	var in []Example
	for _, n := range names {
		in = append(in, Example{Key: n, Size: 100})
	}
	return in
}

// Discovery takes the ids AA11 to 5EE5 before -tail, and a count keeps
// them there: the rule of ids claims them by the contract's order.
func TestIDFamilyKeepsItsFilesAtCount(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("AA11-tail.dat BB22-tail.dat CC33-tail.dat 4DD4-tail.dat 5EE5-tail.dat DD44-other.dat FF55-thing.dat GG66-stuff.dat HH77-extra.dat JJ88-final.dat")...))
	checkRows(t, s, "5 {4DD4,5EE5,AA11,BB22,CC33}-tail.dat")
	checkDiscoveryIsCount(t, keysOf(strings.Fields("AA11-tail.dat BB22-tail.dat CC33-tail.dat 4DD4-tail.dat 5EE5-tail.dat DD44-other.dat FF55-thing.dat GG66-stuff.dat HH77-extra.dat JJ88-final.dat")...))
}

// The default discovery reads no family of words: rows of the scan that
// differ only in a word stay apart, and five unrelated words and an
// extension make no row.
func TestWordsAreNotRead(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("align_001.sh align_002.sh build_001.sh build_002.sh clean_001.sh clean_002.sh serve_001.sh serve_002.sh train_001.sh train_002.sh")...))
	if len(s.Top) != 5 {
		t.Fatal(rowTitles(s))
	}
	for _, names := range []string{"build.sh clean.sh deploy.sh lint.sh serve.sh", "agenda.txt budget.txt invoice.txt minutes.txt proposal.txt", "Makefile Dockerfile Vagrantfile Procfile Justfile", "notes_draft.md budget_final.md plan_review.md memo_old.md todo_new.md", "main.go util.go test.go init.go flag.go"} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		if !s.Abstain || len(s.Top) != 0 {
			t.Fatal(names, rowTitles(s))
		}
	}
}

// One-digit numbers that do not vary are spelled in the rule and take no
// place among its captures: sixteen of them and a counter are one row,
// and so with a wider number after them (Q1 beside Q10).
func TestPinnedOneDigitsTakeNoCapture(t *testing.T) {
	p := "A1_B1_C1_D1_E1_F1_G1_H1_I1_J1_K1_L1_M1_N1_O1_P1_"
	s := checkedSummary(t, keysOf(p+"part-001.dat", p+"part-002.dat"))
	if s.Abstain || len(s.Top) != 1 || s.Top[0].Measure.Count != 2 || slices.Contains(s.Inference.Reasons, "field_limit") {
		t.Fatal(s.Abstain, s.Inference.Reasons, rowTitles(s))
	}
	s = checkedSummary(t, keysOf(p+"Q1_part-001.dat", p+"Q1_part-002.dat", p+"Q10_part-001.dat", p+"Q10_part-002.dat"))
	if len(s.Top) != 1 || s.Top[0].Measure.Count != 4 {
		t.Fatal(rowTitles(s))
	}
}

// Only letters (and marks) of any script make tokens: emoji and digits of
// other scripts stay literal.
func TestNonLettersStayLiteral(t *testing.T) {
	for _, names := range []string{"😀.txt 😁.txt 😂.txt 😃.txt 😄.txt", "١.txt ٢.txt ٣.txt ٤.txt ٥.txt", "a😀1.txt b😁2.txt c😂3.txt d😃4.txt e😄5.txt"} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		for _, row := range s.Top {
			if strings.Contains(row.Template, "😀") || strings.Contains(row.Display(), "name") {
				t.Fatal(names, rowTitles(s))
			}
		}
	}
	if cls := byteClasses(nil, "é😀1"); cls[0] != letterByte || cls[1] != letterByte || cls[2] != otherByte || cls[6] != digitByte {
		t.Fatal(cls)
	}
}

// Whether a place holds ids is decided among a group's own names: words
// split off by a literal token beside ids are no ids, and one stray name
// beside words and counters does not make them ids.
func TestIDsAreDecidedPerGroup(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("west_cafe.dat west_beef.dat west_dead.dat west_face.dat west_fade.dat east_1a2b.dat east_3c4d.dat east_5e6f.dat east_7g8h.dat east_9i0j.dat east_1k2l.dat")...))
	checkRows(t, s, "6 east_{name · 6 values}.dat")
	s = checkedSummary(t, keysOf(strings.Fields("west_fig1.dat west_fig2.dat west_fig3.dat west_tab1.dat west_tab2.dat west_tab3.dat east_1a2b.dat east_3c4d.dat east_5e6f.dat east_7g8h.dat east_9i0j.dat east_1k2l.dat")...))
	checkRows(t, s, "6 east_{name · 6 values}.dat", "3 west_fig{1,2,3}.dat", "3 west_tab{1,2,3}.dat")
	s = checkedSummary(t, keysOf(strings.Fields("fig1.dat fig2.dat fig3.dat tab1.dat tab2.dat tab3.dat 1xyz.dat")...))
	checkRows(t, s, "3 fig{1,2,3}.dat", "3 tab{1,2,3}.dat")
}

// A token beside ids that takes fewer than five values stays literal:
// A1, A2 and A3 make a row each, and none joins A1 and A2.
func TestFewTokensBesideIDsStayLiteral(t *testing.T) {
	var names []string
	ids := []string{"x7k2", "m4p9", "q8z3", "w2j5", "h6t1"}
	for _, prefix := range []string{"north_A1", "north_A2", "south_A3"} {
		for _, id := range ids {
			names = append(names, prefix+"_"+id+".dat")
		}
	}
	s := checkedSummary(t, keysOf(names...))
	checkRows(t, s, "5 north_A1_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat", "5 north_A2_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat", "5 south_A3_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat")
	checkDiscoveryIsCount(t, keysOf(names...))
}

// A token of digits alone joins the ids beside it (006 among 1fc, 20b).
func TestDigitIDsJoinTheirFamily(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("cells/006_fp.fgb cells/1fc_fp.fgb cells/20b_fp.fgb cells/22a_fp.fgb cells/aaf_fp.fgb cells/f3a_fp.fgb")...))
	checkRows(t, s, "6 cells/{name · 6 values}_fp.fgb")
}

// One-digit folders join only where their subtrees have one form: three
// folders of unrelated files, or of unrelated subfolders, stay apart,
// while chunk coordinates and pyramid levels join.
func TestOneDigitFoldersNeedOneForm(t *testing.T) {
	for _, names := range []string{
		"1/alpha_one.md 1/beta_two.md 2/gamma_three.md 2/delta_four.md 3/eps_five.md 3/zeta_six.md",
		"v-1/legacy/part-001.csv v-1/legacy/part-002.csv v-2/api/part-001.csv v-2/api/part-002.csv v-3/train/part-001.csv v-3/train/part-002.csv",
	} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		for _, row := range s.Top {
			if strings.Contains(row.Display(), "{1,2,3}") || strings.Contains(row.Display(), "{1..3}") {
				t.Fatal(names, rowTitles(s))
			}
		}
	}
	var chunks []string
	for a := range 4 {
		for b := range 3 {
			chunks = append(chunks, fmt.Sprintf("c/%d/%d", a, b))
		}
	}
	s := checkedSummary(t, keysOf(chunks...))
	checkRows(t, s, "12 c/{0,1,2,3}/{0,1,2}")
}

// checkDiscoveryIsCount checks that every name the rules were learned from
// is counted in the row whose rule discovery put it in: one claim order
// for discovery, a count, a count on lanes and loaded rules.
func checkDiscoveryIsCount(t *testing.T, keys []Example) {
	t.Helper()
	s := NewSampler(InferenceSampleK)
	for _, x := range keys {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	predicates := make([]*Predicate, len(rules.models))
	for i, m := range rules.models {
		predicates[i] = m.row.Rule
	}
	claims := claimOrder(predicates)
	for i, m := range rules.models {
		if m.folder != nil {
			continue
		}
		for _, at := range m.items {
			key := items[at].x.Key
			parts, raw := splitPath(key), strings.Split(key, "/")
			claimed := false
			for _, c := range claims {
				if predicates[c.index].Folder != nil {
					continue
				}
				if _, ok := predicates[c.index].matchPath(c.path, parts, raw); ok {
					if c.index != i && rules.models[c.index].row.Template != m.row.Template {
						t.Fatalf("%q: learned in %q, claimed by %q", key, m.row.Template, rules.models[c.index].row.Template)
					}
					claimed = true
					break
				}
			}
			if !claimed {
				t.Fatalf("%q: learned in %q, claimed by no rule", key, m.row.Template)
			}
		}
	}
}

// Whether a place holds ids is decided by its distinct values, not by
// how many names repeat them: two ids that each recur ten times beside
// five words that occur once are no family of ids.
func TestIDsCountDistinctValues(t *testing.T) {
	var names []string
	for _, w := range []string{"apple", "berry", "grape", "peach", "mango"} {
		names = append(names, w+"_2020.dat")
	}
	for y := 2020; y < 2030; y++ {
		names = append(names, fmt.Sprintf("a1b2c_%d.dat", y), fmt.Sprintf("d3e4f_%d.dat", y))
	}
	s := checkedSummary(t, keysOf(names...))
	checkRows(t, s, "10 a1b2c_{2020..2029}.dat", "10 d3e4f_{2020..2029}.dat")
}

// opaqueIDs is n ids of eight characters of base 32, the same for the
// same seed.
func opaqueIDs(n int, seed uint32) []string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	x := seed*7919 + 17
	ids := make([]string, n)
	for i := range ids {
		b := make([]byte, 8)
		for j := range b {
			x = x*1664525 + 1013904223
			b[j] = alphabet[(x>>24)%32]
		}
		ids[i] = string(b)
	}
	return ids
}

// A place of digits alone beside ids is a number, which varies as the
// scan's numbers do: a counter of three digits, and a one-digit number
// that takes three values, are fields of the row of ids, and a one-digit
// number that takes two stays spelled.
func TestNumbersBesideIDs(t *testing.T) {
	var counters []string
	for i, id := range opaqueIDs(10, 1) {
		counters = append(counters, fmt.Sprintf("part_%03d_%s.bin", i+1, id))
	}
	shards := func(n int) []string {
		var names []string
		for s := 1; s <= n; s++ {
			for _, id := range opaqueIDs(5, uint32(s)) {
				names = append(names, fmt.Sprintf("shard_%d_%s.bin", s, id))
			}
		}
		return names
	}
	for _, c := range []struct {
		names []string
		rows  []string
	}{
		{counters, []string{"10 part_{001..010}_{name · 10 values}.bin"}},
		{shards(3), []string{"15 shard_{1,2,3}_{name · 15 values}.bin"}},
		{shards(2), []string{"5 shard_1_{name · 5 values}.bin", "5 shard_2_{name · 5 values}.bin"}},
	} {
		s := checkedSummary(t, keysOf(c.names...))
		checkRows(t, s, c.rows...)
		checkDiscoveryIsCount(t, keysOf(c.names...))
	}
}
