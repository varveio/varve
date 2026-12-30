// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

func TestStoredTimeIsMicrosecondsSinceTheEpoch(t *testing.T) {
	local := time.FixedZone("east", 2*60*60)
	for _, tc := range []struct {
		at   time.Time
		want int64
	}{
		{time.Unix(0, 0), 0},
		{time.Date(2026, 11, 26, 14, 30, 1, 230000000, local), 1795696201230000},
		{time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC), -1},
		{time.Time{}, -62135596800000000},
		{time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC), 253402300799999999},
	} {
		if got := storedTime(tc.at); got != tc.want {
			t.Errorf("storedTime(%v) = %d, want %d", tc.at, got, tc.want)
		}
		if got := timeOf(tc.want); !got.Equal(tc.at) || got.Location() != time.UTC {
			t.Errorf("timeOf(%d) = %v, want %v in UTC", tc.want, got, tc.at)
		}
		if got, want := storedTime(storage.Instant(tc.at.Add(999))), tc.want; got != want {
			t.Errorf("storedTime of an instant with nanoseconds = %d, want %d", got, want)
		}
	}

	// A bound between two microseconds is the later one: = and > a time
	// written to the nanosecond hold for no earlier stored one.
	at := time.UnixMicro(1795696201230000)
	for nanoseconds, want := range map[time.Duration]int64{0: 1795696201230000, 1: 1795696201230001, 999: 1795696201230001} {
		if got := storedBound(at.Add(nanoseconds)); got != want {
			t.Errorf("storedBound(at + %d) = %d, want %d", nanoseconds, got, want)
		}
	}

	beyond := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, at := range []*time.Time{nil, {}, &beyond} {
		if got := storedNullTime(at); got.Valid || nullTimeOf(got) != nil {
			t.Errorf("storedNullTime(%v) = %v, want NULL", at, got)
		}
	}
}

func TestStoredDigestIsItsBytes(t *testing.T) {
	digest := strings.Repeat("0a", 32)
	if got := storedDigest(digest); !slices.Equal(got, slices.Repeat([]byte{10}, 32)) || digestOf(got) != digest {
		t.Errorf("storedDigest(%q) = %x, and back %q", digest, got, digestOf(got))
	}
	if got := storedDigest(""); got != nil || digestOf(got) != "" {
		t.Errorf("storedDigest of none = %x, want NULL", got)
	}
	for _, text := range []string{"0a", strings.Repeat("z", 64), digest + "0a"} {
		if got := storedDigest(text); got == nil || len(got) != 0 {
			t.Errorf("storedDigest(%q) = %x, want a blob of no bytes", text, got)
		}
	}
}

// TestSchemaRefusesValuesOfAnotherEncoding writes a time and a digest that no
// reader could take: text, a time in nanoseconds, one past the years of RFC
// 3339, the zero time, and a digest of another length.
func TestSchemaRefusesValuesOfAnotherEncoding(t *testing.T) {
	store := testStore(t)
	testFilesystem(t, store)
	for _, value := range []any{"2026-11-26T12:30:01Z", "", 1.5, nil, int64(1795696201230000000), int64(253402300800000000), int64(-62135596800000000)} {
		if _, err := store.db.Exec("UPDATE paths SET registered_at = ?", value); err == nil || !isConstraint(err) {
			t.Errorf("registered_at = %#v: %v, want a constraint error", value, err)
		}
	}
	if _, err := store.db.Exec("UPDATE paths SET registered_at = -62135596799999999"); err != nil {
		t.Errorf("the first instant the record holds: %v", err)
	}

	// The stamp of an observation is refused by its length; the rule of its
	// source is for the row as a whole.
	observed := "UPDATE paths SET observed_kind = 'absent', observation_coverage = 'full', observation_source = 'inventory', observed_at = 0, current_through_at = 0, observation_version_stamp_sha256 = ?"
	for _, value := range []any{strings.Repeat("a", 64), strings.Repeat("a", 32), make([]byte, 31), []byte{}} {
		if _, err := store.db.Exec(observed, value); err == nil || !isConstraint(err) {
			t.Errorf("a digest of %#v: %v, want a constraint error", value, err)
		}
	}
	if _, err := store.db.Exec(observed, storedDigest(firstManifest)); err != nil {
		t.Errorf("a digest of 32 bytes: %v", err)
	}
	for column, table := range map[string]string{
		"manifest_sha256":                  "inventories",
		"commit_key":                       "inventories",
		"report_request_key":               "inventories",
		"figures_manifest_sha256":          "inventory_selections",
		"observation_version_stamp_sha256": "paths",
	} {
		got := queryLines(t, store.db, "SELECT type FROM pragma_table_info('"+table+"') WHERE name = '"+column+"'")
		if !slices.Equal(got, []string{"BLOB"}) {
			t.Errorf("%s.%s is %q, want BLOB", table, column, got)
		}
	}
}
