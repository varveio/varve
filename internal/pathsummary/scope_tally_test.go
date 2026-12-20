// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func TestScopeTally(t *testing.T) {
	inputs := []Example{
		{Key: "", Size: 5},
		{Key: "README.md", Size: 100},
		{Key: "unsized.dat", Size: UnknownLength},
		{Key: "/", Size: 0},
		{Key: "sole/", Size: 0},
		{Key: "nonzero/", Size: 42},
		{Key: "dup/", Size: 0},
		{Key: "dup/", Size: 0},
		{Key: "mixed/", Size: 0},
		{Key: "mixed/a.txt", Size: 20},
		{Key: "nested/sub/b.txt", Size: 30},
		{Key: "mixed/c.txt", Size: UnknownLength},
	}

	wantTotal := Measure{Count: 12, Size: 197, Unsized: 2}
	// Direct includes "", "README.md", "unsized.dat", plus sole-object folders
	// "/", "nonzero/", and "sole/" (but not "dup/" with Count=2 or "mixed/").
	wantDirect := Measure{Count: 6, Size: 147, Unsized: 1}
	wantChildren := []ScopeFolder{
		{Label: "/", Measure: Measure{Count: 1, Size: 0}, SoleObject: true},
		{Label: "dup/", Measure: Measure{Count: 2, Size: 0}, SoleObject: false},
		{Label: "mixed/", Measure: Measure{Count: 3, Size: 20, Unsized: 1}, SoleObject: false},
		{Label: "nested/", Measure: Measure{Count: 1, Size: 30}, SoleObject: false},
		{Label: "nonzero/", Measure: Measure{Count: 1, Size: 42}, SoleObject: true},
		{Label: "sole/", Measure: Measure{Count: 1, Size: 0}, SoleObject: true},
	}

	reversed := slices.Clone(inputs)
	slices.Reverse(reversed)

	for name, seq := range map[string][]Example{"forward": inputs, "reversed": reversed} {
		t.Run(name, func(t *testing.T) {
			var tally ScopeTally
			for _, x := range seq {
				if err := tally.Add(x.Key, x.Size); err != nil {
					t.Fatalf("Add(%q, %d): %v", x.Key, x.Size, err)
				}
			}

			if err := tally.Add("bad.bin", -2); err == nil {
				t.Fatal("expected error for size < UnknownLength")
			}
			if err := tally.Add("huge.bin", math.MaxInt64); !errors.Is(err, ErrSizeOverflow) {
				t.Fatalf("expected ErrSizeOverflow, got %v", err)
			}

			got := tally.Figures()
			if got.Total != wantTotal {
				t.Fatalf("Total = %+v, want %+v", got.Total, wantTotal)
			}
			if got.Direct != wantDirect {
				t.Fatalf("Direct = %+v, want %+v", got.Direct, wantDirect)
			}
			// Children are already sorted by Label deterministically.
			if !slices.Equal(got.Children, wantChildren) {
				t.Fatalf("Children = %+v, want %+v", got.Children, wantChildren)
			}
		})
	}
}

func TestScopeTallyMerge(t *testing.T) {
	inputs := []Example{
		{Key: "", Size: 5},
		{Key: "README.md", Size: 100},
		{Key: "unsized.dat", Size: UnknownLength},
		{Key: "/", Size: 0},
		{Key: "sole/", Size: 0},
		{Key: "nonzero/", Size: 42},
		{Key: "dup/", Size: 0},
		{Key: "dup/", Size: 0},
		{Key: "mixed/", Size: 0},
		{Key: "mixed/a.txt", Size: 20},
		{Key: "nested/sub/b.txt", Size: 30},
		{Key: "mixed/c.txt", Size: UnknownLength},
	}

	var single ScopeTally
	for _, x := range inputs {
		if err := single.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	want := single.Figures()

	// Split across three workers so "dup/" and "mixed/" cross worker boundaries
	// (testing sole-object -> non-sole transition across Merge).
	var w0, w1, w2 ScopeTally
	for i, x := range inputs {
		dst := []*ScopeTally{&w0, &w1, &w2}[i%3]
		if err := dst.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	if err := w0.Merge(nil); err != nil {
		t.Fatalf("Merge(nil): %v", err)
	}
	if err := w0.Merge(&w0); err == nil {
		t.Fatal("expected error merging tally into itself")
	}
	if err := w0.Merge(&w1); err != nil {
		t.Fatalf("Merge(w1): %v", err)
	}
	if err := w0.Merge(&w2); err != nil {
		t.Fatalf("Merge(w2): %v", err)
	}
	got := w0.Figures()
	if got.Total != want.Total || got.Direct != want.Direct || !slices.Equal(got.Children, want.Children) {
		t.Fatalf("merged = %+v, want %+v", got, want)
	}

	// Merging into a zero-value ScopeTally copies children cleanly without aliasing.
	var empty ScopeTally
	if err := empty.Merge(&w0); err != nil {
		t.Fatalf("empty.Merge: %v", err)
	}
	if err := w0.Add("extra/file.txt", 9); err != nil {
		t.Fatal(err)
	}
	gotEmpty := empty.Figures()
	if gotEmpty.Total != want.Total || !slices.Equal(gotEmpty.Children, want.Children) {
		t.Fatalf("empty tally aliased source after merge: %+v", gotEmpty)
	}

	// Overflow leaves receiver untouched.
	var big ScopeTally
	if err := big.Add("a/huge.bin", math.MaxInt64-10); err != nil {
		t.Fatal(err)
	}
	if err := empty.Merge(&big); !errors.Is(err, ErrSizeOverflow) {
		t.Fatalf("expected ErrSizeOverflow, got %v", err)
	}
	afterOverflow := empty.Figures()
	if afterOverflow.Total != want.Total || afterOverflow.Direct != want.Direct || !slices.Equal(afterOverflow.Children, want.Children) {
		t.Fatalf("tally mutated on overflow: %+v, want %+v", afterOverflow, want)
	}
}
