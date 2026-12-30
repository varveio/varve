// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package quantity

import (
	"cmp"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestQuantities checks the parsers of sizes, durations and times against the
// table that the browser's parsers are checked against too
// (ui/src/record/quantities.test.ts).
func TestQuantities(t *testing.T) {
	content, err := os.ReadFile("../../api/v1/spec/quantities.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Now   time.Time `json:"now"`
		Sizes []struct {
			Text     string `json:"text"`
			Bytes    string `json:"bytes"`
			Fraction bool   `json:"fraction"`
			Refused  bool   `json:"refused"`
		} `json:"sizes"`
		Durations []struct {
			Text        string  `json:"text"`
			Seconds     float64 `json:"seconds"`
			Nanoseconds int64   `json:"nanoseconds,string"`
			Refused     bool    `json:"refused"`
		} `json:"durations"`
		Times []struct {
			Text     string    `json:"text"`
			At       time.Time `json:"at"`
			From     time.Time `json:"from"`
			To       time.Time `json:"to"`
			Relative bool      `json:"relative"`
			Refused  bool      `json:"refused"`
		} `json:"times"`
	}
	if err := json.Unmarshal(content, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Sizes) == 0 || len(table.Durations) == 0 || len(table.Times) == 0 {
		t.Fatal("the table lacks a list")
	}

	for _, row := range table.Sizes {
		whole, fraction, err := ParseSize(row.Text)
		if row.Refused {
			if err == nil {
				t.Errorf("size %q = %d, want it refused", row.Text, whole)
			}
			continue
		}
		if err != nil || strconv.FormatInt(whole, 10) != row.Bytes || fraction != row.Fraction {
			t.Errorf("size %q = %d, fraction %t, %v; want %s, %t", row.Text, whole, fraction, err, row.Bytes, row.Fraction)
		}
	}

	for _, row := range table.Durations {
		got, err := ParseDuration(row.Text)
		if row.Refused {
			if err == nil {
				t.Errorf("duration %q = %s, want it refused", row.Text, got)
			}
			continue
		}
		if want := cmp.Or(time.Duration(row.Nanoseconds), time.Duration(math.Round(row.Seconds*1e9))); err != nil || got != want {
			t.Errorf("duration %q = %s, %v; want %s", row.Text, got, err, want)
		}
	}

	for _, row := range table.Times {
		got, err := ParseTime(table.Now, row.Text)
		if row.Refused {
			if err == nil {
				t.Errorf("time %q = %+v, want it refused", row.Text, got)
			}
			continue
		}
		from, to := row.From, row.To
		if from.IsZero() && !row.At.IsZero() {
			from, to = row.At, row.At.Add(time.Nanosecond)
		}
		if err != nil || !got.From.Equal(from) || got.Relative != row.Relative || got.Open != to.IsZero() || !got.Open && !got.To.Equal(to) {
			t.Errorf("time %q = %+v, %v; want from %s to %s, relative %t", row.Text, got, err, from, to, row.Relative)
		}
	}
}
