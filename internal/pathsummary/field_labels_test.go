// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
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
