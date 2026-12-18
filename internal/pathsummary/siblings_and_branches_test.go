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

func TestFilenameSiblings(t *testing.T) {
	var input []Example
	for n := 1; n <= 30; n++ {
		input = append(input, Example{Key: fmt.Sprintf("module_%d.py", n), Size: int64(n)})
	}
	for _, code := range []string{"A", "B", "C", "aa", "bb"} {
		for n := 1; n <= 2; n++ {
			input = append(input, Example{Key: fmt.Sprintf("sensor-%s-%04d.csv", code, n), Size: 1})
		}
	}
	for _, code := range []string{"AB", "CD"} {
		for n := range 2 {
			input = append(input, Example{Key: fmt.Sprintf("run-%02d/sensor-%s.csv", n, code), Size: 2})
		}
	}
	for n := 1; n <= 2; n++ {
		input = append(input, Example{Key: fmt.Sprintf("literal_%d.csv", n), Size: 1})
	}
	r, err := Compute(context.Background(), fromRows(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AuditBucket(fromRows(input)); err != nil {
		t.Fatal(err)
	}
	if r.Loose.Measure.Count != 2 || len(r.Top) != 3 {
		t.Fatal(r.Loose, r.Top)
	}
	for _, row := range r.Top {
		switch row.Template {
		case "module_{1}.py":
			if row.Measure.Count != 30 || row.Measure.Size != 465 || row.Display() != "module_{1..30}.py" {
				t.Fatal(row)
			}
		case "sensor-{1}-{2}.csv":
			if row.Measure.Count != 10 || row.Fields[0].Type != "CATEGORICAL" || row.Display() != "sensor-{A,B,C,aa,bb}-{0001,0002}.csv" {
				t.Fatal(row)
			}
		case "run-{1}/sensor-{2}.csv":
			if row.Measure.Count != 4 || row.Fields[1].Codes != "AB,CD" {
				t.Fatal(row)
			}
		default:
			t.Fatal(row)
		}
	}
}

func TestNotableBranchOutsideFolderPreview(t *testing.T) {
	var input []Example
	for n := range 100 {
		input = append(input, Example{Key: fmt.Sprintf("main/item-%04d.bin", n), Size: 10})
	}
	for n := range 50 {
		input = append(input, Example{Key: fmt.Sprintf("a%03d/readme", n), Size: 1})
	}
	input = append(input, Example{Key: "zzzz/manual", Size: 100}, Example{Key: "zzzz/", Size: 0})
	r, err := Compute(context.Background(), fromRows(input))
	if err != nil {
		t.Fatal(err)
	}
	if !r.FoldersCapped || slices.ContainsFunc(r.Folders, func(f NamedMeasure) bool { return f.Name == "zzzz" }) || len(r.UncoveredBranches) != 1 {
		t.Fatal(r.Folders, r.UncoveredBranches)
	}
	hint := r.UncoveredBranches[0]
	if hint.Name != "zzzz" || hint.Total.Count != 2 || hint.Total.Size != 100 || hint.Covered != (Measure{}) || hint.ByteShare != 0 {
		t.Fatal(hint)
	}
}

func TestBranchHintBoundaries(t *testing.T) {
	branches := map[string]*branchTally{}
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		branches[name] = &branchTally{total: Measure{Size: 60}, matched: routeMeasures{{0, Measure{Size: 10}}}}
	}
	branches["mostly covered"] = &branchTally{total: Measure{Size: 150}, matched: routeMeasures{{0, Measure{Size: 101}}}}
	branches["larger child"] = &branchTally{total: Measure{Size: 200}, matched: routeMeasures{{0, Measure{Size: 149}}}}
	branches["too small"] = &branchTally{total: Measure{Size: 49}}
	branches["quarter covered"] = &branchTally{total: Measure{Size: 100}, matched: routeMeasures{{0, Measure{Size: 25}}}}
	hints := branchHints(Measure{Size: 1000}, branches, []int{0}, false)
	if len(hints) != 5 || hints[0].Name != "quarter covered" || hints[0].UnexplainedBytes != 75 || hints[0].ByteShare != 0.25 || hints[1].Name != "larger child" || hints[1].UnexplainedBytes != 51 || hints[2].Name != "a" || hints[4].Name != "c" || hints[4].UnexplainedBytes != 50 {
		t.Fatal(hints)
	}
}

// A byte gain may cost files. Reject it when the table would lose its
// repetition majority or the last row for another notable child.
func TestBranchSwapProtectsTable(t *testing.T) {
	rows := make([]Row, TemplateMaxRows+1)
	groups := make([][]int, len(rows))
	indexes := make([]int, len(rows))
	a, b := new(branchTally), new(branchTally)
	a.total.Size, b.total.Size = 1000, 100
	for i := range rows {
		groups[i] = []int{i}
		indexes[i] = i
		rows[i].Measure = Measure{Count: 10, Size: 10}
		a.matched.add(i, Measure{Size: 10})
	}
	last := len(rows) - 1
	rows[last].Measure = Measure{Count: 2, Size: 100}
	b.matched.add(last, Measure{Size: 100})
	a.matched[last] = routeMeasure{route: last}
	branches := map[string]*branchTally{"a": a, "b": b}
	for _, tc := range []struct {
		count int64
		swap  bool
	}{{250, true}, {270, false}} {
		selected := selectGroups(groups, rows, indexes, branches, Measure{Count: tc.count, Size: 1100})
		if slices.ContainsFunc(selected, func(g []int) bool { return g[0] == last }) != tc.swap {
			t.Fatal(tc, selected)
		}
	}
	c := new(branchTally)
	c.total.Size = 100
	c.matched.add(0, Measure{Size: 10})
	a.matched[0] = routeMeasure{route: 0}
	branches["c"] = c
	selected := selectGroups(groups, rows, indexes, branches, Measure{Count: 250, Size: 1200})
	if selected[0][0] != 0 || selected[1][0] != last {
		t.Fatal(selected)
	}
}

func TestCodesInSeparateFoldersStayLiteral(t *testing.T) {
	var input []Example
	for i, code := range []string{"m", "r"} {
		for n := range 3 {
			input = append(input, Example{Key: fmt.Sprintf("run-%02d/part-%s-%04d.gz", i, code, n), Size: int64(1 + i)})
		}
	}
	r, err := Compute(context.Background(), fromRows(input))
	if err != nil || len(r.Top) != 2 || r.Top[0].Measure.Count != 3 || r.Top[1].Measure.Count != 3 {
		t.Fatal(err, r.Top)
	}
	if err := r.AuditBucket(fromRows(input)); err != nil {
		t.Fatal(err)
	}
}

func TestComputeShowsRowForNotableBranch(t *testing.T) {
	var input []Example
	// These families fill the table before branch selection considers big/.
	for i, word := range strings.Fields("alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike november oscar") {
		count, size := 100, int64(1)
		if i >= 12 {
			count, size = 20, 100
		}
		for n := range count {
			key := fmt.Sprintf("main/%s/%s-%04d.dat", word, word, n)
			input = append(input, Example{Key: key, Size: size})
		}
	}
	for n := range 4 {
		input = append(input, Example{Key: fmt.Sprintf("big/part-%04d.bin", n), Size: 250})
	}

	r, err := Compute(context.Background(), fromRows(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AuditBucket(fromRows(input)); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Top, func(row Row) bool { return strings.HasPrefix(row.Template, "big/") }) {
		t.Fatal("big/ has no displayed row")
	}
}

// Checkpoint folders with a rank and a shard number, __{rank}_{shard}.distcp,
// fold into one row whether there are 8 ranks, all of one digit, or 16.
func TestOneDigitRanksBesideShardsFold(t *testing.T) {
	var input []Example
	for _, run := range []struct {
		name  string
		ranks int
	}{{"small", 8}, {"large", 16}} {
		for step := range 3 {
			for rank := range run.ranks {
				for shard := range 16 {
					input = append(input, Example{Key: fmt.Sprintf("%s/step%04d/model/__%d_%d.distcp", run.name, step*500, rank, shard), Size: 100})
				}
			}
		}
	}
	slices.SortFunc(input, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	r, err := Compute(context.Background(), fromRows(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AuditBucket(fromRows(input)); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, row := range r.Top {
		got = append(got, fmt.Sprintf("%d %s", row.Measure.Count, row.Display()))
	}
	want := []string{
		"768 large/step{0000,0500,1000}/model/__{0..15}_{0..15}.distcp",
		"384 small/step{0000,0500,1000}/model/__{0..7}_{0..15}.distcp",
	}
	if !slices.Equal(got, want) || r.Loose.Measure.Count != 0 {
		t.Fatalf("rows:\n%s\nwant:\n%s\noutside %d", strings.Join(got, "\n"), strings.Join(want, "\n"), r.Loose.Measure.Count)
	}
}
