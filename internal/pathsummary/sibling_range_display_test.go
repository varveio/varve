// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Exercise the public row and suffix titles with exact, independently known
// sets. The same folder and leaf capture also exercise the equality rendering.
func TestSparseRangeParity(t *testing.T) {
	cases := [][]int{{11, 20}, {1, 2}, {1, 2, 3}, {1, 2, 3, 4}, {1, 2, 4, 8, 16, 32}}
	var capped []int
	for i := range distinctCap + 1 {
		capped = append(capped, 2*i)
	}
	cases = append(cases, capped)
	bare := regexp.MustCompile(`\{(?:[A-Z]=)?[0-9]+\.\.[0-9]+\}`)
	for _, values := range cases {
		t.Run(fmt.Sprintf("%d_%d", len(values), values[0]), func(t *testing.T) {
			var input []Example
			for _, n := range values {
				for _, ext := range []string{".bam", ".bam.bai"} {
					input = append(input, Example{Key: fmt.Sprintf("sample-%02d/chrom%02d%s", n, n, ext), Size: 1})
				}
			}
			r, err := Compute(context.Background(), fromRows(input))
			if err != nil || len(r.Top) != 2 || len(TableGroups(r.Top)) != 1 {
				t.Fatal(err, r.Top)
			}
			for _, row := range r.Top {
				folded, _ := row.FoldedTitle()
				for _, title := range []string{row.Display(), folded} {
					if bare.MatchString(title) || !strings.Contains(title, "chrom{=A}") {
						t.Fatal(title)
					}
					if values[0] == 11 && !strings.Contains(title, "{A=11,20}") {
						t.Fatal(title)
					}
				}
				if values[0] == 11 {
					f := row.Fields[1]
					f.SameAsField = 0
					if fieldDisplay(f) != "{11,20}" || f.Statistics.Distinct != 2 {
						t.Fatal(f)
					}
				}
			}
		})
	}
}

// An older producer may omit the statistics or their vocabulary. An endpoint
// pair alone is insufficient evidence for displaying an unqualified range.
func TestRangeWithoutVocabulary(t *testing.T) {
	for _, field := range []Evidence{
		{Type: "COUNTER", Min: "11", Max: "20"},
		{Type: "YEAR", Min: "2001", Max: "2011"},
		{Type: "DATE_COMPACT", Min: "20250301", Max: "20250628"},
		{Type: "DATE_ISO", Min: "2025-03-01", Max: "2025-06-28"},
		{Type: "ISO_TIMESTAMP", Min: "2025-03-01T00:00:00Z", Max: "2025-06-28T00:00:00Z"},
		{Type: "LOCAL_TIMESTAMP", Min: "20250301-000000", Max: "20250628-000000"},
	} {
		field.Complete = true
		for _, st := range []*FieldStatistics{nil, {}, {Distinct: 4}} {
			field.Statistics = st
			if got := fieldDisplay(field); strings.Contains(got, "..") && !strings.Contains(got, " · ") {
				t.Fatalf("%s %+v: %s", field.Type, st, got)
			}
		}
	}
}

func TestSiblingCountersRecount(t *testing.T) {
	var input []Example
	for i := 1; i <= 12; i++ {
		for _, step := range []string{"000500", "001000"} {
			input = append(input, Example{Key: fmt.Sprintf("model/run_%d/ckpt-%s.pt", i, step), Size: int64(i)})
		}
	}
	for i := 1; i <= 4; i++ {
		for _, s := range []string{"A", "B", "C"} {
			input = append(input, Example{Key: "sensor-" + s + "-" + strconv.Itoa(i) + ".csv", Size: 1})
		}
		input = append(input, Example{Key: fmt.Sprintf("counter-%d.csv", i), Size: 1})
	}
	stray := Example{Key: "model/run_3 (old)/ckpt-000500.pt", Size: 555}
	input = append(input, stray)
	r, err := Compute(t.Context(), fromRows(input))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.AuditBucket(fromRows(input)); err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"model/run_{1..12}/ckpt-{000500,001000}.pt": 156, "sensor-{A,B,C}-{1,2,3,4}.csv": 12, "counter-{1,2,3,4}.csv": 4}
	for _, row := range r.Top {
		if row.Measure.Size != want[row.Display()] {
			t.Fatal(row.Display(), row.Measure)
		}
		delete(want, row.Display())
	}
	if len(want) > 0 || r.Loose.Measure.Count != 1 || !slices.ContainsFunc(r.Loose.Sample, func(x Example) bool { return x.Key == stray.Key && x.Size == 555 }) {
		t.Fatal(want, r.Loose)
	}
}

func TestCalendarRangeSpelling(t *testing.T) {
	for _, dashed := range []bool{true, false} {
		for _, skip := range []bool{true, false} {
			var input []Example
			dates := []string{"2025-02-26", "2025-02-27", "2025-02-28", "2025-03-01", "2025-03-02", "2025-03-03"}
			for i, d := range dates {
				if skip && i == 2 {
					continue
				}
				if !dashed {
					d = strings.ReplaceAll(d, "-", "")
				}
				input = append(input, Example{Key: "app-" + d + ".log", Size: 1})
			}
			r, err := Compute(context.Background(), fromRows(input))
			if err != nil || len(r.Top) != 1 {
				t.Fatal(err, r.Top)
			}
			want := "app-{2025-02-26..2025-03-03"
			if !dashed {
				want = "app-{20250226..20250303"
			}
			if skip {
				want += " · 5 values"
			}
			if got := r.Top[0].Display(); got != want+"}.log" {
				t.Fatal(got)
			}
			data, err := EncodeStored(r)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := DecodeStored(data)
			if err != nil {
				t.Fatal(err)
			}
			if got := stored.Top[0].Display(); got != want+"}.log" {
				t.Fatalf("stored date range: %s", got)
			}
		}
	}
}

func TestAbstentionCountsOnlyDisplayedFamilyForGuidance(t *testing.T) {
	for _, size := range []int64{10, 200} {
		input := []Example{{Key: "primary/a", Size: 100}}
		for i := range 4 {
			input = append(input, Example{Key: fmt.Sprintf("primary/item-%03d.bin", i), Size: size})
		}
		for _, name := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight"} {
			input = append(input, Example{Key: "other/" + name, Size: 50})
		}
		r, err := Compute(context.Background(), fromRows(input))
		if err != nil || !r.Abstain {
			t.Fatal(err, r)
		}
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var wire Summary
		if err = json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		wire.hidden = r.hidden // The rules that are not shown are not on the wire.
		if err = wire.AuditBucket(fromRows(input)); err != nil {
			t.Fatal(err)
		}
		if err = r.AuditBucket(fromRows(input)); err != nil {
			t.Fatal(err)
		}
		shown := int64(0)
		if size == 200 {
			shown = 800
		}
		if len(r.UncoveredBranches) != 2 || r.UncoveredBranches[0].Name != "other" || r.UncoveredBranches[1].Name != "primary" || r.UncoveredBranches[1].Covered.Size != shown {
			t.Fatal(r.UncoveredBranches)
		}
	}
}
