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
