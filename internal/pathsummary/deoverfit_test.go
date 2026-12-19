// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"testing"
)

func TestSuffixWithFormatDigits(t *testing.T) {
	accepted := map[string]string{
		"app-01.tar.gz.sha256": ".sha256",
		"app-01.tar.gz.sha512": ".sha512",
		"app-01.tar.gz.sha384": ".sha384",
		"app-01.tar.gz.sha224": ".sha224",
		"app-01.tar.gz.SHA256": ".SHA256",
		"app-01.blake2b":       ".blake2b",
		"app-01.blake2s":       ".blake2s",
		"app-01.blake3":        ".blake3",
		"data.sqlite3":         ".sqlite3",
		"payload.base64":       ".base64",
		"digest.xxh128":        ".xxh128",
		"frame.crc32c":         ".crc32c",
	}
	for name, want := range accepted {
		if got := suffix(name); got != want {
			t.Errorf("suffix(%q) = %q, want %q", name, got, want)
		}
	}

	rejected := []string{
		"file.part01",
		"file.chunk001",
		"file.shard0",
		"file.a1b2c3",
		"file.r1i1p1f1",
		"file.run2025",
		"file.rev1234",
		"file.01part",
		"file.a1b2c3d4",
		"file.deadbeef",
	}
	for _, name := range rejected {
		if got := suffix(name); got != "" {
			t.Errorf("suffix(%q) = %q, want empty", name, got)
		}
	}
}

func TestChecksumSidecarsFoldWithoutSplittingNumbers(t *testing.T) {
	var in []Example
	for i := 1; i <= 4; i++ {
		base := fmt.Sprintf("releases/app-%02d.tar.gz", i)
		in = append(in,
			Example{Key: base, Size: 1000},
			Example{Key: base + ".sha256", Size: 64},
			Example{Key: base + ".sha512", Size: 128},
		)
	}
	s := checkedSummary(t, in)
	if len(s.Top) != 3 {
		t.Fatalf("got %d rows %v, want 3", len(s.Top), rowTitles(s))
	}
	groups := TableGroups(s.Top)
	if len(groups) != 1 || len(groups[0]) != 3 {
		t.Fatalf("got %d groups (%v), want 1 group of 3 rows", len(groups), rowTitles(s))
	}
	for _, r := range s.Top {
		if len(r.Fields) != 1 {
			t.Errorf("row %q has %d fields, want 1 (checksum digits must not become a capture)", r.Display(), len(r.Fields))
		}
	}
}

func TestAllLetterLeafWordsNotHexID(t *testing.T) {
	var in []Example
	for i := 1; i <= 8; i++ {
		in = append(in,
			Example{Key: fmt.Sprintf("dir/run-%02d/deadbeef.txt", i), Size: 100},
			Example{Key: fmt.Sprintf("dir/run-%02d/cafebabe.txt", i), Size: 100},
		)
	}
	s := checkedSummary(t, in)
	checkRows(t, s,
		"8 dir/run-{01..08}/cafebabe.txt",
		"8 dir/run-{01..08}/deadbeef.txt",
	)
}

func TestPlateCoordinatesNotSplitAsHexShards(t *testing.T) {
	var in []Example
	for row := 'A'; row <= 'H'; row++ {
		for col := 1; col <= 12; col++ {
			in = append(in, Example{Key: fmt.Sprintf("plate/%c%02d/img.tif", row, col), Size: 100})
		}
	}
	s := checkedSummary(t, in)
	var want []string
	for row := 'A'; row <= 'H'; row++ {
		want = append(want, fmt.Sprintf("12 plate/%c{01..12}/img.tif", row))
	}
	checkRows(t, s, want...)
}

func TestShortHexRouteDisjointFromSiblingHexShard(t *testing.T) {
	// Real 3-char hex shards (including a01, b02 alongside digit-only 000, 001
	// and mixed fff) alongside 4-char letter+digits folders (a001..a006).
	// The a{counter} rule must carry HexMask so a01 matches only the hex shard.
	var in []Example
	for _, shard := range []string{"000", "001", "a01", "b02", "c3d", "fff"} {
		in = append(in, Example{Key: fmt.Sprintf("store/%s/obj.bin", shard), Size: 100})
	}
	for i := 1; i <= 6; i++ {
		in = append(in, Example{Key: fmt.Sprintf("store/a%03d/obj.bin", i), Size: 100})
	}
	s := checkedSummary(t, in)
	if s.Loose.Measure.Count != 0 {
		t.Fatalf("unexpected loose count %d in %v", s.Loose.Measure.Count, rowTitles(s))
	}
	checkRows(t, s,
		"6 store/a{001..006}/obj.bin",
		"6 store/{hex}/obj.bin",
	)
}

func TestGregorianDatesAndYearRange(t *testing.T) {
	validDates := []string{
		"1900-01-01",
		"2000-02-29",
		"2024-02-29",
		"2025-04-30",
		"2100-01-01",
		"2199-12-31",
		"20240229",
		"21000101",
	}
	for _, s := range validDates {
		if !plausible(s) {
			t.Errorf("plausible(%q) = false, want true", s)
		}
	}

	invalidDates := []string{
		"1899-12-31",
		"2200-01-01",
		"2025-02-29",
		"2100-02-29",
		"2025-02-31",
		"2025-04-31",
		"2025-13-01",
		"2025-00-10",
		"20250229",
		"21000229",
		"20250231",
	}
	for _, s := range invalidDates {
		if plausible(s) {
			t.Errorf("plausible(%q) = true, want false", s)
		}
	}

	// Dates crossing 2100 unify into one DATE_ISO pattern.
	var across2100 []Example
	for y := 2098; y <= 2102; y++ {
		across2100 = append(across2100, Example{Key: fmt.Sprintf("cmip/tas_%d-01-01.nc", y), Size: 1000})
	}
	s := checkedSummary(t, across2100)
	checkRows(t, s, "5 cmip/tas_{2098-01-01..2102-01-01 · 5 values}.nc")
	if got := s.Top[0].Fields[0].Type; got != "DATE_ISO" {
		t.Errorf("field type = %q, want %q", got, "DATE_ISO")
	}

	// Impossible date 2025-02-31 is rejected from the date pattern.
	feb := keysOf(
		"logs/2025-02-26.log",
		"logs/2025-02-27.log",
		"logs/2025-02-28.log",
		"logs/2025-02-31.log",
	)
	sf := checkedSummary(t, feb)
	checkRows(t, sf, "3 logs/{2025-02-26,2025-02-27,2025-02-28}.log")
	if sf.Loose.Measure.Count != 1 {
		t.Fatalf("loose count = %d, want 1", sf.Loose.Measure.Count)
	}
}
