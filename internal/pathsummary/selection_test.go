// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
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
		if got.Loose.Measure.Count != 11 || got.Matched.Count != int64(14*11+4*tc.files) {
			t.Errorf("%d files per suffix of %d bytes: covered %d, outside %d, want one 11-file group outside", tc.files, tc.size, got.Matched.Count, got.Loose.Measure.Count)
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

// Groups that all fit the answer are ordered by their files alone.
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
