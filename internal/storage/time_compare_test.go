// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"
	"time"
)

func TestCompareTimes(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	earlier := base.Add(-time.Nanosecond)
	later := base.Add(time.Nanosecond)
	sameInEast := base.In(time.FixedZone("east", 2*60*60))
	now := time.Now()
	nowWallOnly := now.Round(0)

	cases := []struct {
		name string
		a, b *time.Time
		want TimeComparison
	}{
		{name: "both absent", a: nil, b: nil, want: TimeUnknown},
		{name: "left absent", a: nil, b: &base, want: TimeUnknown},
		{name: "right absent", a: &base, b: nil, want: TimeUnknown},
		{name: "earlier", a: &earlier, b: &base, want: TimeEarlier},
		{name: "equal UTC", a: &base, b: new(base), want: TimeEqual},
		{name: "equal across zones", a: &base, b: &sameInEast, want: TimeEqual},
		{name: "equal monotonic and wall-only", a: &now, b: &nowWallOnly, want: TimeEqual},
		{name: "later", a: &later, b: &base, want: TimeLater},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompareTimes(tc.a, tc.b); got != tc.want {
				t.Errorf("CompareTimes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTimeComparisonString(t *testing.T) {
	cases := []struct {
		value TimeComparison
		want  string
	}{
		{TimeUnknown, "unknown"},
		{TimeEarlier, "earlier"},
		{TimeEqual, "equal"},
		{TimeLater, "later"},
		{TimeComparison(99), "invalid"},
	}

	for _, tc := range cases {
		if got := tc.value.String(); got != tc.want {
			t.Errorf("TimeComparison(%d).String() = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestFirstObservationReplaces(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	earlier := base.Add(-time.Second)
	later := base.Add(time.Second)
	sameInEast := base.In(time.FixedZone("east", 2*60*60))

	cases := []struct {
		name       string
		stored     *time.Time
		observedAt time.Time
		replace    bool
		want       bool
	}{
		{name: "unobserved without replace", stored: nil, observedAt: base, replace: false, want: true},
		{name: "unobserved with replace", stored: nil, observedAt: base, replace: true, want: true},
		{name: "older stored without replace", stored: &earlier, observedAt: base, replace: false, want: false},
		{name: "older stored with replace", stored: &earlier, observedAt: base, replace: true, want: true},
		{name: "equal stored without replace", stored: &base, observedAt: base, replace: false, want: false},
		{name: "equal stored with replace", stored: &base, observedAt: base, replace: true, want: true},
		{name: "equal stored across zones with replace", stored: &base, observedAt: sameInEast, replace: true, want: true},
		{name: "newer stored without replace", stored: &later, observedAt: base, replace: false, want: false},
		{name: "newer stored with replace", stored: &later, observedAt: base, replace: true, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FirstObservationReplaces(tc.stored, tc.observedAt, tc.replace); got != tc.want {
				t.Errorf("FirstObservationReplaces = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestWritableYear(t *testing.T) {
	east := time.FixedZone("east", 60*60)
	west := time.FixedZone("west", -60*60)

	cases := []struct {
		name string
		at   *time.Time
		want bool
	}{
		{name: "nil", at: nil, want: true},
		{name: "year 0", at: new(time.Date(0, 12, 31, 23, 59, 59, 0, time.UTC)), want: false},
		{name: "negative year", at: new(time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC)), want: false},
		{name: "year 1 in +01:00 rolls to year 0 UTC", at: new(time.Date(1, 1, 1, 0, 30, 0, 0, east)), want: false},
		{name: "year 1 start UTC", at: new(time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)), want: true},
		{name: "ordinary year", at: new(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)), want: true},
		{name: "year 9999 end UTC", at: new(time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)), want: true},
		{name: "year 9999 in -01:00 rolls to year 10000 UTC", at: new(time.Date(9999, 12, 31, 23, 30, 0, 0, west)), want: false},
		{name: "year 10000", at: new(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WritableYear(tc.at); got != tc.want {
				t.Errorf("WritableYear = %t, want %t", got, tc.want)
			}
		})
	}
}
