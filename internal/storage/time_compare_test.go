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

func TestCeilInstant(t *testing.T) {
	base := time.Date(2026, 11, 25, 12, 23, 40, 998079000, time.UTC)
	next := time.Date(2026, 11, 25, 12, 23, 40, 998080000, time.UTC)
	east := time.FixedZone("east", 2*60*60)

	cases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{name: "exact microsecond", in: base, want: base},
		{name: "plus 1ns rounds up", in: base.Add(time.Nanosecond), want: next},
		{name: "plus 500ns rounds up", in: base.Add(500 * time.Nanosecond), want: next},
		{name: "plus 999ns rounds up", in: base.Add(999 * time.Nanosecond), want: next},
		{name: "next exact microsecond", in: next, want: next},
		{name: "non-UTC exact microsecond", in: base.In(east), want: base},
		{name: "non-UTC plus 1ns", in: base.Add(time.Nanosecond).In(east), want: next},
		{
			name: "rolls across second boundary",
			in:   time.Date(2026, 11, 25, 12, 23, 40, 999999001, time.UTC),
			want: time.Date(2026, 11, 25, 12, 23, 41, 0, time.UTC),
		},
		{
			name: "rolls past year 9999",
			in:   time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC),
			want: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CeilInstant(tc.in)
			if !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Errorf("CeilInstant(%v) = %v, want %v UTC", tc.in, got, tc.want)
			}
			// Idempotent on already-microsecond output.
			if again := CeilInstant(got); !again.Equal(got) {
				t.Errorf("CeilInstant(CeilInstant(%v)) = %v, want %v", tc.in, again, got)
			}
		})
	}
}

func TestNormalizeTimeRange(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 12, 23, 40, 998079000, time.UTC)
	t1 := t0.Add(time.Microsecond)
	maxMicro := time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	maxNano := time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)
	negYear := time.Date(-1, 6, 1, 0, 0, 0, 0, time.UTC)

	equalTimePtr := func(a, b *time.Time) bool {
		if a == nil || b == nil {
			return a == b
		}
		return a.Equal(*b) && a.Location() == time.UTC
	}

	cases := []struct {
		name      string
		in        TimeRange
		want      TimeRange
		wantEmpty bool
	}{
		{
			name: "unset",
			in:   TimeRange{},
			want: TimeRange{},
		},
		{
			name: "given only",
			in:   TimeRange{Given: true},
			want: TimeRange{Given: true},
		},
		{
			name: "exact microsecond bounds",
			in:   TimeRange{GTE: &t0, LT: &t1, Given: true},
			want: TimeRange{GTE: &t0, LT: &t1, Given: true},
		},
		{
			name: "sub-microsecond GTE and LT ceil to next microsecond",
			in:   TimeRange{GTE: new(t0.Add(time.Nanosecond)), LT: new(t1.Add(999 * time.Nanosecond))},
			want: TimeRange{GTE: &t1, LT: new(t1.Add(time.Microsecond)), Given: true},
		},
		{
			name: "exact instant window [T, T+1ns) becomes [T, T+1us)",
			in:   TimeRange{GTE: &t0, LT: new(t0.Add(time.Nanosecond)), Given: true},
			want: TimeRange{GTE: &t0, LT: &t1, Given: true},
		},
		{
			name:      "empty sub-microsecond window [T+1ns, T+999ns)",
			in:        TimeRange{GTE: new(t0.Add(time.Nanosecond)), LT: new(t0.Add(999 * time.Nanosecond)), Given: true},
			want:      TimeRange{GTE: &emptyTimeBound, LT: &emptyTimeBound, Given: true},
			wantEmpty: true,
		},
		{
			name:      "GTE rolling past year 9999 is empty",
			in:        TimeRange{GTE: &maxNano, Given: true},
			want:      TimeRange{GTE: &emptyTimeBound, LT: &emptyTimeBound, Given: true},
			wantEmpty: true,
		},
		{
			name: "LT rolling past year 9999 opens upper bound and preserves Given",
			in:   TimeRange{LT: &maxNano},
			want: TimeRange{Given: true},
		},
		{
			name: "exact match on last microsecond of year 9999 keeps GTE and opens LT",
			in:   TimeRange{GTE: &maxMicro, LT: &maxNano, Given: true},
			want: TimeRange{GTE: &maxMicro, Given: true},
		},
		{
			name: "GTE before year 0 opens lower bound and preserves Given",
			in:   TimeRange{GTE: &negYear},
			want: TimeRange{Given: true},
		},
		{
			name:      "LT before year 0 is empty",
			in:        TimeRange{LT: &negYear},
			want:      TimeRange{GTE: &emptyTimeBound, LT: &emptyTimeBound, Given: true},
			wantEmpty: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, empty := NormalizeTimeRange(tc.in)
			if empty != tc.wantEmpty || got.Given != tc.want.Given || !equalTimePtr(got.GTE, tc.want.GTE) || !equalTimePtr(got.LT, tc.want.LT) {
				t.Fatalf("NormalizeTimeRange(%+v) = (%+v, %t), want (%+v, %t)", tc.in, got, empty, tc.want, tc.wantEmpty)
			}
			// Idempotent on normalized output.
			again, againEmpty := NormalizeTimeRange(got)
			if againEmpty != empty || again.Given != got.Given || !equalTimePtr(again.GTE, got.GTE) || !equalTimePtr(again.LT, got.LT) {
				t.Errorf("second NormalizeTimeRange(%+v) = (%+v, %t), want (%+v, %t)", got, again, againEmpty, got, empty)
			}
		})
	}
}

func TestPathFilterNormalizeTimeBounds(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 12, 23, 40, 998079000, time.UTC)
	t1 := t0.Add(time.Microsecond)

	filter := PathFilter{
		RegisteredAt: TimeRange{GTE: new(t0.Add(time.Nanosecond)), Given: true},
		ObservedAt:   TimeRange{LT: new(t0.Add(999 * time.Nanosecond)), Given: true},
		ModifiedAt:   TimeRange{GTE: &t0, LT: new(t0.Add(time.Nanosecond)), Given: true},
	}
	got, empty := filter.NormalizeTimeBounds()
	if empty {
		t.Fatalf("NormalizeTimeBounds() reported empty for valid bounds: %+v", got)
	}
	if got.RegisteredAt.GTE == nil || !got.RegisteredAt.GTE.Equal(t1) {
		t.Errorf("RegisteredAt.GTE = %v, want %v", got.RegisteredAt.GTE, t1)
	}
	if got.ObservedAt.LT == nil || !got.ObservedAt.LT.Equal(t1) {
		t.Errorf("ObservedAt.LT = %v, want %v", got.ObservedAt.LT, t1)
	}
	if got.ModifiedAt.GTE == nil || !got.ModifiedAt.GTE.Equal(t0) || got.ModifiedAt.LT == nil || !got.ModifiedAt.LT.Equal(t1) {
		t.Errorf("ModifiedAt = %+v, want [%v, %v)", got.ModifiedAt, t0, t1)
	}

	impossible := PathFilter{
		ObservedAt: TimeRange{GTE: new(t0.Add(time.Nanosecond)), LT: new(t0.Add(500 * time.Nanosecond)), Given: true},
	}
	if _, empty := impossible.NormalizeTimeBounds(); !empty {
		t.Errorf("NormalizeTimeBounds() = empty false for sub-microsecond empty ObservedAt, want true")
	}
}

func TestCanEstablishAbsence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  ProvenanceKind
		basis TimeBasis
		want  bool
	}{
		{"listing with listing times", ProvenanceListing, TimeBasisListing, true},
		{"listing with stated time", ProvenanceListing, TimeBasisStated, false},
		{"listing with unknown time", ProvenanceListing, TimeBasisUnknown, false},
		{"store report with report time", ProvenanceStoreReport, TimeBasisReport, true},
		{"store report with stated time", ProvenanceStoreReport, TimeBasisStated, false},
		{"store report with unknown time", ProvenanceStoreReport, TimeBasisUnknown, false},
		{"store report with listing time", ProvenanceStoreReport, TimeBasisListing, false},
		{"external with stated time", ProvenanceExternal, TimeBasisStated, false},
		{"external with unknown time", ProvenanceExternal, TimeBasisUnknown, false},
		{"external with report time", ProvenanceExternal, TimeBasisReport, false},
		{"external with listing time", ProvenanceExternal, TimeBasisListing, false},
		{"empty provenance", "", TimeBasisListing, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanEstablishAbsence(tc.kind, tc.basis); got != tc.want {
				t.Errorf("CanEstablishAbsence(%q, %q) = %t, want %t", tc.kind, tc.basis, got, tc.want)
			}
		})
	}
}

func TestCurrentThroughForBasis(t *testing.T) {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	lagged := at.Add(-48 * time.Hour)
	for _, tc := range []struct {
		basis TimeBasis
		want  time.Time
	}{
		{TimeBasisListing, at},
		{TimeBasisReport, lagged},
		{TimeBasisStated, at},
		{TimeBasisUnknown, at},
	} {
		if got := CurrentThroughForBasis(at, tc.basis); !got.Equal(tc.want) {
			t.Errorf("CurrentThroughForBasis(%v, %q) = %v, want %v", at, tc.basis, got, tc.want)
		}
	}
}
