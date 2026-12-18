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

// Each scanner class has a path spelling from its motivating inventory.
func TestLayoutTokens(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dir   bool
		shape string
	}{
		{"year=2025", true, "year=@p"},
		{"f9", true, "f9"},
		{"7", true, "@n"},
		{"1.3.0-SNAPSHOT", true, "@n.@n.@n-SNAPSHOT"},
		{"2025", true, "@y"},
		{"20250301", true, "@D"},
		{"2025-03-01", true, "@d"},
		{"20000229", true, "@D"},
		{"19000229", true, "@n"},
		{"20250229.log", false, "@n.log"},
		{"2024-02-29.log", false, "@d.log"},
		{"2025-04-31.log", false, "@y-@n-@n.log"},
		{"2025-03-01T02:00:00Z", true, "@t"},
		{"dump-2025-03-01T02:00:00.12Z.sql.gz", false, "dump-@t.sql.gz"},
		{"2025-03-01T02:00:00.12Z", false, "@t"},
		{"20250301-020000.sql.gz", false, "@l.sql.gz"},
		{"20250301T0200Z.log", false, "@t.log"},
		{"550e8400-e29b-41d4-a716-446655440000.bin", false, "@u.bin"},
		{"HG00096.GBR.test.bam", false, "@c@n.@c.test.bam"},
		{"ERR012345", false, "@c@n"},
		{"01 - Track 1.flac", false, "@n - Track @n.flac"},
		{"log.7449c28e.gz", false, "log.@h.gz"},
		{"log.deadbeef.gz", false, "log.@h.gz"},
		{"chrom3.bam", false, "chrom@n.bam"},
		{"sfcWind", true, "sfcWind"},
		{"0.0.0", false, "@n.@n.@n"},
		{"results-68b9930a74962f3c42eee71f51e6dd2646269199", true, "results-@g"},
		{"results-test-e3952161090602b2b96dd729f604f8558e9b6e32", true, "results-test-@g"},
		{"results-68b9930", true, "results-@nb@n"},
		{"backup-a1b2c3d4", true, "backup-a1b2c3d4"},
		{"batch-cafe1234", true, "batch-cafe@n"},
		{"run-550e8400-e29b-41d4-a716-446655440000", true, "run-@ne@n-e@nb-@nd4-a@n-@n"},
		{"results-" + strings.Repeat("0123456789abcdef", 4), true, "results-@g"},
		{"results-" + strings.Repeat("0123456789", 4), true, "results-@n"},
		{"log." + strings.Repeat("0123456789abcdef", 4) + ".gz", false, "log.@h.gz"},
		{"68b9930a74962f3c42eee71f51e6dd2646269199", true, "@h"},
		{"results-a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0", true, "results-a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0"},
	} {
		if got := strings.ReplaceAll(scanSegment(tc.name, tc.dir).shape, mark, "@"); got != tc.shape {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.shape)
		}
	}
}

func TestHeavyFileSurvivesUniformCutoff(t *testing.T) {
	sample := NewSampler(InferenceSampleK)
	for i := 0; i <= InferenceSampleK; i++ {
		item := sampleItem{x: Example{Key: fmt.Sprintf("key-%06d", i), Size: 1}}
		if i == InferenceSampleK {
			item.x.Size = 1 << 40
			item.hash[0] = 255
		}
		sample.addItem(item)
	}
	items, _, _, err := sample.training("", map[string]bool{})
	if err != nil || len(items) != InferenceSampleK || !slices.ContainsFunc(items, func(it sampleItem) bool { return it.x.Size == 1<<40 }) {
		t.Fatal("heavy file fell outside the sample", err)
	}
}

func TestFourMembersPerSuffixGroup(t *testing.T) {
	var rows []Row
	for _, ext := range []string{"bam", "csv", "tsv", "txt", "json"} {
		rows = append(rows, Row{Template: "file-{1}." + ext, Measure: Measure{Count: 2}})
	}
	groups := TableGroups(rows)
	if len(groups) != 2 || !slices.Equal(groups[0], []int{0, 1, 2, 3}) || !slices.Equal(groups[1], []int{4}) {
		t.Fatal(groups)
	}
}

func TestByteGate(t *testing.T) {
	for _, tc := range []struct {
		outside int64
		abstain bool
	}{{990, true}, {31, true}, {30, false}, {0, false}} {
		rows := []Example{{Key: "x01", Size: 3}, {Key: "x02", Size: 3}, {Key: "x03", Size: 4}, {Key: "manual", Size: tc.outside}}
		s, err := Compute(context.Background(), fromRows(rows))
		if err != nil || s.Abstain != tc.abstain || s.Matched.Size != 10 {
			t.Fatal(tc, s, err)
		}
	}
}

func TestTimestampEndpointsFollowInstants(t *testing.T) {
	earliest := "2024-01-02T00:00:00Z"
	latest := "2024-01-01T23:59:59-02:00"
	rows := []Example{{Key: earliest, Size: 1}, {Key: latest, Size: 1}, {Key: "2024-01-02T00:00:00.001Z", Size: 1}}
	result, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(result.Top) != 1 {
		t.Fatal(result, err)
	}
	f := result.Top[0].Fields[0]
	if f.Min != earliest || f.Max != latest || f.Statistics.Distinct != 3 {
		t.Fatal(f)
	}
}

func TestDirectoryCategoryAcrossTitles(t *testing.T) {
	var rows []Example
	for _, name := range []string{"The Long Harbor (2019)", "Night Shift Diner (2021)", "Quiet Rivers (2015)", "Glass Orchard (2022)", "Paper Lanterns (2018)"} {
		for _, file := range []string{"poster.jpg", "credits.txt"} {
			rows = append(rows, Example{Key: "TV/" + name + "/" + file, Size: 1})
		}
	}
	result, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(result.Top) != 2 || result.Loose.Measure.Count != 0 {
		t.Fatal(result, err)
	}
	for _, r := range result.Top {
		if r.Measure.Count != 5 || r.Fields[0].Statistics.Distinct != 5 {
			t.Fatal(r)
		}
	}
}

func TestSiblingWideningBeforeRecount(t *testing.T) {
	var sample sampleHeap
	for _, name := range []string{"part-01-20240301.csv", "part-02-20240302.csv", "part-01-20240301.json", "part-02-20240301.json"} {
		sample = append(sample, sampleItem{x: Example{Key: name, Size: 1}})
	}
	models, _ := discoverSample(sample, map[string]bool{})
	if len(models) != 2 {
		t.Fatal(len(models))
	}
	for _, m := range models {
		m.row.Rule = m.predicate()
	}
	widenSiblingFields(models)
	for _, m := range models {
		if strings.HasSuffix(m.path[0].Shape, ".json") && !m.row.Rule.Matches("part-09-20241231.json", 1) {
			t.Fatal(m.row.Rule)
		}
		if m.row.Rule.Matches("other-09-20241231.json", 1) {
			t.Fatal(m.row.Rule)
		}
	}
}

func TestAmbiguousTitleBeyondUnionBudget(t *testing.T) {
	pairs := [][2]string{{"12345", "67890"}, {"2024-10-01", "2024-11-02"}, {"550e8400-e29b-41d4-a716-446655440000", "550e8400-e29b-41d4-a716-446655440001"}}
	var rows []Example
	for _, a := range pairs {
		for _, b := range pairs {
			for _, c := range pairs {
				for _, d := range pairs {
					for i := range 2 {
						rows = append(rows, Example{Key: strings.Join([]string{a[i], b[i], c[i], d[i], "file"}, "/"), Size: 1})
					}
				}
			}
		}
	}
	result, err := Compute(context.Background(), fromRows(rows))
	// The pairs 12345/ and 67890/, 2024-10-01/ and 2024-11-02/, and the two
	// UUIDs each repeat one subtree of 27 shapes, so each pair is a
	// repeated-folder candidate of the template {1}/{2}. An answer cannot
	// tell them apart, so the first ranked of them is the row of
	// its 54 files and the others leave their files to the rows of file
	// names, of which the union budget leaves the one of two files.
	if err != nil || len(result.Top) != 2 || result.Top[0].Template != "{1}/{2}" || result.Top[0].Measure.Count != 54 ||
		result.Top[1].Measure.Count != 2 || result.Loose.Measure.Count != 106 ||
		!slices.Contains(result.Inference.Reasons, "ambiguous_title") {
		t.Fatal(result, err)
	}
	if err := auditFolderSummary(result, fromRows(rows)); err != nil {
		t.Fatal(err)
	}
}

func TestSparseVersionSiblings(t *testing.T) {
	var rows []Example
	for _, version := range []int{0, 3, 9, 39} {
		rows = append(rows, Example{Key: fmt.Sprintf("tool/1.%d.0/tool-1.%d.0.jar", version, version), Size: 1})
	}
	result, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(result.Top) != 1 {
		t.Fatal(result, err)
	}
	got := result.Top[0].Display()
	if got != "tool/1.{A=0,3,9,39}.0/tool-1.{=A}.0.jar" {
		t.Fatal(got)
	}
}
