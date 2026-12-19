// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestLargestFilesOmittedNamePathOrder(t *testing.T) {
	check := func(t *testing.T, got []Example, wantKeys []string) {
		t.Helper()
		if len(got) != len(wantKeys) {
			t.Fatalf("got %d largest files, want %d: %+v", len(got), len(wantKeys), got)
		}
		for i, want := range wantKeys {
			if got[i].Key != want {
				t.Fatalf("largest[%d].Key = %q, want %q (all=%+v)", i, got[i].Key, want, got)
			}
		}
	}

	// A >1024-byte key starting with "z" must not sort ahead of equal-sized
	// shorter keys "a.bin".."d.bin".
	longZ := "z/" + strings.Repeat("x", TemplateKeyBytes) + ".bin"
	rowsZ := []Example{
		{Key: "a.bin", Size: 1000},
		{Key: "b.bin", Size: 1000},
		{Key: "c.bin", Size: 1000},
		{Key: "d.bin", Size: 1000},
		{Key: longZ, Size: 1000},
	}

	t.Run("compute_long_after_short", func(t *testing.T) {
		sum, err := Compute(context.Background(), fromRows(rowsZ))
		if err != nil {
			t.Fatal(err)
		}
		check(t, sum.Largest, []string{"a.bin", "b.bin", "c.bin", "d.bin"})
	})

	t.Run("summarize_long_after_short", func(t *testing.T) {
		s := NewSampler(InferenceSampleK)
		for _, r := range rowsZ {
			if err := s.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
		}
		rules, err := Learn(context.Background(), s, "")
		if err != nil {
			t.Fatal(err)
		}
		estSum, err := rules.Summarize(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		check(t, estSum.Largest, []string{"a.bin", "b.bin", "c.bin", "d.bin"})
	})

	t.Run("count_lanes_long_after_short", func(t *testing.T) {
		s := NewSampler(InferenceSampleK)
		for _, r := range rowsZ {
			if err := s.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
		}
		rules, err := Learn(context.Background(), s, "")
		if err != nil {
			t.Fatal(err)
		}
		c := rules.Count(int64(len(rowsZ)))
		for _, r := range rowsZ {
			l := c.Lane()
			if err := l.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
			if err := c.Fold(l); err != nil {
				t.Fatal(err)
			}
		}
		laneSum, err := c.Summary(context.Background(), scopeOf(t, exampleFiles(rowsZ), ""))
		if err != nil {
			t.Fatal(err)
		}
		check(t, laneSum.Largest, []string{"a.bin", "b.bin", "c.bin", "d.bin"})
	})

	t.Run("compute_long_before_short_preserves_digest", func(t *testing.T) {
		longA := "a/" + strings.Repeat("x", TemplateKeyBytes) + ".bin"
		rowsA := []Example{
			{Key: "b.bin", Size: 1000},
			{Key: "c.bin", Size: 1000},
			{Key: "d.bin", Size: 1000},
			{Key: "e.bin", Size: 1000},
			{Key: longA, Size: 1000},
		}
		sumA, err := Compute(context.Background(), fromRows(rowsA))
		if err != nil {
			t.Fatal(err)
		}
		want := []Example{
			{omitted: digest(longA), Key: "", Size: 1000},
			{Key: "b.bin", Size: 1000},
			{Key: "c.bin", Size: 1000},
			{Key: "d.bin", Size: 1000},
		}
		if !slices.Equal(sumA.Largest, want) {
			t.Fatalf("published Largest = %+v, want %+v", sumA.Largest, want)
		}
	})

	t.Run("scoped_estimate_omitted_both_branches", func(t *testing.T) {
		// Both long keys sort ahead of b.bin..d.bin so both reach Rules.largest:
		// - longSampler (>storedKeyBytes) is omitted by Sampler (exercises prefix strip on orderKey)
		// - longEstimate (>TemplateKeyBytes, <=storedKeyBytes) is kept named by Sampler and omitted by Rules.largest
		longSampler := "s/0/" + strings.Repeat("y", storedKeyBytes) + ".bin"
		longEstimate := "s/a/" + strings.Repeat("x", TemplateKeyBytes) + ".bin"
		scopedRows := []Example{
			{Key: longSampler, Size: 1000},
			{Key: longEstimate, Size: 1000},
			{Key: "s/b.bin", Size: 1000},
			{Key: "s/c.bin", Size: 1000},
			{Key: "s/d.bin", Size: 1000},
		}
		scopedSampler := NewSampler(2) // incomplete sample forces estimate path
		for _, r := range scopedRows {
			if err := scopedSampler.Add(r.Key, r.Size); err != nil {
				t.Fatal(err)
			}
		}
		scopedRules, err := Learn(context.Background(), scopedSampler, "s/")
		if err != nil {
			t.Fatal(err)
		}
		scopedEst, err := scopedRules.Summarize(context.Background(), scopedSampler)
		if err != nil {
			t.Fatal(err)
		}
		if scopedEst.Inference.Estimate == nil {
			t.Fatalf("expected estimate summary, got complete summary: %+v", scopedEst.Inference)
		}
		want := []Example{
			// Sampler digests full key before stripping scope prefix;
			// Rules.largest digests the relative key when omitting a named entry.
			{omitted: digest(longSampler), Key: "", Size: 1000},
			{omitted: digest(strings.TrimPrefix(longEstimate, "s/")), Key: "", Size: 1000},
			{Key: "b.bin", Size: 1000},
			{Key: "c.bin", Size: 1000},
		}
		if !slices.Equal(scopedEst.Largest, want) {
			t.Fatalf("scoped estimate Largest = %+v, want %+v", scopedEst.Largest, want)
		}
	})

	t.Run("scoped_estimate_out_of_scope_omitted_rejected", func(t *testing.T) {
		s := NewSampler(InferenceSampleK)
		if err := s.Add("abc/ok.bin", 10); err != nil {
			t.Fatal(err)
		}
		rules, err := Learn(context.Background(), s, "abc/")
		if err != nil {
			t.Fatal(err)
		}

		// Long out-of-scope omitted key (> storedKeyBytes).
		longBad := NewSampler(2)
		if err := longBad.Add("other/"+strings.Repeat("x", storedKeyBytes)+".bin", 5000); err != nil {
			t.Fatal(err)
		}
		if _, err := rules.largest(longBad); err == nil {
			t.Fatal("expected long out-of-scope omitted orderKey to return an error")
		}

		// Short out-of-scope omitted orderKey (shorter than r.prefix, not a prefix of r.prefix).
		shortBad := NewSampler(2)
		shortBad.largest = []largestEntry{{
			example:  Example{Size: 5000, omitted: digest("x/foo")},
			orderKey: "x/",
		}}
		if _, err := rules.largest(shortBad); err == nil {
			t.Fatal("expected short out-of-scope omitted orderKey to return an error")
		}

		// Empty key (why=="unnamed", orderKey=="") must be rejected under non-empty scope.
		emptyBad := NewSampler(2)
		if err := emptyBad.Add("", 5000); err != nil {
			t.Fatal(err)
		}
		if _, err := rules.largest(emptyBad); err == nil {
			t.Fatal("expected empty omitted key under non-empty scope to return an error")
		}

		// Untruncated folder marker that is a prefix of r.prefix ("a/" under "a/b/")
		// must be rejected rather than misclassified as truncated inside r.prefix.
		nestedS := NewSampler(InferenceSampleK)
		if err := nestedS.Add("a/b/ok.bin", 10); err != nil {
			t.Fatal(err)
		}
		nestedRules, err := Learn(context.Background(), nestedS, "a/b/")
		if err != nil {
			t.Fatal(err)
		}
		parentMarker := NewSampler(2)
		if err := parentMarker.Add("a/", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := nestedRules.largest(parentMarker); err == nil {
			t.Fatal("expected untruncated parent folder marker 'a/' under scope 'a/b/' to return an error")
		}

		// A key genuinely truncated inside a >storedKeyBytes scope prefix is allowed.
		deepPrefix := strings.Repeat("d/", storedKeyBytes/2+2)
		deepRules := &Rules{prefix: deepPrefix}
		deepSampler := NewSampler(2)
		if err := deepSampler.Add(deepPrefix+"file.bin", 5000); err != nil {
			t.Fatal(err)
		}
		gotDeep, err := deepRules.largest(deepSampler)
		if err != nil {
			t.Fatalf("expected truncated in-scope key to succeed, got: %v", err)
		}
		if len(gotDeep) != 1 || gotDeep[0].Key != "" || gotDeep[0].Size != 5000 {
			t.Fatalf("deep largest = %+v, want single omitted 5000B entry", gotDeep)
		}
	})

	t.Run("sampler_merge_partition_invariance_omitted_orderKey", func(t *testing.T) {
		// Partitioning >storedKeyBytes equal-sized files across merged Samplers
		// must produce the exact same largestEntry slice (including orderKey).
		files := []Example{
			{Key: "a/" + strings.Repeat("p", storedKeyBytes) + ".bin", Size: 9000},
			{Key: "b/" + strings.Repeat("q", storedKeyBytes) + ".bin", Size: 9000},
			{Key: "c.bin", Size: 9000},
			{Key: "d.bin", Size: 9000},
			{Key: "z/" + strings.Repeat("r", storedKeyBytes) + ".bin", Size: 9000},
		}
		whole := NewSampler(16)
		for _, f := range files {
			if err := whole.Add(f.Key, f.Size); err != nil {
				t.Fatal(err)
			}
		}
		left, right := NewSampler(16), NewSampler(16)
		for i, f := range files {
			if i%2 == 0 {
				if err := left.Add(f.Key, f.Size); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := right.Add(f.Key, f.Size); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := left.Merge(right); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(left.largest, whole.largest) {
			t.Fatalf("merged largest = %+v, want %+v", left.largest, whole.largest)
		}
	})
}
