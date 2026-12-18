// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"strings"
	"testing"
)

func TestCalendarFieldDetails(t *testing.T) {
	// The wire counts integers. None of the 8,869 between December 31
	// and January 1 is a missing day.
	for _, field := range []Evidence{
		{Type: "DATE_COMPACT", Min: "20261231", Max: "20270101"},
		{Type: "COUNTER", Min: "20261231235959", Max: "20270101000000"},
	} {
		field.Complete = true
		field.Statistics = &FieldStatistics{Timestamp: field.Type == "COUNTER", Range: "incomplete", Distinct: 2, Missing: new(int64(8869))}
		detail, _ := fieldDetail(field, 2)
		if strings.Contains(detail, "missing") || !strings.Contains(detail, field.Min+".."+field.Max) {
			t.Errorf("calendar field: %s", detail)
		}
	}
}

func TestShortNumbersMixedWithHexIDs(t *testing.T) {
	keys := []Example{{Key: "part-01.bin", Size: 1}, {Key: "part-02.bin", Size: 1}, {Key: "part-deadbeef.bin", Size: 1}}
	result, err := Compute(t.Context(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Top) != 1 || result.Top[0].Measure.Count != 3 || len(result.Top[0].Fields) != 1 || result.Top[0].Fields[0].Type != "VAR" {
		t.Fatalf("want one mixed field covering all three files, got %+v", result.Top)
	}
}

func TestLeadingCheckpointCoordinate(t *testing.T) {
	for _, sep := range []string{"_", "-"} {
		var files []Example
		for _, n := range []string{"1", "2", "3", "4", "5"} {
			files = append(files, Example{Key: n + sep + "01.bin", Size: 1})
		}
		result, err := Compute(t.Context(), fromRows(files))
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Top) != 1 || result.Top[0].Template != "{1}"+sep+"01.bin" {
			t.Errorf("leading coordinate with %q: got %+v", sep, result.Top)
		}
	}
}

func TestMixedFieldExtrema(t *testing.T) {
	for _, tc := range []struct {
		name, pattern, kind, first, last string
		values                           []string
	}{
		{"hex", "part-%s.bin", "HEX_ID", "0000000a", "99999999", []string{"99999999", "0000000a", "0000000b", "00000100"}},
		{"short and hex", "part-%s.bin", "VAR", "0000000a", "99", []string{"99", "0000000a", "0000000b", "01"}},
		{"partition", "id=%s/file.bin", "VAR", "00098", "9999", []string{"01", "9999", "000ab", "00098"}},
		{"digits only", "id=%s/file.bin", "VAR", "01", "9999", []string{"01", "9999", "00098"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []Example
			for _, value := range tc.values {
				rows = append(rows, Example{Key: fmt.Sprintf(tc.pattern, value), Size: 1})
			}
			result, err := Compute(t.Context(), fromRows(rows))
			if err != nil || len(result.Top) != 1 || len(result.Top[0].Fields) != 1 {
				t.Fatal(err, result.Top)
			}
			f := result.Top[0].Fields[0]
			if f.Type != tc.kind || f.Min != tc.first || f.Max != tc.last {
				t.Errorf("got %s %s..%s, want %s %s..%s", f.Type, f.Min, f.Max, tc.kind, tc.first, tc.last)
			}
		})
	}
}

// A lane that saw only digits may need their byte order after a merge,
// even when it no longer knows each distinct spelling.
func TestMixedFieldAfterDistinctCap(t *testing.T) {
	files := []file{{"part-0000000a.bin", 1}, {"part-99999999.bin", 1}}
	for n := range distinctCap + 1 {
		files = append(files, file{fmt.Sprintf("part-%09d.bin", 100+n), 1})
	}
	files = sortedFiles(files)
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := LearnForCount(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, lanes := range []int{1, 4} {
		result := countOnLanes(t, rules, files, lanes, 3)
		if len(result.Top) != 1 || len(result.Top[0].Fields) != 1 {
			t.Fatal(result.Top)
		}
		f := result.Top[0].Fields[0]
		if f.Min != "0000000a" || f.Max != "99999999" || f.Statistics.MoreThan != distinctCap {
			t.Errorf("%d lanes: %s..%s, want 0000000a..99999999", lanes, f.Min, f.Max)
		}
	}
}
