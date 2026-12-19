// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// Listings where discovery and a count once gave a name different rows:
// each name has one row in discovery, a count, a count on lanes, loaded
// rules and Predicate.Matches (checkDiscoveryIsCount).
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
	var owned int64
	for _, row := range s.Top {
		if hasIDCapture(row.Rule.Segments[1].Shape) {
			owned += row.Measure.Count
		}
	}
	if owned < 1900 {
		t.Fatalf("rows of ids hold %d files of 2,002: %v", owned, rowTitles(s))
	}
}

// Discovery and a count give each name one row in the pinned inventories
// and in randomly made folders of ids of several widths, words, years,
// hex names, numbers and strays, below a variable parent or not.
func TestOneOwnerPerNameEverywhere(t *testing.T) {
	for _, name := range []string{"data", "release", "bids", "cmip6"} {
		files, _ := pinnedFiles(t, name)
		if len(files) > InferenceSampleK {
			continue
		}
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
	for seed := range uint64(runs) {
		in := randomFolder(rand.New(rand.NewPCG(seed, 21)))
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			checkDiscoveryIsCount(t, in)
		})
	}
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
	few := claimSample(items, models)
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
