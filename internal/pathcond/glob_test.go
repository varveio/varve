// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"slices"
	"testing"
)

func TestNormalizeAttributeGlob(t *testing.T) {
	tests := []struct {
		name        string
		parts       []string
		wantKind    GlobKind
		wantPrefix  string
		wantBounded bool
		wantParts   []string
	}{
		{
			name:     "empty slice is impossible",
			parts:    nil,
			wantKind: GlobImpossible,
		},
		{
			name:     "embedded NUL in suffix is impossible",
			parts:    []string{"", "\x00suffix"},
			wantKind: GlobImpossible,
		},
		{
			name:     "embedded NUL in prefix is impossible",
			parts:    []string{"pre\x00", ""},
			wantKind: GlobImpossible,
		},
		{
			name:     "invalid UTF-8 is impossible",
			parts:    []string{"", string([]byte{0xff})},
			wantKind: GlobImpossible,
		},
		{
			name:     "single wildcard matches any string",
			parts:    []string{"", ""},
			wantKind: GlobAny,
		},
		{
			name:     "multiple wildcards match any string",
			parts:    []string{"", "", ""},
			wantKind: GlobAny,
		},
		{
			name:        "pure prefix glob",
			parts:       []string{"geo", ""},
			wantKind:    GlobPrefix,
			wantPrefix:  "geo",
			wantBounded: true,
		},
		{
			name:        "unbounded max-rune prefix glob",
			parts:       []string{"\U0010ffff", ""},
			wantKind:    GlobPrefix,
			wantPrefix:  "\U0010ffff",
			wantBounded: false,
		},
		{
			name:        "anchored prefix with trailing literal",
			parts:       []string{"geo", ".bam"},
			wantKind:    GlobAnchored,
			wantPrefix:  "geo",
			wantBounded: true,
			wantParts:   []string{"geo", ".bam"},
		},
		{
			name:      "leading wildcard general glob",
			parts:     []string{"", ".bam"},
			wantKind:  GlobGeneral,
			wantParts: []string{"", ".bam"},
		},
		{
			name:      "single literal without wildcard",
			parts:     []string{"exact"},
			wantKind:  GlobGeneral,
			wantParts: []string{"exact"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeAttributeGlob(tc.parts)
			if got.Kind != tc.wantKind {
				t.Fatalf("NormalizeAttributeGlob(%q).Kind = %v, want %v", tc.parts, got.Kind, tc.wantKind)
			}
			if got.Prefix != tc.wantPrefix {
				t.Errorf("Prefix = %q, want %q", got.Prefix, tc.wantPrefix)
			}
			if got.Bounded != tc.wantBounded {
				t.Errorf("Bounded = %v, want %v", got.Bounded, tc.wantBounded)
			}
			if !slices.Equal(got.Parts, tc.wantParts) {
				t.Errorf("Parts = %q, want %q", got.Parts, tc.wantParts)
			}
		})
	}
}
