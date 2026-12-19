// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"math"
	"math/big"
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

func TestCrawlProductDirectoriesStaySeparate(t *testing.T) {
	rows := []Row{
		{Template: "segments/warc/file.warc.gz", Measure: Measure{Count: 19}},
		{Template: "segments/wet/file.warc.wet.gz", Measure: Measure{Count: 20}},
		{Template: "segments/wet/file.warc.gz", Measure: Measure{Count: 2}},
	}
	groups := TableGroups(rows)
	if len(groups) != 3 || !slices.Equal(groups[0], []int{0}) || !slices.Equal(groups[1], []int{1}) || !slices.Equal(groups[2], []int{2}) {
		t.Fatal(groups)
	}
}

func TestRangeEvidenceIsBounded(t *testing.T) {
	// A count whose files are unknown proves no gap from how far apart two
	// values are: values 4,096 apart would each keep a chunk of their own.
	const paths = 2_000_000
	var c fieldCounter
	for i := range paths {
		c.add(strconv.Itoa(4096*i), true, math.MaxInt64, 1)
	}
	if len(c.chunks) > rangeChunks {
		t.Fatalf("%d values kept %d chunks", paths, len(c.chunks))
	}
	// The range holds more numbers than there are files: some are missing,
	// though how many is not known.
	stats := c.summary(Evidence{Type: "COUNTER", Complete: true, Min: "0", Max: strconv.Itoa(4096 * (paths - 1))})
	if stats.Range != "incomplete" || stats.Missing != nil {
		t.Fatalf("sparse field: %+v", stats)
	}
}

// A dense range past the bound is not checked; one within it is.
func TestDenseRangeIsCheckedToTheBound(t *testing.T) {
	for _, numbers := range []int{rangeChunks * 4096, rangeChunks*4096 + 1} {
		var c fieldCounter
		for n := range numbers {
			c.add(strconv.Itoa(n), true, math.MaxInt64, 1)
		}
		stats := c.summary(Evidence{Type: "COUNTER", Complete: true, Min: "0", Max: strconv.Itoa(numbers - 1)})
		want := "complete"
		if numbers > rangeChunks*4096 {
			want = "unchecked"
		}
		if stats.Range != want || (want == "complete") != (stats.Missing != nil && *stats.Missing == 0) {
			t.Errorf("%d numbers: %+v, want %s", numbers, stats, want)
		}
	}
}

// The numbers missing are counted exactly from the values while every one
// is kept, a number spelled two ways counting once, and from the chunks
// past that.
func TestMissingNumbersAreCountedExactly(t *testing.T) {
	count := func(values []string) *FieldStatistics {
		// Of files not known, so that no gap is proven from how far
		// apart two values are, which gives the chunks up.
		var c fieldCounter
		for _, v := range values {
			c.add(v, true, math.MaxInt64, 1)
		}
		return c.summary(Evidence{Type: "COUNTER", Complete: true, Min: values[0], Max: values[len(values)-1]})
	}
	if stats := count([]string{"1", "2", "3", "5", "8", "13"}); stats.Range != "incomplete" || stats.Missing == nil || *stats.Missing != 7 {
		t.Errorf("1..13: %+v, want 7 missing", stats)
	}
	// 01 and 1 are one number: 2 and 3 are missing, not one number.
	if stats := count([]string{"01", "1", "4"}); stats.Range != "incomplete" || stats.Missing == nil || *stats.Missing != 2 {
		t.Errorf("01, 1, 4: %+v, want 2 missing", stats)
	}

	var values []string
	for n := range 10_000 {
		if n != 17 && n != 500 && n != 9_000 {
			values = append(values, strconv.Itoa(n))
		}
	}
	if stats := count(values); stats.MoreThan == 0 || stats.Range != "incomplete" || stats.Missing == nil || *stats.Missing != 3 {
		t.Errorf("0..9999 but three: %+v, want 3 missing", stats)
	}
}

func TestFieldCounterMergeAdoptsAnchor(t *testing.T) {
	// Merging a populated counter into an empty receiver adopts the source
	// anchor so any post-merge add near those numbers does not trigger a false
	// gap overflow against anchor 0.
	const base = 20260101000000
	var lane fieldCounter
	for i := range 5 {
		lane.add(strconv.Itoa(base+i), true, 100, 1)
	}

	var merged fieldCounter
	merged.merge(lane)
	merged.add(strconv.Itoa(base+5), true, 100, 1)

	stats := merged.summary(Evidence{
		Type:     "COUNTER",
		Complete: true,
		Min:      strconv.Itoa(base),
		Max:      strconv.Itoa(base + 5),
	})
	if merged.unchecked || stats.Range != "complete" {
		t.Fatalf("merged counter unexpectedly unchecked=%v, stats=%+v", merged.unchecked, stats)
	}
}

func TestParseUint64ResidueMatchesBigInt(t *testing.T) {
	mod := new(big.Int).Lsh(big.NewInt(1), 64)
	cases := []string{
		"0",
		"000000",
		"42",
		"18446744073709551615",
		"18446744073709551616",
		"18446744073709551658",
		"36893488147419103231",
		strings.Repeat("9", 200),
		strings.Repeat("0", 128) + "18446744073709551616",
	}
	for _, s := range cases {
		got, ok := parseUint64Residue(s)
		if !ok {
			t.Fatalf("parseUint64Residue(%q) returned !ok", s)
		}
		bigVal, _ := new(big.Int).SetString(s, 10)
		want := new(big.Int).Mod(bigVal, mod).Uint64()
		if got != want {
			t.Fatalf("parseUint64Residue(%q) = %d, want %d", s, got, want)
		}
	}
	for _, bad := range []string{"", "-1", "+1", "12a", " 1"} {
		if _, ok := parseUint64Residue(bad); ok {
			t.Fatalf("parseUint64Residue(%q) = ok, want false", bad)
		}
	}
}

func FuzzParseUint64Residue(f *testing.F) {
	f.Add("0")
	f.Add("18446744073709551615")
	f.Add("18446744073709551616")
	f.Add(strings.Repeat("9", 64))
	f.Add("-1")

	mod := new(big.Int).Lsh(big.NewInt(1), 64)
	f.Fuzz(func(t *testing.T, s string) {
		got, ok := parseUint64Residue(s)
		wantOK := digits(s)
		if ok != wantOK {
			t.Fatalf("parseUint64Residue(%q) ok=%v, want %v", s, ok, wantOK)
		}
		if !ok {
			return
		}
		bigVal, parsed := new(big.Int).SetString(s, 10)
		if !parsed {
			t.Fatalf("big.Int failed to parse digit string %q", s)
		}
		want := new(big.Int).Mod(bigVal, mod).Uint64()
		if got != want {
			t.Fatalf("parseUint64Residue(%q) = %d, want %d", s, got, want)
		}
	})
}
