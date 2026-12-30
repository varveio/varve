// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/quantity"
)

var spacedTime = regexp.MustCompile(`[0-9-]+ [0-9:]+ UTC`)

// TestComparisons checks what each comparison of the table of sizes, durations
// and times means, which the browser's reading is checked against too
// (ui/src/record/quantities.test.ts).
func TestComparisons(t *testing.T) {
	content, err := os.ReadFile("../../api/v1/spec/quantities.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Now         time.Time `json:"now"`
		Comparisons []struct {
			Size string `json:"size"`
			Time string `json:"time"`
			GTE  string `json:"gte"`
			LT   string `json:"lt"`
			None bool   `json:"none"`
		} `json:"comparisons"`
	}
	if err := json.Unmarshal(content, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Comparisons) == 0 {
		t.Fatal("the table lacks its comparisons")
	}

	for _, row := range table.Comparisons {
		term := "size:" + row.Size
		if row.Time != "" {
			// A query quotes a value that holds a space.
			term = "modified:" + spacedTime.ReplaceAllString(row.Time, `"$0"`)
		}
		query, err := Parse(term, table.Now)
		if err != nil {
			t.Errorf("%s: %v", term, err)
			continue
		}
		var gte, lt string
		if row.Time != "" {
			gte, lt = boundWritten(query.Modified.GTE), boundWritten(query.Modified.LT)
		} else {
			gte, lt = byteWritten(query.Size.GTE), byteWritten(query.Size.LT)
		}
		if query.MatchesNothing != row.None || !row.None && (gte != row.GTE || lt != row.LT) {
			t.Errorf("%s is from %q to %q, nothing %t; want from %q to %q, nothing %t", term, gte, lt, query.MatchesNothing, row.GTE, row.LT, row.None)
		}
	}
}

// boundWritten is a bound of a time as the table writes it, "" for none.
func boundWritten(at *time.Time) string {
	if at == nil {
		return ""
	}

	return at.UTC().Format(time.RFC3339Nano)
}

// byteWritten is a bound of a size as the table writes it, "" for none and
// for a least size of 0, which bounds nothing.
func byteWritten(bytes *int64) string {
	if bytes == nil || *bytes == 0 {
		return ""
	}

	return strconv.FormatInt(*bytes, 10)
}

// TestQuantityMistakes checks what a value of the right form that names no
// size, duration or day is refused with.
func TestQuantityMistakes(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for query, want := range map[string]string{
		"size:>8EiB":                       "8EiB: too large; a size is at most 9223372036854775807 bytes, just under 8 EiB",
		"modified:>2026-02-29":             "2026-02-29: no such day",
		"modified:>2026-13-01":             "2026-13-01: no such day",
		`modified:>"2026-02-29 16:48 UTC"`: "2026-02-29 16:48 UTC: no such day",
		"modified:>2026-02-29T00:00:00Z":   "2026-02-29T00:00:00Z: no such day",
		"modified:>now-300y":               "a time is " + quantity.TimeTakes,
		"modified:>now-15251w":             "now-15251w: too long; a duration is at most 9223372036.854775807s, about 292 years",
		"size:>1X":                         "a size is " + quantity.SizeTakes,
	} {
		_, err := Parse(query, now)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want %s", query, err, want)
		}
	}
}

// TestSpacedQuantity checks that a size or a duration a space cuts in two is
// refused with the forms that say it, and that no other text after a value is.
func TestSpacedQuantity(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for query, form := range map[string]string{
		"file_size:>=1.2 TiB":        `"1.2 TiB" or 1.2TiB`,
		"size:>10 b env:prod":        `"10 b" or 10b`,
		"-size:9 EiB":                `"9 EiB" or 9EiB`,
		`on_disk:"10" GiB`:           `"10 GiB" or 10GiB`,
		"size:1GiB..2 GiB":           `"2 GiB" or 2GiB`,
		"size:1 GiB..2 GiB":          `"1 GiB" or 1GiB`,
		"(size:>10 GiB OR a:b)":      `"10 GiB" or 10GiB`,
		"modified:>now-1d 4h":        `"now-1d 4h" or now-1d4h`,
		"modified:>now-1d 4h 30 m x": `"now-1d 4h 30 m" or now-1d4h30m`,
		"refreshed:<now-42 s":        `"now-42 s" or now-42s`,
		"registered:<1d 4h":          `"now-1d 4h" or now-1d4h`,
		"modified:now-1d 4h..now":    `"now-1d 4h" or now-1d4h`,

		"modified:>2026-11-25 16:48":                          `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		"modified:>2026-11-25 16:48 UTC a:b":                  `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		"-modified:<=2026-11-25 16:48 Z":                      `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		"modified:>2026-11-25 16:48Z UTC":                     `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		`refreshed:"2026-11-25" 16:48`:                        `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		"modified:2026-11-25 16:48 UTC..2026-11-26 10:00 UTC": `"2026-11-25 16:48 UTC" or 2026-11-25T16:48:00Z`,
		"modified:2026-11-25..2026-11-26 10:00 UTC":           `"2026-11-26 10:00 UTC" or 2026-11-26T10:00:00Z`,
		"(registered:<2026-11-25 16:48:05 OR a:b)":            "2026-11-25T16:48:05Z",
		"modified:>2026-11-25 16:48:05 UTC":                   "2026-11-25T16:48:05Z",
		"modified:>2026-11-25 16:48:05.25Z":                   "2026-11-25T16:48:05.25Z",
		"modified:>2026-11-25 16:48+02:00":                    "2026-11-25T16:48:00+02:00",
		"modified:>2026-11-25 UTC":                            "2026-11-25",
		"modified:>=2026-11-25 Z 16:48":                       "2026-11-25",
	} {
		_, err := Parse(query, now)
		if want := "a value ends at a space: write " + form; err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", query, err, want)
		}
	}
	for _, query := range []string{
		`size:>10 "GiB"`, "size:>10GiB B", "size:>10 Ti", "size:>10 5", "size:>10 bam", "files:>10 k", "env:10 GiB", "@n:>10 GiB",
		"modified:>now-1d 4", "modified:>now 4h", "modified:>2026-12-01 4h", "modified:>now-1d AND 4h", `size:>"1.2 TiB"`, `modified:>"now-1d 4h"`,
		`modified:>"2026-11-25 16:48 UTC"`, `modified:"2026-11-25 16:48 UTC".."2026-11-26 10:00 UTC"`, `modified:>2026-11-25 "16:48"`, `modified:>2026-11-25 "UTC"`,
		"modified:>2026-11-25 AND 16:48", "modified:>2026-11-25 1:48", "modified:>2026-11-25 25:00", "modified:>2026-11-25 utc", "modified:>2026-11-25 x UTC", "modified:>now UTC",
		"modified:>2026-11-25T16:48:00Z UTC", "env:2026-11-25 16:48",
	} {
		if _, err := Parse(query, now); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
}
