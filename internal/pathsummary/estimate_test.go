// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// estimateOf learns and summarizes files, sorted by key, in one Sampler
// of limit names, which must not hold them all.
func estimateOf(t *testing.T, files []file, limit int) (Summary, *Rules) {
	t.Helper()
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.key, b.key) })
	s := NewSampler(limit)
	feed(t, s, files)
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	summary, err := rules.Summarize(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	checkEstimate(t, summary, encode(t, summary))
	return summary, rules
}

func rowOf(t *testing.T, s Summary, template string) Row {
	t.Helper()
	i := slices.IndexFunc(s.Top, func(r Row) bool { return r.Template == template })
	if i < 0 {
		t.Fatalf("no row %s in %s", template, s.Version)
	}
	return s.Top[i]
}

// Rows whose estimated files, each rounded from what a small sample saw,
// would add up past the scope's files still cover at most all of them.
// The earlier estimate gave 1.0476 of the files for seed 0 at limit 12.
func TestEstimateCoversAtMostEveryFile(t *testing.T) {
	for seed := range 200 {
		var files []file
		for i := range 5 {
			for j := range 3 + (seed+i)%4 {
				files = append(files, file{fmt.Sprintf("r%d-%d/x%d-%02d.csv", seed, i, i, j), int64(1 + (seed*7+j)%5)})
			}
		}
		for _, limit := range []int{6, 8, 10, 12} {
			s := NewSampler(limit)
			feed(t, s, files)
			rules, err := Learn(context.Background(), s, "")
			if err != nil {
				t.Fatal(err)
			}
			summary, err := rules.Summarize(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			if summary.Inference.Estimate != nil {
				checkEstimate(t, summary, encode(t, summary))
			}
		}
	}
}

// A layout that holds most files and few bytes is estimated by its files
// alone. The largest files outside it, sampled or not, change nothing,
// and neither does a file of unknown size: no byte share is estimated.
func TestEstimateIgnoresBytes(t *testing.T) {
	layout := func(sizes func(i int) int64) []file {
		var files []file
		for i := range 30000 {
			files = append(files, file{fmt.Sprintf("runs/r-%05d.txt", i), 1024})
		}
		for i := range 19900 {
			files = append(files, file{fmt.Sprintf("misc/%x/%c.%d", i*7919, 'a'+i%26, i), 1024})
		}
		for i := range 100 {
			files = append(files, file{fmt.Sprintf("big/%c%c.tar", 'a'+i/26, 'a'+i%26), sizes(i)})
		}
		return files
	}
	plain, _ := estimateOf(t, layout(func(int) int64 { return 100 << 20 }), 512)
	odd, _ := estimateOf(t, layout(func(i int) int64 {
		if i == 7 {
			return UnknownLength
		}
		return int64(i+1) << 24
	}), 512)

	const template = "runs/r-{1}.txt"
	for _, s := range []Summary{plain, odd} {
		share := *rowOf(t, s, template).Share
		if math.Abs(share-0.6) > 3*math.Sqrt(0.6*0.4/512) {
			t.Fatalf("share %.4f", share)
		}
	}
	if *rowOf(t, plain, template).Share != *rowOf(t, odd, template).Share {
		t.Fatal("bytes changed the estimate")
	}
}

// Rows that show alike after a sample's evidence is stripped are one
// group, though the samples of their fields differ.
func TestEstimateGroupsWhatShowsAlike(t *testing.T) {
	var files []file
	for i := 1; i <= 10000; i++ {
		files = append(files, file{fmt.Sprintf("runs/s-%05d.bam", i), 1 << 20}, file{fmt.Sprintf("runs/s-%05d.bam.bai", i), 1 << 10})
	}
	s, _ := estimateOf(t, files, 4096)
	if bam, bai := rowOf(t, s, "runs/s-{1}.bam"), rowOf(t, s, "runs/s-{1}.bam.bai"); bam.Group != bai.Group {
		t.Fatalf("groups %d and %d", bam.Group, bai.Group)
	}
}

// Rules learned with repeated-folder rows estimate with the rows of file
// names alone; a count of every file keeps them.
func TestEstimateHasNoRepeatedFolders(t *testing.T) {
	var files []file
	for _, x := range sarekReports() {
		files = append(files, file{x.Key, x.Size})
	}
	_, rules := estimateOf(t, files, 600)
	if !slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder != nil }) {
		t.Fatal("the sample found no repeated folder")
	}
}
