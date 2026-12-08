// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"
)

// TestNoPartsKeepsTheSummary computes each request with every panel and
// with none: the second has the first's summary, to every field, and no
// panel. The Filesystem run has a hard-linked file with names in two
// registered, tagged paths, so the figures that take such a file back out
// are covered too.
func TestNoPartsKeepsTheSummary(t *testing.T) {
	registrations := []Registration{
		{Path: "a", Description: "A", Tags: map[string]string{"team": "one"}},
		{Path: "a/deep", Tags: map[string]string{"team": "two", "tier": "hot"}},
		{Path: "b", Tags: map[string]string{"team": "one"}},
	}
	prefixes := []Registration{
		{Path: "a/", Description: "A", Tags: map[string]string{"team": "one"}},
		{Path: "a/deep/", Tags: map[string]string{"team": "two"}},
	}
	filesystem := writeRun(t, []testRow{
		entryRow("a/", "dir", 10, 0),
		entryRow("a/deep/", "dir", 10, 0),
		entryRow("a/deep/er/", "dir", 10, 0),
		entryRow("a/deep/er/x.log", "file", 300, 0),
		entryRow("a/deep/y.jpg", "file", 100, 7),
		entryRow("a/z", "file", 100, 7),
		entryRow("b/", "dir", 10, 0),
		entryRow("b/w.jpg", "file", 100, 7),
		entryRow("b/v.txt", "file", 50<<20, 0),
		entryRow("c", "file", 5, 0),
	})
	bucket := writeRun(t, []testRow{
		row("a/", 0, 0, "STANDARD"),
		row("a/deep/er/x.log", 300, time.Hour, "STANDARD"),
		row("a/deep/y.jpg", 100, 400*24*time.Hour, "GLACIER"),
		row("b/w.jpg", 100, 40*24*time.Hour, ""),
		row("b/v.txt", 50<<20, 0, "STANDARD_IA"),
		row("c", 5, 0, "STANDARD"),
	})

	cases := map[string]struct {
		run     Run
		request Request
	}{
		"filesystem": {filesystem, Request{FilesystemMeasures: true, Components: true, Registrations: registrations, Ranking: RankByAllocation}},
		"depth 3":    {filesystem, Request{FilesystemMeasures: true, Components: true, Registrations: registrations, ChildDepth: 3}},
		"largest":    {filesystem, Request{FilesystemMeasures: true, Components: true, Registrations: registrations, Largest: true}},
		"scoped":     {filesystem, Request{FilesystemMeasures: true, Components: true, Registrations: registrations, Scope: "a/"}},
		"bucket":     {bucket, Request{Registrations: prefixes, ChildDepth: 1, ClassMinimums: map[string]int64{"STANDARD_IA": 128 << 10}}},
		"bucket 2":   {bucket, Request{Registrations: prefixes, ChildDepth: 2, Largest: true}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			all := tc.request
			all.Parts = AllParts
			want, err := Compute(context.Background(), tc.run, all)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Compute(context.Background(), tc.run, tc.request)
			if err != nil {
				t.Fatal(err)
			}

			if len(want.Tags) == 0 || len(want.Types.Top) == 0 {
				t.Fatalf("every panel = %+v, want tags and types", want)
			}
			want.Sizes, want.Ages, want.Timeline = nil, nil, Timeline{}
			want.Types, want.Tags = Rollup{}, nil
			want.Described, want.Largest, want.Inspection = Measure{}, nil, Inspection{}
			want.MedianSize, want.TopPercentBytes, want.Kinds = 0, 0, nil
			for index := range want.Children {
				want.Children[index].Hint = ""
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("no panel =\n%+v\nwant every panel's summary\n%+v", got, want)
			}
		})
	}
}

// TestEachPartIsCountedAlone asks for each estimate, the size bands, the
// tags and the hints alone: none of the parts they share inputs with is
// worked out beside them.
func TestEachPartIsCountedAlone(t *testing.T) {
	registrations := []Registration{tagged("a/", "raw"), tagged("b/", "derived"), tagged("c/", "kept")}
	rows := []testRow{row("a/x", 10, 0, ""), row("b/y", 20, 0, ""), row("c/z", 30<<20, 0, "")}
	ask := func(parts Parts) Result {
		return compute(t, Request{Parts: parts, Registrations: registrations}, rows...)
	}
	hinted := func(result Result) bool {
		return slices.ContainsFunc(result.Children, func(folder Folder) bool { return folder.Hint != "" })
	}

	if got := ask(PartSizes); len(got.Sizes) == 0 || got.MedianSize != 0 || got.TopPercentBytes != 0 {
		t.Errorf("size bands alone = %+v, median %d, top 1%% %d", got.Sizes, got.MedianSize, got.TopPercentBytes)
	}
	if got := ask(PartMedianSize); got.MedianSize == 0 || got.Sizes != nil || got.TopPercentBytes != 0 {
		t.Errorf("median alone = %d, size bands %+v, top 1%% %d", got.MedianSize, got.Sizes, got.TopPercentBytes)
	}
	if got := ask(PartTopPercentBytes); got.TopPercentBytes == 0 || got.Sizes != nil || got.MedianSize != 0 {
		t.Errorf("top 1%% alone = %d, size bands %+v, median %d", got.TopPercentBytes, got.Sizes, got.MedianSize)
	}
	if got := ask(PartTags); len(got.Tags) == 0 || hinted(got) {
		t.Errorf("tags alone = %+v, children %+v, want tags and no hint", got.Tags, got.Children)
	}
	if got := ask(PartHints); got.Tags != nil || !hinted(got) {
		t.Errorf("hints alone = %+v, children %+v, want hints and no tags", got.Tags, got.Children)
	}
}

// TestLargestDatesOnlyTheFilesItCounts keeps no file under a filter: the
// row of the scope counts none, so it has no modification time.
func TestLargestDatesOnlyTheFilesItCounts(t *testing.T) {
	result := compute(t, Request{Largest: true, Filter: Filter{Types: []string{"never"}}}, row("a/x.txt", 10, time.Hour, ""), row("b.txt", 5, 0, ""))

	if result.Heaviest == nil || result.Heaviest.Newest != nil || result.Total.Objects != 0 {
		t.Fatalf("largest with no file kept = %+v, total %+v, want no modification time", result.Heaviest, result.Total)
	}
}
