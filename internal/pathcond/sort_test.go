// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestPathQuerySortFieldCategories(t *testing.T) {
	tests := []struct {
		field     PathQuerySortField
		isInstant bool
		isNumber  bool
	}{
		{PathQuerySortPath, false, false},
		{PathQuerySortRegisteredAt, true, false},
		{PathQuerySortObservedAt, true, false},
		{PathQuerySortModifiedAt, true, false},
		{PathQuerySortSize, false, true},
		{PathQuerySortStatsCount, false, true},
		{PathQuerySortSizeBytes, false, true},
		{PathQuerySortAllocatedBytes, false, true},
		{PathQuerySortShownBytes, false, true},
		{PathQuerySortFileCount, false, true},
		{PathQuerySortAttribute, false, false},
		{PathQuerySortTag, false, false},
	}

	for _, test := range tests {
		if got := test.field.IsInstant(); got != test.isInstant {
			t.Errorf("%q.IsInstant() = %t, want %t", test.field, got, test.isInstant)
		}
		if got := test.field.IsNumber(); got != test.isNumber {
			t.Errorf("%q.IsNumber() = %t, want %t", test.field, got, test.isNumber)
		}
	}
}

func TestCompareSortValues(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t0Zone := t0.In(time.FixedZone("UTC+2", 2*3600))
	t1 := t0.Add(time.Microsecond)

	tests := []struct {
		name  string
		left  any
		right any
		want  int
	}{
		{"nil nil", nil, nil, 0},
		{"nil vs int", nil, int64(1), 1},
		{"int vs nil", int64(1), nil, -1},
		{"int equal", int64(7), int64(7), 0},
		{"int less", int64(-3), int64(2), -1},
		{"float equal", float64(1.5), float64(1.5), 0},
		{"float less", float64(-1.5), float64(1.5), -1},
		{"exact int64 vs float64 2^53 equal", int64(1 << 53), float64(1 << 53), 0},
		{"exact int64 2^53+1 > float64 2^53", int64((1 << 53) + 1), float64(1 << 53), 1},
		{"exact maxInt64 > largest float64 below 2^63", int64(math.MaxInt64), float64(9223372036854774784.0), 1},
		{"exact minInt64 == float64 minInt64", int64(math.MinInt64), float64(math.MinInt64), 0},
		{"float below minInt64 < minInt64", float64(-1e30), int64(math.MinInt64), -1},
		{"float at 2^63 > maxInt64", float64(math.Exp2(63)), int64(math.MaxInt64), 1},
		{"negative fraction -1.5 < -1", float64(-1.5), int64(-1), -1},
		{"negative fraction -1.5 > -2", float64(-1.5), int64(-2), 1},
		{"negative half -0.5 < 0", float64(-0.5), int64(0), -1},
		{"positive half 0.5 > 0", float64(0.5), int64(0), 1},
		{"negative zero == 0", math.Copysign(0, -1), int64(0), 0},
		{"int before string", int64(999), "", -1},
		{"float before string", float64(999.5), "0", -1},
		{"string byte order", "B", "a", -1},
		{"string equal", "alpha", "alpha", 0},
		{"time earlier", t0, t1, -1},
		{"time equal across zones", t0, t0Zone, 0},
		{"tag numeric before text", NewTagOrder("10"), NewTagOrder("a"), -1},
		{"tag numeric order", NewTagOrder("2"), NewTagOrder("10"), -1},
		{"tag equal numeric by bytes", NewTagOrder("1"), NewTagOrder("1.0"), -1},
	}

	for _, test := range tests {
		if got := CompareSortValues(test.left, test.right); got != test.want {
			t.Errorf("%s: CompareSortValues(%v, %v) = %d, want %d", test.name, test.left, test.right, got, test.want)
		}
		if got := CompareSortValues(test.right, test.left); got != -test.want {
			t.Errorf("%s (swapped): CompareSortValues(%v, %v) = %d, want %d", test.name, test.right, test.left, got, -test.want)
		}
	}
}

func TestCompareSortedRow(t *testing.T) {
	tests := []struct {
		name         string
		leftKey      any
		rightKey     any
		descending   bool
		storageOrder int
		leftPath     string
		rightPath    string
		want         int
	}{
		{"ascending key", int64(1), int64(2), false, 1, "z", "a", -1},
		{"descending key", int64(1), int64(2), true, -1, "a", "z", 1},
		{"null last ascending", nil, int64(1), false, -1, "a", "z", 1},
		{"null last descending", nil, int64(1), true, -1, "a", "z", 1},
		{"non-null before null descending", int64(1), nil, true, 1, "z", "a", -1},
		{"tie on key uses storage ascending when descending", int64(5), int64(5), true, -1, "z", "a", -1},
		{"tie on key and storage uses path ascending when descending", int64(5), int64(5), true, 0, "a", "b", -1},
		{"both null tie-breaks by storage then path", nil, nil, true, 0, "b", "a", 1},
		{"tag order descending", NewTagOrder("2"), NewTagOrder("10"), true, 0, "a", "b", 1},
	}

	for _, test := range tests {
		got := CompareSortedRow(test.leftKey, test.rightKey, test.descending, test.storageOrder, test.leftPath, test.rightPath)
		if got != test.want {
			t.Errorf("%s: CompareSortedRow = %d, want %d", test.name, got, test.want)
		}
	}
}

func TestSortKeyConversion(t *testing.T) {
	instant := time.Date(2026, 6, 15, 10, 20, 30, 0, time.UTC)
	number := int64(42)

	t.Run("round trip", func(t *testing.T) {
		tests := []struct {
			name    string
			field   PathQuerySortField
			key     PathQuerySortKey
			wantVal any
			present bool
		}{
			{"instant", PathQuerySortObservedAt, PathQuerySortKey{Time: &instant}, instant, true},
			{"instant null", PathQuerySortObservedAt, PathQuerySortKey{}, nil, false},
			{"number", PathQuerySortSize, PathQuerySortKey{Number: &number}, number, true},
			{"number null", PathQuerySortSize, PathQuerySortKey{}, nil, false},
			{"attribute float", PathQuerySortAttribute, PathQuerySortKey{Value: float64(3.5)}, float64(3.5), true},
			{"attribute string", PathQuerySortAttribute, PathQuerySortKey{Value: "ok"}, "ok", true},
			{"attribute null", PathQuerySortAttribute, PathQuerySortKey{}, nil, false},
			{"tag", PathQuerySortTag, PathQuerySortKey{Value: "16"}, NewTagOrder("16"), true},
			{"tag null", PathQuerySortTag, PathQuerySortKey{}, nil, false},
			{"path", PathQuerySortPath, PathQuerySortKey{Number: &number}, nil, false},
		}

		for _, test := range tests {
			val, present := SortKeyValue(test.field, test.key)
			if present != test.present {
				t.Fatalf("%s: present = %t, want %t", test.name, present, test.present)
			}
			if !present {
				if val != nil {
					t.Errorf("%s: val = %v, want nil", test.name, val)
				}
				continue
			}
			if CompareSortValues(val, test.wantVal) != 0 {
				t.Errorf("%s: SortKeyValue = %#v, want %#v", test.name, val, test.wantVal)
			}
			back, err := SortKeyFromValue(test.field, val)
			if err != nil {
				t.Fatalf("%s: SortKeyFromValue(%#v) = %v", test.name, val, err)
			}
			backVal, backPresent := SortKeyValue(test.field, back)
			if !backPresent || CompareSortValues(backVal, test.wantVal) != 0 {
				t.Errorf("%s: round trip = (%#v, %t), want (%#v, true)", test.name, backVal, backPresent, test.wantVal)
			}
		}
	})

	t.Run("coercions and null", func(t *testing.T) {
		if key, err := SortKeyFromValue(PathQuerySortAttribute, int64(9)); err != nil || key.Value != float64(9) {
			t.Errorf("attribute int64 = (%+v, %v), want Value=float64(9)", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortAttribute, json.Number("1.5")); err != nil || key.Value != float64(1.5) {
			t.Errorf("attribute json.Number = (%+v, %v), want Value=float64(1.5)", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortAttribute, []byte("abc")); err != nil || key.Value != "abc" {
			t.Errorf("attribute []byte = (%+v, %v), want Value=abc", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortAttribute, []string{"z", "a", "m"}); err != nil || key.Value != "a" {
			t.Errorf("attribute []string = (%+v, %v), want Value=a", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortAttribute, []string{"only"}); err != nil || key.Value != "only" {
			t.Errorf("attribute singleton []string = (%+v, %v), want Value=only", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortAttribute, []any{"beta", "alpha"}); err != nil || key.Value != "alpha" {
			t.Errorf("attribute []any = (%+v, %v), want Value=alpha", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortTag, []byte("v1")); err != nil || key.Value != "v1" {
			t.Errorf("tag []byte = (%+v, %v), want Value=v1", key, err)
		}
		if key, err := SortKeyFromValue(PathQuerySortSize, nil); err != nil || key != (PathQuerySortKey{}) {
			t.Errorf("nil = (%+v, %v), want zero key", key, err)
		}
	})

	t.Run("string set sorts by smallest member in both directions", func(t *testing.T) {
		// Row A has ["b", "z"] -> min "b"; Row B has ["a", "y"] -> min "a".
		// Even in DESC, CompareSortedRow compares "b" vs "a" (not "z" vs "y").
		keyA, err := SortKeyFromValue(PathQuerySortAttribute, []string{"b", "z"})
		if err != nil {
			t.Fatal(err)
		}
		keyB, err := SortKeyFromValue(PathQuerySortAttribute, []string{"a", "y"})
		if err != nil {
			t.Fatal(err)
		}
		valA, _ := SortKeyValue(PathQuerySortAttribute, keyA)
		valB, _ := SortKeyValue(PathQuerySortAttribute, keyB)
		if got := CompareSortedRow(valA, valB, false, 0, "p1", "p2"); got <= 0 {
			t.Errorf("ASC [b,z] vs [a,y] = %d, want > 0", got)
		}
		if got := CompareSortedRow(valA, valB, true, 0, "p1", "p2"); got >= 0 {
			t.Errorf("DESC [b,z] vs [a,y] = %d, want < 0 (smallest member b > a)", got)
		}
	})

	t.Run("invalid types", func(t *testing.T) {
		for _, test := range []struct {
			field PathQuerySortField
			raw   any
		}{
			{PathQuerySortAttribute, true},
			{PathQuerySortAttribute, []string{}},
			{PathQuerySortAttribute, []any{}},
			{PathQuerySortAttribute, []any{"a", 1.0}},
			{PathQuerySortAttribute, json.Number("not-a-number")},
			{PathQuerySortTag, int64(1)},
			{PathQuerySortSize, "10"},
			{PathQuerySortObservedAt, "2026-01-01T00:00:00Z"},
			{PathQuerySortPath, "a"},
		} {
			if _, err := SortKeyFromValue(test.field, test.raw); err == nil {
				t.Errorf("SortKeyFromValue(%q, %T) = nil, want error", test.field, test.raw)
			}
		}
	})
}
