// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// Each name has one row, or none, in discovery and the same in a count,
// a count on lanes and a count by loaded rules, and its row's rule
// matches it (checkDiscoveryIsCount): ids beside years and numbers that
// the rule of ids would accept too, names of other widths, strays that
// two groups would fit, and codes a group leaves to the scan beside a
// word.
func TestOneOwnerPerName(t *testing.T) {
	ids := strings.Fields("x72k m49p q83z w25j h61t")
	fileIDs := strings.Fields("x7k2 m4p9 q8z3 w2j5 h6t1")
	var cases [][]string
	add := func(names ...string) { cases = append(cases, names) }

	// Ids with two files each, two years with one pinned file.
	var c []string
	for _, id := range append(slices.Clone(ids), "1234") {
		c = append(c, "d/"+id+"/part-001.dat", "d/"+id+"/part-002.dat")
	}
	add(append(c, "d/2024/part-001.dat", "d/2025/part-001.dat")...)

	// Years under one parent of a variable folder beside ids under all.
	c = nil
	for run := 1; run <= 5; run++ {
		for _, id := range append(slices.Clone(ids), "1234") {
			c = append(c, fmt.Sprintf("run-%02d/%s/part-001.dat", run, id))
		}
	}
	add(append(c, "run-01/2024/part-001.dat", "run-01/2025/part-001.dat")...)

	// The file form: years with one pinned number beside ids.
	c = nil
	for _, id := range append(slices.Clone(fileIDs), "1234") {
		c = append(c, id+"-01.dat", id+"-02.dat")
	}
	add(append(c, "2024-01.dat", "2025-01.dat")...)

	// Names of another width that a rule of ids of any width would take.
	c = nil
	for _, id := range ids {
		c = append(c, "d/"+id+"/a.dat")
	}
	add(append(slices.Clone(c), "d/run12/a.dat", "d/run34/a.dat")...)
	add(append(slices.Clone(c), "d/ax12bx34/a.dat", "d/ax56bx78/a.dat")...)
	c = nil
	for _, id := range fileIDs {
		c = append(c, id+".dat")
	}
	add(append(c, "fig12.dat", "fig34.dat")...)

	// Two groups that one stray would fit.
	c = nil
	for _, id := range fileIDs {
		c = append(c, "A_"+id+".dat")
	}
	for _, id := range strings.Fields("x72km m49pq q83zw w25jh h61tx") {
		c = append(c, id+"_b2c.dat")
	}
	add(append(c, "A_b2c.dat")...)

	// Codes of a key that the group of their width holds less than half
	// of, and a word.
	c = nil
	for _, name := range strings.Fields("x72k9p m49p8q q83z2w w25j7h h61t3x ua10m ua100m ua1000m logs") {
		c = append(c, "d/"+name+"/a.dat")
	}
	add(c...)

	for _, names := range cases {
		slices.Sort(names)
		checkDiscoveryIsCount(t, keysOf(names...))
	}
}

// usr_ ids, many of which the scan leaves literal, in a category of
// folder names, beside org_alpha: the family is one field, and owns its
// folders in a count too.
func TestIDFoldersBesideACategory(t *testing.T) {
	r := rand.New(rand.NewPCG(19, 20))
	var names []string
	for range 1000 {
		names = append(names, "usr_"+randomID(r, crockford, 10))
	}
	names = append(names, "org_alpha")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat", "b.dat")
	s := checkedSummary(t, in)
	checkRows(t, s, "1000 d/usr_{name · >256 values}/a.dat", "1000 d/usr_{name · >256 values}/b.dat")
	checkIDCapture(t, s, "1000 d/usr_{name · >256 values}/a.dat", 1)
	if s.Loose.Measure.Count != 2 {
		t.Fatalf("%d files outside, want org_alpha's 2", s.Loose.Measure.Count)
	}
}

// Discovery and a count give each name one row in the pinned inventories,
// in randomly made folders of ids of several widths, words, years, hex
// names, numbers and strays, below a variable parent or not, and in
// randomly made repeated folders.
func TestOneOwnerPerNameEverywhere(t *testing.T) {
	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		files, _ := pinnedFiles(t, name)
		var in []Example
		for _, f := range files {
			in = append(in, Example{Key: f.key, Size: f.size})
		}
		checkDiscoveryIsCount(t, in)
	}
	runs := 300
	if testing.Short() {
		runs = 30
	}
	check := func(name string, in []Example) *Rules {
		var rules *Rules
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("the listing: %+v", in)
				}
			})
			rules = checkDiscoveryIsCount(t, in)
		})
		return rules
	}
	for seed := range uint64(runs) {
		check(fmt.Sprint(seed), randomFolder(rand.New(rand.NewPCG(seed, 21))))
	}
	// Some listings have repeated folders, some of whose answers leave
	// out rows of file names that hold names outside them, displaced or
	// past the rows a count keeps.
	folders, dropped, trimmed := 0, 0, 0
	for seed := range uint64(runs / 3) {
		var in []Example
		for _, f := range repeatedFolders(rand.New(rand.NewPCG(seed, 22)), crockford) {
			in = append(in, Example{Key: f.key, Size: f.size})
		}
		rules := check(fmt.Sprint("folders ", seed), in)
		if rules == nil || !slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder != nil }) {
			continue
		}
		folders++
		if n := droppedRows(rules); n > 0 {
			dropped++
			if len(rules.models) == FrozenRouteLimit {
				trimmed++
			}
		}
	}
	if folders == 0 || dropped == 0 || trimmed == 0 {
		t.Fatalf("%d listings have repeated folders, %d leave out rows of names outside them, %d at the rows a count keeps", folders, dropped, trimmed)
	}
}

// droppedRows is the rows of file names of the baseline that the answer
// with repeated folders leaves out though they hold names outside them.
func droppedRows(rules *Rules) int {
	inFolder := map[int32]bool{}
	for _, m := range rules.models {
		if m.folder != nil {
			for _, i := range m.items {
				inFolder[i] = true
			}
		}
	}
	n := 0
	for _, b := range rules.baseline {
		kept := slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder == nil && slices.Equal(m.path, b.path) })
		if !kept && slices.ContainsFunc(b.items, func(i int32) bool { return !inFolder[i] }) {
			n++
		}
	}
	return n
}

// randomFolder makes a listing of one folder of mixed names, as folders
// holding a few kinds of file or as files.
func randomFolder(r *rand.Rand) []Example {
	alphabets := []string{crockford, "0123456789abcdef", "abcdefghijkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"}
	var names []string
	for range 1 + r.IntN(3) {
		prefix := []string{"", "usr_", "run-", "A_"}[r.IntN(4)]
		width, alphabet := 3+r.IntN(9), alphabets[r.IntN(len(alphabets))]
		for range 3 + r.IntN(20) {
			names = append(names, prefix+randomID(r, alphabet, width))
		}
	}
	for range r.IntN(4) {
		names = append(names, []string{"logs", "tmp", "usr_admin", "org_alpha", "README", ".git"}[r.IntN(6)])
	}
	for range r.IntN(4) {
		names = append(names, fmt.Sprint(2018+r.IntN(8)))
	}
	for range r.IntN(4) {
		names = append(names, randomID(r, "0123456789abcdef", 8))
	}
	for range r.IntN(4) {
		names = append(names, fmt.Sprint(r.IntN(100000)))
	}
	for range r.IntN(3) {
		names = append(names, fmt.Sprintf("run%d", 10+r.IntN(90)))
	}
	kinds := []string{"a.dat", "b.dat", "part-001.csv", "part-002.csv", "notes.txt"}[:1+r.IntN(5)]
	parents := []string{"d/"}
	if r.IntN(3) == 0 {
		parents = []string{"run-01/", "run-02/", "run-03/"}
	}
	asFiles := r.IntN(3) == 0
	var keys []string
	for _, name := range names {
		parent := parents[r.IntN(len(parents))]
		if asFiles {
			keys = append(keys, parent+name+[]string{".dat", ".json"}[r.IntN(2)])
			continue
		}
		for _, k := range kinds {
			if r.IntN(4) > 0 {
				keys = append(keys, parent+name+"/"+k)
			}
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	return keysOf(keys...)
}

// Ids of two widths that each make a group are two rules, which a count
// keeps apart by width: their row holds both, one path an alternative.
func TestIDsOfTwoWidths(t *testing.T) {
	names := strings.Fields("h61t m49p q83z w25j x72k h61tx7 m49pq8 q83zw2 w25jx7 x72km4")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, photos()...)
	s := checkedSummary(t, in)
	checkRows(t, s, "90 d/{name · 10 values}/photo-{01..09}.jpg")
	p := s.Top[0].Rule
	if len(p.Alternatives) != 1 || !hasIDCapture(p.Segments[1].Shape) || !hasIDCapture(p.Alternatives[0][1].Shape) || p.Segments[1].IDWidths == p.Alternatives[0][1].IDWidths {
		t.Fatalf("rule %+v", p)
	}

	// An id of a third width is in neither path.
	if p.Matches("d/h61tx7q/photo-01.jpg", 100) {
		t.Fatal("the rule matches an id of seven characters")
	}
}

// Codes of a variable and a level, whose levels have several widths, are
// no ids: of each key of the scan, such as ua{n}m, the ids of one width
// hold less than half, and leave it to the scan.
func TestLevelCodesOfSeveralWidths(t *testing.T) {
	var names []string
	for _, v := range strings.Fields("ua va ta wa zg") {
		for _, level := range strings.Fields("10 50 100 500 1000 5000") {
			names = append(names, v+level+"m")
		}
	}
	in := idFolders(len(names), func(i int) string { return "mon/" + names[i] }, "a.nc", "b.nc")
	s := checkedSummary(t, in)
	if len(s.Top) != 10 || s.Loose.Measure.Count != 0 {
		t.Fatalf("rows %v and %d files outside, want each code and file its row", rowTitles(s), s.Loose.Measure.Count)
	}
	for _, row := range s.Top {
		if hasIDCapture(row.Rule.Segments[1].Shape) {
			t.Fatalf("%s reads the codes as ids", row.Display())
		}
	}
}

// Discovery learns the same rules and rows from a listing every time,
// whatever order it visits a folder's groups in: each row is the tally of
// the names it owns. Years and ids of three widths are one row of four
// paths, and the ids of each width sort after the names of the paths
// before them.
func TestDiscoveryIsDeterministic(t *testing.T) {
	names := strings.Fields("2020 2021 2022 2023 2024 2025 a61t b49p c83z d25j e72k f61tx g49pq h83zw j25jx k72km m61tx7 n49pq8 q83zw2 w25jx7 x72km4")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, photos()...)
	first := learnedBytes(t, in)
	for range 40 {
		if got := learnedBytes(t, in); got != first {
			t.Fatalf("one listing learned two ways:\n%s\n%s", first, got)
		}
	}
}

// learnedBytes encodes what discovery learns from in, the rows and names
// of each rule included, and the summary that Compute gives.
func learnedBytes(t *testing.T, in []Example) string {
	t.Helper()
	s := NewSampler(InferenceSampleK)
	for _, x := range in {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	type learned struct {
		Row   Row
		Items []int32
	}
	var rows []learned
	for _, m := range slices.Concat(rules.models, rules.baseline) {
		rows = append(rows, learned{m.row, m.items})
	}
	sum, err := Compute(context.Background(), fromRows(in))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(struct {
		Rules   *Rules
		Rows    []learned
		Summary Summary
	}{rules, rows, sum})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Codes such as GH12JK, of six characters, are a group of ids that joins
// three keys of the scan, of which it holds three names of five each. The
// rows of the other two names of each key claim the group's names first
// in a count, so the rule of ids owns none: it is refused, as a rule that
// owns too few ids is, and each key's names make its row.
func TestIDRuleThatOwnsNoNameIsRefused(t *testing.T) {
	var names []string
	for _, code := range strings.Fields("GH:JK MN:PQ XY:ZW") {
		before, after, _ := strings.Cut(code, ":")
		for _, n := range strings.Fields("12 34 56 1234 5678") {
			names = append(names, before+n+after)
		}
	}
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat")
	s := NewSampler(InferenceSampleK)
	for _, x := range in {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	models, _ := discoverRefusing(items, map[string]bool{}, nil)
	for _, m := range models {
		m.row.Rule = m.predicate()
	}
	few, _, _ := claimSample(context.Background(), items, models)
	group := slices.IndexFunc(models, func(m *model) bool { return hasIDCapture(m.path[1].Shape) })
	if group < 0 {
		t.Fatal("no group of ids is taken")
	}
	if key := pathKey(models[group].path[:2]); len(models[group].items) != 0 || !few[key] {
		t.Fatalf("the rule of ids owns %d names, refused %v", len(models[group].items), few)
	}
	checkRows(t, checkedSummary(t, in),
		"5 d/GH{12,34,56,1234,5678}JK/a.dat",
		"5 d/MN{12,34,56,1234,5678}PQ/a.dat",
		"5 d/XY{12,34,56,1234,5678}ZW/a.dat")
}

// The rows found in the last round that refuses groups of ids are the
// answer even where a group in it owns too few ids: the group is left
// out, and the names it took off their keys of the scan are in no row.
// Here a key of four codes, RS12TU to RS1234TU, gives three to the group
// of six characters and makes no row of the fourth; the group then owns
// those three alone. A round more gives them back to their key's row.
func TestLastRoundLeavesOutGroupsOfTooFewIDs(t *testing.T) {
	var names []string
	for _, code := range strings.Fields("GH:JK MN:PQ XY:ZW") {
		before, after, _ := strings.Cut(code, ":")
		for _, n := range strings.Fields("12 34 56 1234 5678") {
			names = append(names, before+n+after)
		}
	}
	names = append(names, "RS12TU", "RS34TU", "RS56TU", "RS1234TU")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat")
	s := NewSampler(InferenceSampleK)
	for _, x := range in {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	rows := func(rounds int) []string {
		models, _, _, _ := discoverRules(context.Background(), items, map[string]bool{}, rounds)
		var got []string
		for _, m := range models {
			got = append(got, fmt.Sprintf("%d %s", len(m.items), m.row.Template))
		}
		// The rows are what a count of the sample gives them, and every
		// rule of ids owns ids.
		few, _, _ := claimSample(context.Background(), items, models)
		for i, m := range models {
			if again := fmt.Sprintf("%d %s", len(m.items), m.row.Template); again != got[i] {
				t.Fatalf("after %d rounds a count of the sample makes %q %q", rounds, got[i], again)
			}
		}
		if len(few) > 0 {
			t.Fatalf("after %d rounds rules own too few ids: %v", rounds, few)
		}
		slices.Sort(got)
		return got
	}
	if got, want := rows(1), []string{"5 d/GH{1}JK/a.dat", "5 d/MN{1}PQ/a.dat", "5 d/XY{1}ZW/a.dat"}; !slices.Equal(got, want) {
		t.Fatalf("one round: %v, want %v", got, want)
	}
	if got, want := rows(claimRounds), []string{"4 d/RS{1}TU/a.dat", "5 d/GH{1}JK/a.dat", "5 d/MN{1}PQ/a.dat", "5 d/XY{1}ZW/a.dat"}; !slices.Equal(got, want) {
		t.Fatalf("%d rounds: %v, want %v", claimRounds, got, want)
	}
}

// A group of ids leaves to the scan the names of a key that it holds less
// than half of, and the scan's row of that key claims them first in a
// count too where it has no more free captures than the rule of ids: of
// two rules of as many free and pinned captures, the one with fewer
// captures of ids. So ua100m stays with ua10m and ua1000m beside ids of
// its width.
func TestScanKeepsAKeyTheIDsLeave(t *testing.T) {
	names := strings.Fields("x72k9p m49p8q q83z2w w25j7h h61t3x ua10m ua100m ua1000m")
	s := checkedSummary(t, idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat"))
	checkRows(t, s, "3 d/ua{10,100,1000}m/a.dat", "5 d/{name · 5 values}/a.dat")

	// A key whose rule has more free captures than the rule of ids, as
	// ua{1}m{2} has, claims after it: ua10m20, of the ids' width, goes to
	// the ids.
	names = strings.Fields("x72k9pq m49p8qw q83z2we w25j7hr h61t3xy ua10m20 ua100m200 ua1000m2000")
	s = checkedSummary(t, idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat"))
	checkRows(t, s, "2 d/ua{100,1000}m{200,2000}/a.dat", "6 d/{name · 6 values}/a.dat")
}

// wordOf is the n-th word of letters, no two of which a row of the scan
// reads as one.
func wordOf(n int) string {
	return strings.Repeat(string(rune('a'+n%26)), 1+n/26) + "x"
}

// repeatedFolders makes a listing of sibling folders below a parent that
// each hold several kinds of file, which discovery may sum up as repeated
// folders, beside a few files of their own. Names are drawn from
// alphabet, which may hold control characters; the member folders may
// spell a key and a value.
func repeatedFolders(r *rand.Rand, alphabet string) []file {
	word := func() string { return randomID(r, alphabet, 2+r.IntN(4)) }
	parent := ""
	for range r.IntN(3) {
		parent += word() + "/"
	}
	key := ""
	if r.IntN(3) == 0 {
		key = word() + "="
	}
	var kinds []string
	for range 5 + r.IntN(4) {
		switch r.IntN(3) {
		case 0:
			kinds = append(kinds, word()+".txt")
		case 1:
			kinds = append(kinds, word()+"/"+word()+".json")
		default:
			kinds = append(kinds, fmt.Sprintf("%s-%03d.log", word(), 1+r.IntN(20)))
		}
	}
	var files []file
	for range 2 + r.IntN(6) {
		member := parent + key + word() + "/"
		for _, k := range kinds {
			if r.IntN(4) > 0 {
				files = append(files, file{member + k, 100 + r.Int64N(1000)})
			}
		}
	}
	for range r.IntN(4) {
		files = append(files, file{parent + word() + ".dat", 100 + r.Int64N(1000)})
	}
	// Kinds of file outside the members too, whose rows a repeated folder
	// may displace, and many families of names, whose rows the rows of
	// repeated folders may leave out past the rows a count keeps.
	for range r.IntN(3) {
		other := parent + word() + "-" + fmt.Sprint(r.IntN(10)) + "/"
		for _, k := range kinds {
			if r.IntN(3) == 0 {
				files = append(files, file{other + k, 100 + r.Int64N(1000)})
			}
		}
	}
	if r.IntN(3) == 0 {
		for f := range FrozenRouteLimit + r.IntN(10) {
			for n := range 2 + r.IntN(2) {
				files = append(files, file{fmt.Sprintf("z/%s_%02d.dat", wordOf(f), n+1), 10 + r.Int64N(10)})
			}
		}
	}
	files = sortedFiles(files)
	return slices.CompactFunc(files, func(a, b file) bool { return a.key == b.key })
}

// A repeated folder of twenty kinds of file under five ids displaces the
// rows of the kinds, which held a code of the scan each too: ua10m20 and
// its kin beside ua100m200 and ua1000m2000. The names of the rows it
// displaces outside its folders go to the row that claims them next, in
// discovery as in a count.
func TestDisplacedNamesGoWhereACountPutsThem(t *testing.T) {
	var keys []string
	for i := range 20 {
		kind := string(rune('a'+i)) + ".dat"
		for _, id := range strings.Fields("x72k9pq m49p8qw q83z2we w25j7hr h61t3xy") {
			keys = append(keys, "d/"+id+"/"+kind)
		}
		n, m := 10+i, 20+i
		keys = append(keys, fmt.Sprintf("d/ua%dm%d/%s", n, m, kind), fmt.Sprintf("d/ua%d0m%d0/%s", n, m, kind), fmt.Sprintf("d/ua%d00m%d00/%s", n, m, kind))
	}
	slices.Sort(keys)
	in := keysOf(keys...)
	for i := range in {
		in[i].Size = 1
	}
	rules := checkDiscoveryIsCount(t, in)
	if !slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder != nil }) || droppedRows(rules) == 0 {
		t.Fatal("no repeated folder displaces rows")
	}
	sum, err := rules.Recount(context.Background(), fromRows(in), int64(len(in)))
	if err != nil {
		t.Fatal(err)
	}
	// The rows of the codes, one for each kind of file, hold every code.
	var codes int64
	for _, row := range append(sum.Top, sum.Omitted...) {
		if strings.HasPrefix(row.Template, "d/ua") {
			codes += row.Measure.Count
		}
	}
	if codes != 60 {
		t.Fatalf("%d of the 60 codes are in their rows", codes)
	}
}

// Rows that a count of the sample leaves with no name are no rows: none
// left is no rows at all, so that rules whose rows of file names all
// go encode no baseline and compare equal to rules that had none.
func TestNoRowsAreNil(t *testing.T) {
	if got := owning([]*model{{}, {}}); got != nil {
		t.Fatalf("rows %v, want none", got)
	}
}

// Ids under run-2/ do not vouch for a rule of ids under run-1/, whose
// parent the walk pins apart: there the rule owns three codes of RS, too
// few, and is refused, so that the four codes of RS make their row.
func TestIDsOfAnotherPinnedParentDoNotCount(t *testing.T) {
	var keys []string
	for _, code := range strings.Fields("GH:JK MN:PQ XY:ZW") {
		before, after, _ := strings.Cut(code, ":")
		for _, n := range strings.Fields("12 34 56 1234 5678") {
			keys = append(keys, "run-1/"+before+n+after+"/a.dat")
		}
	}
	for _, n := range strings.Fields("12 34 56 1234") {
		keys = append(keys, "run-1/RS"+n+"TU/a.dat")
	}
	for _, id := range strings.Fields("x72k9p m49p8q q83z2w w25j7h h61t3x") {
		keys = append(keys, "run-2/"+id+"/a.dat")
	}
	slices.Sort(keys)
	s := checkedSummary(t, keysOf(keys...))
	titles := rowTitles(s)
	if !slices.Contains(titles, "4 run-1/RS{12,34,56,1234}TU/a.dat") || !slices.Contains(titles, "5 run-2/{name · 5 values}/a.dat") {
		t.Fatalf("rows %v, want the four codes of RS and the ids under run-2/", titles)
	}
}

// A row that loses the path of a group of too few ids keeps its other
// paths, the first of them its path, as a rule that loads.
func TestLeavingOutAPathKeepsTheOthers(t *testing.T) {
	ids := []rule{{Shape: "d"}, {Shape: mark + "k", IDWidths: "4"}, {Shape: "a.dat"}}
	years := []rule{{Shape: "d"}, {Shape: mark + "q"}, {Shape: "a.dat"}}
	m := &model{path: ids, alternatives: []learnedPath{{rules: years}}, guards: make([]Evidence, 1)}
	m.row.Rule = m.predicate()
	if !m.leaveOut(map[string]bool{pathKey(ids[:2]): true}) {
		t.Fatal("no path is left")
	}
	if !slices.Equal(m.path, years) || m.alternatives != nil || !slices.Equal(m.row.Rule.Segments, years) || m.row.Rule.Alternatives != nil || !m.row.Rule.wellFormed() {
		t.Fatalf("path %v, alternatives %v, rule %+v", m.path, m.alternatives, m.row.Rule)
	}
	if m.leaveOut(map[string]bool{pathKey(years[:2]): true}) {
		t.Fatal("a path is left of none")
	}
}

// A row's paths may be pinned apart differently: ids below 1/ under
// 2024/ and 2025/, where 1/ beside 2/ is pinned, and below 1/ under a
// category of folders, where 1/ beside 10/ is a field that holds one
// value. The group of ids each path ends in is named with that path's
// pins, as the walk names it, so that refusing it refuses that group.
func TestGroupsOfIDsAreNamedByTheirOwnPath(t *testing.T) {
	var keys []string
	ids := strings.Fields("x72k9p m49p8q q83z2w w25j7h h61t3x")
	for _, year := range strings.Fields("2024 2025") {
		for _, n := range strings.Fields("1 2") {
			for _, id := range ids {
				keys = append(keys, year+"/"+n+"/"+id+"/f.dat")
			}
		}
	}
	for _, word := range strings.Fields("x7k2 m4p9 q8z3 w2j5 h6t1") {
		for _, id := range ids {
			keys = append(keys, word+"/1/"+id+"/f.dat")
		}
		keys = append(keys, word+"/10/g.dat")
	}
	slices.Sort(keys)
	s := NewSampler(InferenceSampleK)
	for _, x := range keysOf(keys...) {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	models, _ := discoverRefusing(items, map[string]bool{}, nil)
	at := slices.IndexFunc(models, func(m *model) bool { return len(m.alternatives) == 1 })
	if at < 0 {
		t.Fatal("no row of two paths")
	}
	m := models[at]
	m.row.Rule = m.predicate()
	if m.pinned == m.alternatives[0].pinned {
		t.Fatal("the paths are pinned alike")
	}
	for i := range 2 {
		path := m.pathAt(i).rules
		again, _ := discoverRefusing(items, map[string]bool{}, map[string]bool{m.groupKey(i, 2): true})
		// The paths below 2/ are rules of the same shapes, of another row.
		for _, o := range again {
			for _, p := range append([][]rule{o.path}, o.alternativeRules()...) {
				if slices.Equal(p, path) && o.row.Template == m.row.Template {
					t.Fatalf("path %d is found again though its group of ids is refused", i)
				}
			}
		}
	}
}

// Discovery's counts of the sample stop with the context: the rounds of
// discovery, a count, the counts that leave out groups of too few ids,
// learning, and a summary of a scan that holds nothing.
func TestCountsOfTheSampleStopWithTheirContext(t *testing.T) {
	var names []string
	for _, code := range strings.Fields("GH:JK MN:PQ XY:ZW") {
		before, after, _ := strings.Cut(code, ":")
		for _, n := range strings.Fields("12 34 56 1234 5678") {
			names = append(names, before+n+after)
		}
	}
	names = append(names, "RS12TU", "RS34TU", "RS56TU", "RS1234TU")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, "a.dat")
	s := NewSampler(InferenceSampleK)
	for _, x := range in {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	models, _ := discoverRefusing(items, map[string]bool{}, nil)
	for _, m := range models {
		m.row.Rule = m.predicate()
	}
	few, _, err := claimSample(context.Background(), items, models)
	if err != nil || len(few) == 0 {
		t.Fatalf("no group of too few ids: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := discoverRules(canceled, items, map[string]bool{}, claimRounds); !errors.Is(err, context.Canceled) {
		t.Errorf("discovery: %v", err)
	}
	if _, _, err := claimSample(canceled, items, models); !errors.Is(err, context.Canceled) {
		t.Errorf("a count of the sample: %v", err)
	}
	if _, err := settle(canceled, items, models, few); !errors.Is(err, context.Canceled) {
		t.Errorf("leaving out groups of too few ids: %v", err)
	}
	if _, err := Learn(canceled, s, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("learning: %v", err)
	}
	if _, err := Compute(canceled, fromRows(nil)); !errors.Is(err, context.Canceled) {
		t.Errorf("a summary of no file: %v", err)
	}
}

// Ids that a repeated folder takes are weighed no more for the rule of
// ids beside it: the folder of twenty kinds of file under five ids takes
// those 100 files, and the rule of ids that held them and two extras,
// d/{id}/extra.dat, then owns two ids, too few, and leaves the answer
// with both extras outside.
func TestFoldersLeaveGroupsOfIDsTooFew(t *testing.T) {
	var keys []string
	for _, id := range strings.Fields("x72k9pq m49p8qw q83z2we w25j7hr h61t3xy") {
		for i := range 20 {
			keys = append(keys, "d/"+id+"/"+string(rune('a'+i))+".dat")
		}
	}
	keys = append(keys, "d/x72k9pq/extra.dat", "d/ua10m20/extra.dat")
	slices.Sort(keys)
	in := keysOf(keys...)
	for i := range in {
		in[i].Size = 1
	}
	rules := checkDiscoveryIsCount(t, in)
	if !slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder != nil }) {
		t.Fatal("no repeated folder is admitted")
	}
	sum, err := rules.Recount(context.Background(), fromRows(in), int64(len(in)))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range append(sum.Top, sum.Omitted...) {
		if strings.Contains(row.Template, "extra") {
			t.Fatalf("%d files in %s", row.Measure.Count, row.Display())
		}
	}
	if sum.Loose.Measure.Count != 2 {
		t.Fatalf("%d files outside, want the two extras", sum.Loose.Measure.Count)
	}
}
