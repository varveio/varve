// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"slices"
	"testing"
)

func TestCompareTagValues(t *testing.T) {
	values := []string{"b", "16", "1.0", "A", "-3", "1", "2", "1e1", "a", "", "0x10", ".5"}
	slices.SortFunc(values, compareTagValues)
	want := []string{"-3", ".5", "1", "1.0", "2", "1e1", "16", "", "0x10", "A", "a", "b"}
	if !slices.Equal(values, want) {
		t.Errorf("sorted = %q, want %q", values, want)
	}
	for _, text := range []string{"1e999", "NaN", "inf", "1_000", " 1", "1e-99999"} {
		if _, isNumber := TextNumber(text); isNumber {
			t.Errorf("%q reads as a number", text)
		}
	}
}

// TestCompareTagValuesExactly orders numbers a float64 cannot tell
// apart by their exact value.
func TestCompareTagValuesExactly(t *testing.T) {
	for _, pair := range [][2]string{
		{"9999999999999999999", "10000000000000000001"},
		{"9007199254740992", "9007199254740993"},
		{"0.1", "0.10000000000000001"},
		{"-9223372036854775809", "-9223372036854775808"},
		{"1e-400", "2e-400"},
	} {
		if order := compareTagValues(pair[0], pair[1]); order >= 0 {
			t.Errorf("compareTagValues(%s, %s) = %d, want less", pair[0], pair[1], order)
		}
		if order := compareTagValues(pair[1], pair[0]); order <= 0 {
			t.Errorf("compareTagValues(%s, %s) = %d, want more", pair[1], pair[0], order)
		}
	}
}

func compareTagValues(a, b string) int {
	return NewTagOrder(a).Compare(NewTagOrder(b))
}
