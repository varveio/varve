// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"maps"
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
// them there. The years before -tail make a path of the scan of the same
// title, an alternative of the rule of ids, which accepts a number as the
// path of ids does: a name that both accept, 1234-tail.dat, which the
// sample does not hold, goes to the path that the contract's order puts
// first, the path of years, which has no capture of ids, and the row
// counts it.
func TestIDFamilyKeepsItsFilesAtCount(t *testing.T) {
	learned := keysOf(strings.Fields("2001-tail.dat 2002-tail.dat 2003-tail.dat AA11-tail.dat BB22-tail.dat CC33-tail.dat 4DD4-tail.dat 5EE5-tail.dat DD44-other.dat FF55-thing.dat GG66-stuff.dat HH77-extra.dat JJ88-final.dat")...)
	checkDiscoveryIsCount(t, learned)

	ctx := context.Background()
	s := NewSampler(InferenceSampleK)
	for _, x := range learned {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(ctx, s, "")
	if err != nil {
		t.Fatal(err)
	}
	predicates := make([]*Predicate, len(rules.models))
	ids, years := false, false
	for i, m := range rules.models {
		predicates[i] = m.row.Rule
		for _, path := range append([][]rule{m.path}, m.alternatives...) {
			ids = ids || hasIDCapture(path[0].Shape)
			years = years || path[0].Shape == mark+"q-tail.dat"
		}
	}
	if !ids || !years {
		t.Fatal("want a path of ids and a path of years")
	}
	key := "1234-tail.dat"
	matched := 0
	for _, c := range claimOrder(predicates) {
		if _, ok := predicates[c.index].matchPath(c.path, splitPath(key), []string{key}); ok {
			if matched == 0 && hasIDCapture(c.path[0].Shape) {
				t.Fatalf("%s is claimed first by %q", key, c.path[0].Shape)
			}
			matched++
		}
	}
	if matched != 2 {
		t.Fatalf("%s is accepted by %d paths, want 2", key, matched)
	}
	all := append(keysOf(key), learned...)
	sum, err := rules.Recount(ctx, fromRows(all), int64(len(all)))
	if err != nil {
		t.Fatal(err)
	}
	checkRows(t, sum, "9 {name · 9 values}-tail.dat")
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
	if s.Abstain || len(s.Top) != 1 || s.Top[0].Measure.Count != 2 || len(s.Top[0].Rule.Fixed) != 1 || slices.Contains(s.Inference.Reasons, "field_limit") {
		t.Fatal(s.Abstain, s.Inference.Reasons, rowTitles(s))
	}
	s = checkedSummary(t, keysOf(p+"Q1_part-001.dat", p+"Q1_part-002.dat", p+"Q10_part-001.dat", p+"Q10_part-002.dat"))
	if len(s.Top) != 1 || s.Top[0].Measure.Count != 4 || len(s.Top[0].Rule.Fixed) != 2 {
		t.Fatal(rowTitles(s))
	}
	// A name of seventeen such numbers and no field is no name over the
	// limit of fields, in discovery or in the count.
	s = checkedSummary(t, keysOf(p+"part-001.dat", p+"part-002.dat", p+"Q1.dat"))
	if slices.Contains(s.Inference.Reasons, "field_limit") {
		t.Fatal(s.Inference.Reasons, rowTitles(s))
	}
}

// Only letters (and marks) of any script make tokens: emoji and digits of
// other scripts stay literal, so five such names make no row.
func TestNonLettersStayLiteral(t *testing.T) {
	for _, names := range []string{"😀.txt 😁.txt 😂.txt 😃.txt 😄.txt", "١.txt ٢.txt ٣.txt ٤.txt ٥.txt", "a😀1.txt b😁2.txt c😂3.txt d😃4.txt e😄5.txt"} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		if !s.Abstain || len(s.Top) != 0 || s.Loose.Measure.Count != 5 {
			t.Fatal(names, rowTitles(s))
		}
	}
	if in := tokenBytes(nil, "é😀1"); !slices.Equal(in, []bool{true, true, false, false, false, false, true}) {
		t.Fatal(in)
	}
}

// A folder's names are read as ids only where two of them have a digit
// before a letter (mayHoldIDs), a letter of any script: ids whose only
// letters are Cyrillic or Greek are still read.
func TestIDsOfOtherScriptsAreRead(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("1ж2.dat 3я4.dat 5б6.dat 7ю8.dat 9д0.dat")...))
	checkRows(t, s, "5 {1ж2,3я4,5б6,7ю8,9д0}.dat")
	// Greek letters share their first byte, and no character at a place.
	s = checkedSummary(t, keysOf(strings.Fields("1α2.dat 3β4.dat 5γ6.dat 7δ8.dat 9ε0.dat")...))
	checkRows(t, s, "5 {1α2,3β4,5γ6,7δ8,9ε0}.dat")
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
	s := checkedSummary(t, keysOf(strings.Fields("1/alpha_one.md 1/beta_two.md 2/gamma_three.md 2/delta_four.md 3/eps_five.md 3/zeta_six.md")...))
	if !s.Abstain || len(s.Top) != 0 {
		t.Fatal(rowTitles(s))
	}
	s = checkedSummary(t, keysOf(strings.Fields("v-1/legacy/part-001.csv v-1/legacy/part-002.csv v-2/api/part-001.csv v-2/api/part-002.csv v-3/train/part-001.csv v-3/train/part-002.csv")...))
	checkRows(t, s, "2 v-1/legacy/part-{001,002}.csv", "2 v-2/api/part-{001,002}.csv", "2 v-3/train/part-{001,002}.csv")
	var chunks []string
	for a := range 4 {
		for b := range 3 {
			chunks = append(chunks, fmt.Sprintf("c/%d/%d", a, b))
		}
	}
	s = checkedSummary(t, keysOf(chunks...))
	checkRows(t, s, "12 c/{0,1,2,3}/{0,1,2}")
}

// The rows that codes, short numbers and words make: short codes that
// share a letter at one place (H1N1, H3N2) make no field, words of
// letters and digits of one width are ids, a quarter and a chromosome
// number are
// counters (chrX stays outside), folders of them are a category where each
// repeats its files, nine folders of one file each make no row, and words
// of one width make no row even with a digit in one of them.
func TestCodesNumbersAndWordsAsRead(t *testing.T) {
	var chrs, chrFolders, versions []string
	for i := 1; i <= 22; i++ {
		chrs = append(chrs, fmt.Sprintf("chr%d.fa", i))
		chrFolders = append(chrFolders, fmt.Sprintf("chr%d/reads.bam", i), fmt.Sprintf("chr%d/reads.bai", i))
	}
	chrs = append(chrs, "chrX.fa")
	chrFolders = append(chrFolders, "chrX/reads.bam", "chrX/reads.bai")
	for i := 1; i <= 9; i++ {
		versions = append(versions, fmt.Sprintf("v%d/out.bin", i))
	}
	for _, c := range []struct {
		names []string
		rows  []string
	}{
		{strings.Fields("H1N1.txt H3N2.txt H5N1.txt H7N9.txt H9N2.txt"), nil},
		{strings.Fields("black.txt white.txt br0wn.txt gr33n.txt a11ce.txt"), []string{"5 {a11ce,black,br0wn,gr33n,white}.txt"}},
		{strings.Fields("alpha.dat bravo.dat delt4.dat gamma.dat omega.dat"), nil},
		{strings.Fields("Q1.csv Q2.csv Q3.csv Q4.csv"), []string{"4 Q{1,2,3,4}.csv"}},
		{strings.Fields("Q1/report.json Q1/data.bin Q2/report.json Q2/data.bin Q3/report.json Q3/data.bin Q4/report.json Q4/data.bin"), []string{"4 {Q1,Q2,Q3,Q4}/data.bin", "4 {Q1,Q2,Q3,Q4}/report.json"}},
		{chrs, []string{"22 chr{1..22}.fa"}},
		{chrFolders, []string{"10 {name · 10 values}/reads.bai", "10 {name · 10 values}/reads.bam", "13 chr{10..22}/reads.bai", "13 chr{10..22}/reads.bam"}},
		{versions, nil},
	} {
		s := checkedSummary(t, keysOf(c.names...))
		checkRows(t, s, c.rows...)
	}
}

// checkDiscoveryIsCount checks that every name the rules were learned
// from, all of keys, is counted in the row whose rule discovery put it in:
// each name is in one row of discovery, a repeated-folder row's where one
// holds it, and a count of the names in rows, a count of them on three
// lanes and a count of them by the rules loaded from their encoding each
// give every row the names discovery put in it.
func checkDiscoveryIsCount(t *testing.T, keys []Example) {
	t.Helper()
	ctx := context.Background()
	s := NewSampler(InferenceSampleK)
	for _, x := range keys {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(ctx, s, "")
	if err != nil {
		t.Fatal(err)
	}
	if !s.complete() {
		t.Fatal("the sample does not hold every name")
	}

	// The row of each sampled name in discovery.
	rowOf := map[int32]string{}
	for _, m := range rules.models {
		if m.folder == nil {
			continue
		}
		for _, at := range m.items {
			rowOf[at] = m.row.Template
		}
	}
	inFolder := maps.Clone(rowOf)
	for _, m := range rules.models {
		if m.folder != nil {
			continue
		}
		for _, at := range m.items {
			if _, ok := inFolder[at]; ok {
				continue
			}
			if old, ok := rowOf[at]; ok && old != m.row.Template {
				t.Fatalf("name %d learned in %q and %q", at, old, m.row.Template)
			}
			rowOf[at] = m.row.Template
		}
	}
	want := map[string]int64{}
	for _, template := range rowOf {
		want[template]++
	}
	// The rules may count names that discovery put in no row too; the
	// counts read only the names it did.
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	var placed []Example
	for at := range rowOf {
		placed = append(placed, items[at].x)
	}
	slices.SortFunc(placed, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })

	// Each name has the row a count gives it, one by one, and that row's
	// rule matches it.
	byKey, folderKeys := map[string]string{}, map[string]bool{}
	for at, template := range rowOf {
		byKey[items[at].x.Key] = template
	}
	for at := range inFolder {
		folderKeys[items[at].x.Key] = true
	}
	var d dirCache
	var differ []string
	for _, x := range placed {
		if folderKeys[x.Key] {
			continue
		}
		r, _, _ := d.lookup(x.Key, rules.models, nil)
		got := ""
		if r != nil {
			got = rules.models[r.index].row.Template
			if !rules.models[r.index].row.Rule.Matches(x.Key, x.Size) {
				differ = append(differ, fmt.Sprintf("%s: the rule of %q does not match it", x.Key, got))
			}
		}
		if got != byKey[x.Key] {
			differ = append(differ, fmt.Sprintf("%s: discovery %q, a count %q", x.Key, byKey[x.Key], got))
		}
	}
	if len(differ) > 0 {
		t.Fatalf("discovery and a count give names other rows:\n%s", strings.Join(differ, "\n"))
	}

	counted := func(how string, sum Summary) {
		t.Helper()
		got := map[string]int64{}
		for _, row := range append(slices.Clone(sum.Top), sum.Omitted...) {
			got[row.Template] += row.Measure.Count
		}
		if !maps.Equal(got, want) {
			t.Fatalf("%s counts rows %v, discovery %v", how, got, want)
		}
	}
	scan := fromRows(placed)
	sum, err := rules.Recount(ctx, scan, int64(len(placed)))
	if err != nil {
		t.Fatal(err)
	}
	counted("a count", sum)
	var files []file
	for _, x := range placed {
		files = append(files, file{x.Key, x.Size})
	}
	counted("a count on three lanes", countOnLanes(t, rules, files, 3, 1))
	sum, err = roundTrip(t, rules).Recount(ctx, scan, int64(len(placed)))
	if err != nil {
		t.Fatal(err)
	}
	counted("a count of loaded rules", sum)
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

// A one-digit number beside ids is a field only where three values appear
// among its group's own names: a third value under another word does not
// join west_1 and west_2.
func TestNumbersBesideIDsCountTheirGroup(t *testing.T) {
	var names []string
	for s := 1; s <= 2; s++ {
		for _, id := range opaqueIDs(5, uint32(s)) {
			names = append(names, fmt.Sprintf("west_%d_%s.bin", s, id))
		}
	}
	names = append(names, "east_3_"+opaqueIDs(1, 7)[0]+".bin")
	s := checkedSummary(t, keysOf(names...))
	checkRows(t, s, "5 west_1_{name · 5 values}.bin", "5 west_2_{name · 5 values}.bin")
	checkDiscoveryIsCount(t, keysOf(names...))
}

// Ids under one captured folder, and under partition folders where each
// key of the scan holds one name, are one row: the keys that make a row
// by themselves hold too few of the group to keep it apart.
func TestIDsUnderCapturedFolders(t *testing.T) {
	var year []string
	for _, id := range opaqueIDs(6, 9) {
		year = append(year, "2024/"+id+".bin")
	}
	year = append(year, "2024/notes_a.txt", "2024/notes_b.txt")
	checkRows(t, checkedSummary(t, keysOf(year...)), "6 2024/{name · 6 values}.bin")
	checkDiscoveryIsCount(t, keysOf(year...))
	var days []string
	for d := 1; d <= 3; d++ {
		for _, id := range opaqueIDs(2, uint32(d)) {
			days = append(days, fmt.Sprintf("day=%d/%s.bin", d, id))
		}
	}
	checkRows(t, checkedSummary(t, keysOf(days...)), "6 day={1,2,3}/{name · 6 values}.bin")
	checkDiscoveryIsCount(t, keysOf(days...))
}

// The independent count of a summary's rows (checkEveryRecord) reads ids
// as discovery does: a name that the scanner keeps whole as a year, a
// compact date or a hex id is no id of the family beside it.
func TestOracleKeepsYearsDatesAndHexOutOfIDs(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("x7k2.dat m4p9.dat q8z3.dat w2j5.dat h6t1.dat 2001.dat")...))
	checkRows(t, s, "5 {h6t1,m4p9,q8z3,w2j5,x7k2}.dat")
	if !refKept("20240101", false) || !refKept("a1b2c3d4", false) || !refKept("deadbeef", true) || refKept("deadbeef", false) || refKept("1234", false) || refKept("99999999", false) {
		t.Fatal("refKept reads a year, a date or a hex id otherwise than the scanner")
	}
}

// A family of ids with a plain number and a name the scanner keeps
// whole (a year, a compact date, a hex id) keeps its ids and the number,
// the year or date or hex id left out, where the two share a key of the
// scan.
func TestIDsBesideAKeptNumber(t *testing.T) {
	ids := opaqueIDs(6, 3)
	for _, c := range []struct {
		names []string
		row   string
	}{
		{strings.Fields("x7k2.fgb m4p9.fgb q8z3.fgb w2j5.fgb h6t1.fgb 1234.fgb 2024.fgb"), "6 {name · 6 values}.fgb"},
		{append(slices.Clone(ids), "99999999", "a1b2c3d4"), "7 {name · 7 values}.bin"},
		{append(slices.Clone(ids), "99999999", "20240101"), "7 {name · 7 values}.bin"},
	} {
		var names []string
		for _, n := range c.names {
			if !strings.Contains(n, ".") {
				n += ".bin"
			}
			names = append(names, n)
		}
		s := checkedSummary(t, keysOf(names...))
		checkRows(t, s, c.row)
		if s.Loose.Measure.Count != 1 {
			t.Fatal(names, s.Loose.Measure)
		}
		checkDiscoveryIsCount(t, keysOf(names...))
	}
}
