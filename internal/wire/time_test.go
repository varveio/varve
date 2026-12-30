// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTimeEncodesFixedWidthUTC(t *testing.T) {
	east := time.FixedZone("east", 2*60*60)
	cases := []struct {
		name    string
		instant time.Time
		want    string
	}{
		{"whole second", time.Date(2026, 11, 25, 16, 48, 41, 0, time.UTC), `"2026-11-25T16:48:41.000000000Z"`},
		{"nanoseconds", time.Date(2026, 11, 25, 16, 48, 41, 120, time.UTC), `"2026-11-25T16:48:41.000000120Z"`},
		{"non-UTC", time.Date(2026, 11, 25, 18, 48, 41, 500_000_000, east), `"2026-11-25T16:48:41.500000000Z"`},
	}

	for _, c := range cases {
		encoded, err := json.Marshal(Time{c.instant})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if string(encoded) != c.want {
			t.Errorf("%s: encoded %s, want %s", c.name, encoded, c.want)
		}

		var decoded Time
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatalf("%s: decode: %v", c.name, err)
		}

		if !decoded.Equal(c.instant) || decoded.Location() != time.UTC {
			t.Errorf("%s: decoded %v", c.name, decoded.Time)
		}
	}
}

func TestTimeDecodesAnOffsetToUTC(t *testing.T) {
	var decoded Time
	if err := json.Unmarshal([]byte(`"2026-11-25T18:48:41.5+02:00"`), &decoded); err != nil {
		t.Fatal(err)
	}

	want := time.Date(2026, 11, 25, 16, 48, 41, 500_000_000, time.UTC)
	if !decoded.Equal(want) || decoded.Location() != time.UTC {
		t.Errorf("decoded %v, want %v", decoded.Time, want)
	}
}

func TestTimeRefusesNonInstant(t *testing.T) {
	for _, body := range []string{
		`null`,
		`1764089321`,
		`""`,
		`"2026-11-25 16:48:41Z"`,
		`"2026-11-25T16:48:41"`,
	} {
		var decoded Time
		if err := json.Unmarshal([]byte(body), &decoded); err == nil {
			t.Errorf("%s: decoded %v", body, decoded.Time)
		}
	}
}

func TestTimeRefusesYearRFC3339CannotWrite(t *testing.T) {
	for _, at := range []time.Time{
		time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(0, 12, 31, 23, 59, 59, 0, time.UTC),
	} {
		if encoded, err := json.Marshal(Time{at}); err == nil {
			t.Errorf("encoded %s", encoded)
		}
	}
}
