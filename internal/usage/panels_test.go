// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func compute(t *testing.T, request Request, rows ...testRow) Result {
	t.Helper()

	result, err := Compute(context.Background(), writeRun(t, rows), request)
	if err != nil {
		t.Fatal(err)
	}

	return result
}

func pointer[T any](value T) *T {
	return &value
}

func TestFileTypes(t *testing.T) {
	cases := map[string]string{
		"a.parquet":          "parquet",
		"a.tsv.zst":          "tsv",
		"a.raw.gz":           "raw",
		"a.gz":               "gz",
		"a.PDF":              "PDF",
		"noextension":        "",
		"a.toolongextension": "",
		"":                   "",
		".hidden":            "hidden",
		"a.":                 "",
	}
	for leaf, want := range cases {
		if got := string(fileType([]byte(leaf))); got != want {
			t.Errorf("type %q = %q, want %q", leaf, got, want)
		}
	}
}

func TestTypesPartitionTheObjects(t *testing.T) {
	result := compute(t, Request{Parts: AllParts},
		row("a/part-1.parquet", 10, 0, ""),
		row("b/part-2.parquet", 20, 0, ""),
		row("b/Read.ME", 1, 0, ""),
		row("b/", 0, 0, ""),
	)

	if got := group(t, result.Types.Top, "me"); got.Objects != 1 {
		t.Fatalf("types = %+v", result.Types)
	}
	if got := group(t, result.Types.Top, ""); got.Objects != 1 {
		t.Fatalf("no extension = %+v", result.Types)
	}
}

func TestRollupsOrderByBytesThenLabel(t *testing.T) {
	result := compute(t, Request{Parts: AllParts, Ranking: RankByObjects},
		row("a/dense.bin", 50, 0, ""),
		row("b/dense.csv", 50, 0, ""),
		row("a/small.txt", 1, 0, ""),
		row("b/small.txt", 1, 0, ""),
	)

	if got := result.Types.Top; len(got) != 3 || got[0].Label != "bin" || got[1].Label != "csv" || got[2].Label != "txt" {
		t.Fatalf("types ordered by bytes and label = %+v", got)
	}
}

func TestRollupOtherIsExact(t *testing.T) {
	counts := newRollupCounts()
	for index := range rollupRows + 3 {
		counts.add([]byte{byte('a' + index)}, Measure{Objects: 1, Bytes: int64(index + 1)})
	}

	rollup := counts.rollup()

	if len(rollup.Top) != rollupRows || rollup.Distinct != rollupRows+3 || rollup.Other != (Measure{Objects: 3, Bytes: 6}) {
		t.Fatalf("rollup = %+v", rollup)
	}
}

func TestLargestFilesAreOrderedAcrossParts(t *testing.T) {
	var first, second []testRow
	for index := range largestFiles + 5 {
		name := "a/" + string(rune('a'+index))
		first = append(first, row(name+"1", int64(index), 0, ""))
		second = append(second, row(name+"2", int64(index+100), 0, ""))
	}

	result, err := Compute(context.Background(), writeRun(t, first, second), Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Largest) != largestFiles || result.Largest[0].Size != 114 || result.Largest[largestFiles-1].Size != 105 {
		t.Fatalf("largest = %+v", result.Largest)
	}
}

func TestOwnSizeLeavesOutRegisteredChildren(t *testing.T) {
	result := compute(t, Request{Parts: AllParts, Registrations: []Registration{{Path: "a/"}, {Path: "a/b/"}, {Path: "a/c/"}}},
		row("a/x", 1, 0, ""),
		row("a/b/y", 10, 0, ""),
		row("a/c/z", 100, 0, ""),
		row("other/w", 1000, 0, ""),
	)

	rows := map[string]RegisteredPath{}
	var sum Measure
	for _, registered := range result.Registered {
		rows[registered.Path] = registered
		sum.merge(registered.Own)
	}
	sum.merge(result.Unregistered)

	if rows["a/"].Own.Bytes != 1 || rows["a/"].Inclusive.Bytes != 111 || rows["a/b/"].Own.Bytes != 10 {
		t.Fatalf("registered = %+v", result.Registered)
	}
	if sum != result.Total {
		t.Fatalf("own sums to %+v, want %+v", sum, result.Total)
	}
}

func TestDescribedIgnoresTheBucketRoot(t *testing.T) {
	result := compute(t, Request{Parts: AllParts, Registrations: []Registration{{Path: "", Description: "whole Bucket"}, {Path: "a/", Description: "meaning"}, {Path: "a/b/"}}},
		row("a/b/x", 1, 0, ""),
		row("c/y", 10, 0, ""),
	)

	if result.Described.Bytes != 1 {
		t.Fatalf("described = %+v", result.Described)
	}
	if len(result.Inspection.NoDescription) != 1 || result.Inspection.NoDescription[0].Label != "c/" {
		t.Fatalf("no description = %+v", result.Inspection.NoDescription)
	}
}

func TestTagsRankByEvennessAndHintNamesFolders(t *testing.T) {
	result := compute(t, Request{Parts: AllParts, Registrations: []Registration{
		{Path: "", Tags: map[string]string{"project": "one"}},
		{Path: "a/", Tags: map[string]string{"bucket": "alpha"}},
		{Path: "b/", Tags: map[string]string{"bucket": "beta"}},
		{Path: "c/", Tags: map[string]string{"bucket": "gamma"}},
	}},
		row("a/x", 10, 0, ""),
		row("b/x", 10, 0, ""),
		row("c/x", 10, 0, ""),
	)

	if result.Tags[0].Key != "bucket" || result.Tags[1].Key != "project" {
		t.Fatalf("tags = %+v", result.Tags)
	}
	if result.Children[0].Hint != "alpha" {
		t.Fatalf("children = %+v", result.Children)
	}
}

// TestTagsThatSplitAlikeRankByKey ranks keys that split the bytes alike
// in the order of their keys, however their values are summed: the
// entropy of one split is one number.
func TestTagsThatSplitAlikeRankByKey(t *testing.T) {
	registrations := []Registration{
		{Path: "a/", Tags: map[string]string{"zeta": "1", "alpha": "1"}},
		{Path: "b/", Tags: map[string]string{"zeta": "2", "alpha": "2"}},
		{Path: "c/", Tags: map[string]string{"zeta": "3", "alpha": "3"}},
		{Path: "d/", Tags: map[string]string{"zeta": "4", "alpha": "4"}},
	}
	rows := []testRow{row("a/x", 1, 0, ""), row("b/x", 2, 0, ""), row("c/x", 3, 0, ""), row("d/x", 4, 0, ""), row("e/x", 5, 0, "")}
	for range 50 {
		result := compute(t, Request{Parts: AllParts, Registrations: registrations}, rows...)
		if len(result.Tags) != 2 || result.Tags[0].Key != "alpha" || result.Tags[1].Key != "zeta" {
			t.Fatalf("tags = %s, %s; want alpha, zeta", result.Tags[0].Key, result.Tags[1].Key)
		}
	}
}

func TestTagBreakdownFoldsValuesBeyondItsRows(t *testing.T) {
	registrations := make([]Registration, 0, tagValueRows+2)
	rows := make([]testRow, 0, tagValueRows+3)
	for index := range tagValueRows + 2 {
		name := string(rune('a'+index)) + "/"
		registrations = append(registrations, tagged(name, name))
		rows = append(rows, row(name+"x", int64(10+index), 0, ""))
	}
	rows = append(rows, row("untagged", 1, 0, ""))

	result := compute(t, Request{Parts: AllParts, Registrations: registrations}, rows...)

	breakdown := result.Tags[0]
	sum := breakdown.Other
	sum.merge(breakdown.None)
	for _, value := range breakdown.Values {
		sum.merge(value.Measure)
	}
	if sum != result.Total || breakdown.Distinct != tagValueRows+2 {
		t.Fatalf("breakdown = %+v", breakdown)
	}
}

func TestFiltersNarrowEveryPanelAndCombine(t *testing.T) {
	day := 24 * time.Hour
	rows := []testRow{
		row("a/x.log", 5, day, ""),
		row("a/y.parquet", 2<<20, day, ""),
		row("b/z.parquet", 2<<20, 10*day, ""),
	}
	registrations := []Registration{tagged("a/", "first"), tagged("b/", "second")}

	cases := []struct {
		name   string
		filter Filter
		want   int64
	}{
		{"tag", Filter{Tags: []TagFilter{{Key: "kind", Value: "first"}}}, 2},
		{"size", Filter{FileSize: &Range[int64]{GTE: pointer(int64(1 << 20)), LT: pointer(int64(64 << 20))}}, 2},
		{"modified", Filter{Modified: &Range[time.Time]{GTE: pointer(published.Add(-11 * day)), LT: pointer(published.Add(-5 * day))}}, 1},
		{"type", Filter{Types: []string{"parquet"}}, 2},
		{"both", Filter{Tags: []TagFilter{{Key: "kind", Value: "first"}}, Types: []string{"parquet"}}, 1},
		{"no value", Filter{Tags: []TagFilter{{Key: "kind", Value: ""}}}, 0},
		{"either value of a key", Filter{Tags: []TagFilter{{Key: "kind", Value: "first"}, {Key: "kind", Value: "second"}}}, 3},
		{"and another key", Filter{Tags: []TagFilter{{Key: "kind", Value: "first"}, {Key: "kind", Value: "second"}, {Key: "team", Value: "ana"}}}, 0},
		{"and another key's no value", Filter{Tags: []TagFilter{{Key: "kind", Value: "first"}, {Key: "team", Value: ""}}}, 2},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := compute(t, Request{Parts: AllParts, Registrations: registrations, Filter: testCase.filter}, rows...)

			if result.Total.Objects != testCase.want {
				t.Fatalf("Total = %+v, want %d", result.Total, testCase.want)
			}
			if result.Scoped.Objects != 3 {
				t.Fatalf("Scoped = %+v", result.Scoped)
			}

			var sizes Measure
			for _, band := range result.Sizes {
				sizes.merge(band.Measure)
			}
			if sizes != result.Total {
				t.Fatalf("sizes sum to %+v, want %+v", sizes, result.Total)
			}
		})
	}
}

func TestFilterDoesNotMoveTheCollapsedScope(t *testing.T) {
	rows := []testRow{row("top/a/x", 1, 0, ""), row("top/b/y.log", 2, 0, "")}

	result := compute(t, Request{Parts: AllParts, CollapseSingleChild: true, Filter: Filter{Types: []string{"log"}}}, rows...)

	if result.Scope != "top/" || len(result.Children) != 1 || result.Children[0].Label != "b/" {
		t.Fatalf("scope = %q, children = %+v", result.Scope, result.Children)
	}
}

// TestEmptyRangeKeepsNothing reads a modification range that no time
// meets, which keeps no file and is no error.
func TestEmptyRangeKeepsNothing(t *testing.T) {
	filter := Filter{Modified: &Range[time.Time]{GTE: pointer(published), LT: pointer(published)}}
	result := compute(t, Request{Parts: AllParts, Filter: filter}, row("a", 1, 0, ""))
	if result.Total.Objects != 0 || result.Scoped.Objects != 1 {
		t.Fatalf("Total = %+v, Scoped = %+v", result.Total, result.Scoped)
	}
}

func TestInspectionLists(t *testing.T) {
	day := 24 * time.Hour
	rows := []testRow{
		row("a/quiet/x", 100, 40*day, ""),
		row("a/recent/x", 100, 40*day, ""),
		row("a/recent/y", 1, day, ""),
		row("flat/x", 100, 40*day, ""),
	}
	for index := range smallFileObjects {
		rows = append(rows, row("b/small/"+string(rune('a'+index%26))+string(rune('a'+index/26)), 1, day, ""))
	}

	result := compute(t, Request{Parts: AllParts}, rows...)

	quiet := make([]string, len(result.Inspection.NoRecentWrites))
	for index, folder := range result.Inspection.NoRecentWrites {
		quiet[index] = folder.Label
	}
	if !slices.Equal(quiet, []string{"a/quiet/", "flat/"}) {
		t.Fatalf("quiet = %v", quiet)
	}
	if small := result.Inspection.ManySmallFiles; len(small) != 1 || small[0].Label != "b/small/" {
		t.Fatalf("small = %+v", small)
	}
}

func TestHistogramMedianIsWithinItsError(t *testing.T) {
	counts := histogram{}
	for _, size := range []int64{0, 3, 1000, 5000, 1 << 40} {
		counts.add(size)
	}

	median := counts.median(5)
	if median < 970 || median > 1030 {
		t.Fatalf("median = %d", median)
	}
	if got := counts.topPercentBytes(5); got != 1<<40 {
		t.Fatalf("top percent = %d", got)
	}
}

// TestScopeCountsOnlyItsRows reads one scope between two others.
func TestScopeCountsOnlyItsRows(t *testing.T) {
	first := []testRow{row("a/1", 1, 0, ""), row("a/2", 2, 0, "")}
	second := []testRow{row("b/1", 4, 0, ""), row("b/2", 8, 0, "")}
	third := []testRow{row("c/1", 16, 0, "")}
	run := writeRun(t, first, second, third)

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: "b/"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != (Measure{Objects: 2, Bytes: 12}) {
		t.Fatalf("Total = %+v", result.Total)
	}
}

func TestScopeKeepsAGroupThatSpansIt(t *testing.T) {
	run := writeRun(t, []testRow{row("a/1", 1, 0, ""), row("b/1", 2, 0, ""), row("c/1", 4, 0, "")})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: "b/"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != (Measure{Objects: 1, Bytes: 2}) {
		t.Fatalf("Total = %+v", result.Total)
	}
}

func TestTopPercentStaysWithinItsErrorInsideOneBucket(t *testing.T) {
	counts := histogram{}
	for range 99 {
		counts.add(1024)
	}
	counts.add(1087)

	got := float64(counts.topPercentBytes(100))
	if exact := 1087.0; got < exact*0.965 || got > exact*1.035 {
		t.Fatalf("top percent = %.0f, exact %.0f", got, exact)
	}
}

func TestHistogramHoldsTheLargestSize(t *testing.T) {
	counts := histogram{}
	counts.add(1<<63 - 1)

	if got := counts.median(1); got <= 0 {
		t.Fatalf("median = %d", got)
	}
}

func TestComputeRejectsAKeyNoPathCanHold(t *testing.T) {
	_, err := Compute(context.Background(), writeRun(t, []testRow{row("a\x00b", 1, 0, "")}), Request{Parts: AllParts})
	if !errors.Is(err, ErrInvalidObject) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegisteredListsOnlyTheLeadingPaths(t *testing.T) {
	var registrations []Registration
	var rows []testRow
	for index := range registeredRows + 1 {
		name := string(rune('a'+index)) + "/"
		registrations = append(registrations, Registration{Path: name})
		rows = append(rows, row(name+"x", 1, 0, ""))
	}

	result := compute(t, Request{Parts: AllParts, Registrations: registrations}, rows...)

	if len(result.Registered) != registeredRows || result.Unregistered.Objects != 0 {
		t.Fatalf("registered = %d rows, unregistered = %+v", len(result.Registered), result.Unregistered)
	}
}
