// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
)

// Each product suffix on its own would fall below the cutoff. Together
// they form the largest group, by files or by bytes in the respective test.
func TestSelectWholeSuffixGroup(t *testing.T) {
	for _, tc := range []struct {
		files int
		size  int64
	}{{10, 1}, {2, 4}} {
		var rows []Example
		for i := range TemplateMaxRows {
			for j := range 11 {
				rows = append(rows, Example{Key: fmt.Sprintf("item%c-%02d.dat", 'a'+i, j), Size: 1})
			}
		}
		for _, suffix := range []string{"csv", "json", "log", "png"} {
			for j := range tc.files {
				rows = append(rows, Example{Key: fmt.Sprintf("product-%02d.%s", j, suffix), Size: tc.size})
			}
		}
		got, err := Compute(t.Context(), fromRows(rows))
		if err != nil {
			t.Fatal(err)
		}
		if got.Outside.Measure.Count != 11 || got.Matched.Count != int64(14*11+4*tc.files) {
			t.Errorf("%d files per suffix of %d bytes: covered %d, outside %d, want one 11-file group outside", tc.files, tc.size, got.Matched.Count, got.Outside.Measure.Count)
		}
	}
}

// Split just before the last value so a lane may never see the gap.
// Below the evidence limit both counts know its size, above it neither does.
func TestMissingCountAcrossLanes(t *testing.T) {
	const files = distinctCap + 1
	for _, missing := range []int{143, 4096, 4097} {
		last := strconv.Itoa(files + missing)
		for _, split := range []bool{false, true} {
			var a, b fieldCounter
			for i := 1; i < files; i++ {
				a.add(strconv.Itoa(i), true, files, 1)
			}
			if split {
				b.add(last, true, files, 1)
				a.merge(b)
			} else {
				a.add(last, true, files, 1)
			}
			stats := a.summary(Evidence{Type: "COUNTER", Min: "1", Max: last, Complete: true})
			if stats.Range != "incomplete" || (stats.Missing != nil) != (missing <= 4096) ||
				stats.Missing != nil && *stats.Missing != int64(missing) {
				t.Errorf("1..%s split=%v: %+v", last, split, stats)
			}
		}
	}
}

// rankGroups alone, for groups that all fit the answer: it orders them by
// their files. selectGroups does not call it for so few groups, and the
// answer lists rows in the order of their own files.
func TestRankFewGroups(t *testing.T) {
	rows := []Row{
		{Template: "a.csv", Measure: Measure{Count: 1, Size: 100}},
		{Template: "b.csv", Measure: Measure{Count: 2, Size: 1}},
		{Template: "b.json", Measure: Measure{Count: 2, Size: 1}},
	}
	groups := [][]int{{0}, {1, 2}}
	rankGroups(groups, rows, Measure{Count: 5, Size: 102})
	if groups[0][0] != 1 || groups[1][0] != 0 {
		t.Fatalf("groups ranked %v", groups)
	}
}

// Two rows of one template and equal measures stay in the order of their
// paths in the last slots too, so which one the title check keeps does not
// depend on the other rows. This many rows make the sort of those slots
// more than an insertion sort.
func TestRankRowsKeepsTiedRowsInPathOrder(t *testing.T) {
	measures := [][2]int64{{9, 6}, {4, 4}, {4, 7}, {9, 6}, {6, 7}, {2, 9}, {9, 9}, {3, 2}, {8, 5}, {1, 2}, {7, 1}, {8, 4},
		{2, 8}, {5, 2}, {1, 5}, {8, 9}, {6, 1}, {2, 9}, {6, 8}, {7, 1}, {8, 9}, {2, 7}, {1, 4}}
	var models []*model
	for i, m := range measures {
		row := Row{Template: fmt.Sprintf("r%02d.csv", i), Measure: Measure{Count: m[0], Size: m[1]}}
		models = append(models, &model{path: []rule{{Shape: fmt.Sprintf("p%02d", i)}}, row: row})
	}
	for _, shape := range []string{"a", "b"} {
		row := Row{Template: "twin.csv", Measure: Measure{Count: 4, Size: 6}}
		models = append(models, &model{path: []rule{{Shape: shape}}, row: row})
	}
	order := rankRows(models, Measure{Count: 1000, Size: 1000})
	a, b := slices.Index(order, len(measures)), slices.Index(order, len(measures)+1)
	if a < countFirst || b < a {
		t.Fatalf("tied rows ranked at %d and %d: %v", a, b, order)
	}
}

// A row of 257 files in a scope of 20,000 keeps its evidence of a range
// up to 10,000, as the scope's own bound allows, on any split.
func TestMissingCountWithinTheScopeBound(t *testing.T) {
	const scope = 20000
	for _, split := range []bool{false, true} {
		var a, b fieldCounter
		for i := 1; i <= distinctCap; i++ {
			a.add(strconv.Itoa(i), true, scope, 1)
		}
		if split {
			b.add("10000", true, scope, 1)
			a.merge(b)
		} else {
			a.add("10000", true, scope, 1)
		}
		stats := a.summary(Evidence{Type: "COUNTER", Min: "1", Max: "10000", Complete: true})
		if stats.Missing == nil || *stats.Missing != 10000-distinctCap-1 {
			t.Errorf("split=%v: %+v", split, stats)
		}
	}
}

// A row left out for a repeated title among the first twelve moves the
// boundary between the slots by files and those by share. The rows left
// are ranked again, so that the twelfth by files, which has the least
// share of them, is still shown.
func TestPublishAfterADroppedTitle(t *testing.T) {
	var models []*model
	add := func(template string, count, size int64) {
		row := Row{Template: template, Rule: &Predicate{}, Measure: Measure{Count: count, Size: size}}
		models = append(models, &model{row: row, group: tally{m: row.Measure}})
	}
	add("dup-{1}.dat", 200, 1000)
	add("dup-{1}.dat", 150, 1000)
	for i := range 10 {
		add(fmt.Sprintf("fam%c-{1}.dat", 'a'+i), int64(100-i), 1000)
	}
	add("x-{1}.log", 80, 80)
	for i := range 5 {
		add(fmt.Sprintf("big%c-{1}.bin", 'a'+i), 20, 1<<30)
	}
	r := Summary{Top: []Row{}}
	for _, m := range models {
		addM(&r.Total, m.row.Measure)
	}
	reasons := map[string]bool{}
	if err := publishRows(&r, &laneState{}, nil, models, reasons); err != nil {
		t.Fatal(err)
	}
	// The twelfth row by files is published twelfth, before the rows by share.
	if !reasons["ambiguous_title"] || len(r.Top) != TemplateMaxRows || r.Top[countFirst-1].Template != "x-{1}.log" {
		t.Fatalf("rows %v", templates(r.Top))
	}
}
