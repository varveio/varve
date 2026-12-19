// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"reflect"
	"testing"
)

func TestLessValueTotalOrder(t *testing.T) {
	// Single-digit RFC 3339 hours are accepted by Go's time.RFC3339Nano at
	// both length 19 ("2024-01-01T1:00:00Z") and length >= 20
	// ("2024-01-01T1:00:00.5Z", "2024-01-01T1:00:00+01:00"). Rejecting them
	// consistently in timestampSpelling ensures lessValue defines a strict
	// total order and classOf agrees across all lengths.
	for _, nonTS := range []string{
		"2024-01-01T1:00:00Z",
		"2024-01-01T1:00:00.5Z",
		"2024-01-01T1:00:00+01:00",
	} {
		if classOf(nonTS) != valueText {
			t.Fatalf("classOf(%q) = %d, want valueText", nonTS, classOf(nonTS))
		}
	}

	values := []string{
		"",
		"!",
		"0",
		"00",
		"01",
		"1",
		"2",
		"10",
		"20240101T0100Z",
		"20240101-010000",
		"20240101T010000Z",
		"2024-01-01T1:00:00Z",
		"2024-01-01T1:00:00.5Z",
		"2024-01-01T1:00:00+01:00",
		"2024-01-01T01:00:00Z",
		"2024-01-01T02:00:00Z",
		"2024-01-01T02:00:00+00:00",
		"2024-01-01T03:00:00+01:00",
		"2024-99-99T00:00:00Z",
		"alpha",
		"zzz",
	}

	for _, a := range values {
		if lessValue(a, a) {
			t.Fatalf("lessValue(%q, %q) = true, want false (irreflexive)", a, a)
		}
		for _, b := range values {
			ab := lessValue(a, b)
			ba := lessValue(b, a)
			if a == b {
				if ab || ba {
					t.Fatalf("equal values %q compared less", a)
				}
				continue
			}
			if ab == ba {
				t.Fatalf("lessValue(%q, %q) = %v and lessValue(%q, %q) = %v (must be total and asymmetric)", a, b, ab, b, a, ba)
			}
			for _, c := range values {
				if ab && lessValue(b, c) && !lessValue(a, c) {
					t.Fatalf("non-transitive cycle: %q < %q < %q, but not %q < %q", a, b, c, a, c)
				}
			}
		}
	}
}

func TestMixedFieldEvidencePermutationInvariance(t *testing.T) {
	triples := []string{"2024-01-01T1:00:00Z", "2024-01-01T02:00:00Z", "!"}
	perms := [][]int{
		{0, 1, 2}, {0, 2, 1}, {1, 0, 2},
		{1, 2, 0}, {2, 0, 1}, {2, 1, 0},
	}
	var want Evidence
	for pi, perm := range perms {
		var rows []Example
		for _, idx := range perm {
			rows = append(rows, Example{Key: "ts=" + triples[idx] + "/part-0001.bin", Size: 10})
			rows = append(rows, Example{Key: "ts=" + triples[idx] + "/part-0002.bin", Size: 10})
		}
		sum, err := Compute(context.Background(), fromRows(rows))
		if err != nil {
			t.Fatalf("perm %v: Compute: %v", perm, err)
		}
		if len(sum.Top) != 1 || len(sum.Top[0].Fields) < 1 {
			t.Fatalf("perm %v: unexpected rows: %+v", perm, sum.Top)
		}
		got := sum.Top[0].Fields[0]
		if got.Min != "!" || got.Max != "2024-01-01T1:00:00Z" {
			t.Fatalf("perm %v: mixed field extrema = [%q, %q], want [%q, %q]", perm, got.Min, got.Max, "!", "2024-01-01T1:00:00Z")
		}
		if pi == 0 {
			want = got
		} else if !reflect.DeepEqual(got, want) {
			t.Fatalf("perm %v: Evidence %+v != %+v", perm, got, want)
		}

		s := NewSampler(InferenceSampleK)
		for _, r := range rows {
			if err := s.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
		}
		rules, err := Learn(context.Background(), s, "")
		if err != nil {
			t.Fatal(err)
		}
		c := rules.Count(int64(len(rows)))
		for _, r := range rows {
			lane := c.Lane()
			if err := lane.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
			if err := c.Fold(lane); err != nil {
				t.Fatal(err)
			}
		}
		laneSum, err := c.Summary(context.Background(), scopeOf(t, exampleFiles(rows), ""))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(laneSum.Top[0].Fields[0], want) {
			t.Fatalf("perm %v: lane Evidence %+v != %+v", perm, laneSum.Top[0].Fields[0], want)
		}
	}
}

func FuzzLessValueTotalOrder(f *testing.F) {
	f.Add("2024-01-01T1:00:00Z", "2024-01-01T02:00:00Z", "!")
	f.Add("2024-01-01T1:00:00.5Z", "2024-01-01T02:00:00+01:00", "2024-01-01T01:00:00Z")
	f.Add("01", "1", "20240101T010000Z")
	f.Add("20240101T0100Z", "20240101-120000", "2024-01-01T12:00:00+00:00")

	f.Fuzz(func(t *testing.T, a, b, c string) {
		if lessValue(a, a) || lessValue(b, b) || lessValue(c, c) {
			t.Fatalf("irreflexivity violated for (%q, %q, %q)", a, b, c)
		}
		checkPair := func(x, y string) {
			xy, yx := lessValue(x, y), lessValue(y, x)
			if x == y && (xy || yx) {
				t.Fatalf("equal values %q compared less", x)
			}
			if x != y && xy == yx {
				t.Fatalf("totality/asymmetry violated for (%q, %q): %v, %v", x, y, xy, yx)
			}
		}
		checkPair(a, b)
		checkPair(b, c)
		checkPair(a, c)
		for _, triple := range [][3]string{
			{a, b, c}, {a, c, b}, {b, a, c},
			{b, c, a}, {c, a, b}, {c, b, a},
		} {
			if lessValue(triple[0], triple[1]) && lessValue(triple[1], triple[2]) && !lessValue(triple[0], triple[2]) {
				t.Fatalf("transitivity violated: %q < %q < %q", triple[0], triple[1], triple[2])
			}
		}
	})
}

func exampleFiles(rows []Example) []file {
	out := make([]file, len(rows))
	for i, r := range rows {
		out[i] = file{key: r.Key, size: r.Size}
	}
	return out
}
