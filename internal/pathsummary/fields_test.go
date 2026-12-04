// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDenseRangeAfterDistinctCap(t *testing.T) {
	const paths = 70000
	var lanes [2]fieldCounter
	for n := range paths {
		lanes[n%2].add(strconv.Itoa(n), true, paths, 1)
	}

	lanes[0].merge(lanes[1])
	stats := lanes[0].summary(Evidence{Type: "COUNTER", Complete: true, Min: "0", Max: "69999"})
	if stats.MoreThan != distinctCap || stats.Range != "complete" || stats.IntegerSpan != "70000" || len(stats.Top) != 0 {
		t.Fatalf("dense field after merging alternating lanes: %+v", stats)
	}
}

func TestWideIntegerRange(t *testing.T) {
	// The endpoints straddle a 64-bit boundary. Leading zeros are part of the name.
	prefix := strings.Repeat("0", 128)
	rows := []Example{
		{Key: "id-" + prefix + "18446744073709551615.bin", Size: 1},
		{Key: "id-" + prefix + "18446744073709551616.bin", Size: 1},
	}
	result, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(result.Top) != 1 {
		t.Fatalf("wide counters: %v, %d rows", err, len(result.Top))
	}
	field := result.Top[0].Fields[0]
	if field.Min != prefix+"18446744073709551615" || field.Statistics.Range != "complete" || !strings.Contains(result.Top[0].Display(), "{148 digits}") {
		t.Fatal(field, result.Top[0].Display())
	}
}

func TestCalendarDisplayChecksInteriorValues(t *testing.T) {
	rows := []Example{
		{Key: "log-20240228010000.dat", Size: 1},
		{Key: "log-20240229010000.dat", Size: 1},
		{Key: "log-20240301010000.dat", Size: 1},
	}
	for _, valid := range []bool{true, false} {
		if !valid {
			rows[1].Key = "log-20240230010000.dat"
		}
		result, err := Compute(context.Background(), fromRows(rows))
		if err != nil || len(result.Top) != 1 {
			t.Fatalf("expected one timestamp-shaped rule: %v", err)
		}
		want := "log-{14 digits}.dat"
		if valid {
			want = "log-{times 2024-02-28T01:00:00..2024-03-01T01:00:00 · 3 values}.dat"
		}
		if got := result.Top[0].Display(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestDirectoryFieldCountsNames(t *testing.T) {
	var rows []Example
	for dir, count := range []int{2, 7, 3} {
		for n := range count {
			rows = append(rows, Example{Key: fmt.Sprintf("run-%02d/step-%04d.bin", dir, 10*n), Size: 1})
		}
	}
	result, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(result.Top) != 1 {
		t.Fatalf("expected one run/step rule: %v", err)
	}
	row := result.Top[0]
	want := []ValueFrequency{{"01", 7}, {"02", 3}, {"00", 2}}
	if !slices.Equal(row.Fields[0].Statistics.Top, want) || row.Display() != "run-{00,01,02}/step-{0000..0060 · 7 values}.bin" {
		t.Fatalf("directory counts %+v, table %s", row.Fields[0].Statistics, row.Display())
	}
}

func TestNamedVocabulary(t *testing.T) {
	for input, want := range map[string]string{
		"crawl=autumn": "crawl=autumn",
		"crawl=1..99":  "crawl={1 value}",
	} {
		r, err := Compute(context.Background(), fromRows([]Example{
			{Key: input + "/part-01.bin", Size: 3},
			{Key: input + "/part-02.bin", Size: 5},
		}))
		if err != nil || len(r.Top) != 1 || r.Top[0].Display() != want+"/part-{01,02}.bin" {
			t.Fatalf("%s: %v %+v", input, err, r.Top)
		}
	}
}

func TestCrawlProductPairs(t *testing.T) {
	rows := []Row{
		{Template: "segments/warc/file.warc.gz", Measure: Measure{Count: 19}},
		{Template: "segments/wet/file.warc.wet.gz", Measure: Measure{Count: 20}},
		{Template: "segments/wet/file.warc.gz", Measure: Measure{Count: 2}},
	}
	groups := TableGroups(rows)
	if len(groups) != 2 || !slices.Equal(groups[0], []int{0, 1}) || !slices.Equal(groups[1], []int{2}) {
		t.Fatal(groups)
	}
}
