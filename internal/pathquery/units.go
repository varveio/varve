// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/varveio/varve/internal/wire"
)

// The grammar of sizes, durations and times, api/v1/spec/quantities.md: one
// reading for the CLI's flags and the search syntax, which the browser's
// parser (ui/src/record/quantities.ts) shares through the table of cases
// beside that page.

// What each form takes, with examples it reads: the words of every refusal of
// one, in a query and on the command line.
const (
	SizeTakes     = "a number and a unit, as 10GiB, 500M or 1.5TB"
	DurationTakes = "a number and s, m, h, d or w, as 90s, 1.5h, 1h30m or 2w"
	TimeTakes     = "a day in UTC as 2026-01-31, an RFC 3339 time as 2026-01-31T09:00:00Z, now or now-90d"
)

// errUnit is a size, a duration or a time not in its form.
var errUnit = errors.New("not of the form")

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(?: ?(?:([KMGTPEkmgtpe])([Ii]?[Bb])?|[Bb]))?$`)

// ParseSize reads a number and a unit exactly, in either letter case: K, M,
// G, T, P, E and KiB… are powers of 1024; KB… powers of 1000; no unit or B is
// bytes. It answers the whole bytes and whether a fraction of a byte is left,
// as 1.1K, 1126.4 bytes, leaves one. A size above the largest int64 is
// refused.
func ParseSize(text string) (whole int64, fraction bool, err error) {
	match := sizePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false, errUnit
	}

	size, ok := new(big.Rat).SetString(match[1])
	if !ok {
		return 0, false, errUnit
	}
	if letter, suffix := match[2], match[3]; letter != "" {
		base := int64(1024)
		if len(suffix) == 1 {
			base = 1000
		}
		exponent := int64(strings.Index("KMGTPE", strings.ToUpper(letter)) + 1)
		scale := new(big.Int).Exp(big.NewInt(base), big.NewInt(exponent), nil)
		size.Mul(size, new(big.Rat).SetInt(scale))
	}

	bytes := new(big.Int).Quo(size.Num(), size.Denom())
	if !bytes.IsInt64() || bytes.Int64() == math.MaxInt64 && !size.IsInt() {
		return 0, false, errUnit
	}

	return bytes.Int64(), !size.IsInt(), nil
}

var (
	durationPart  = regexp.MustCompile(`^ ?([0-9]+(?:\.[0-9]+)?) ?([smhdw])`)
	durationUnits = map[string]time.Duration{
		"s": time.Second,
		"m": time.Minute,
		"h": time.Hour,
		"d": 24 * time.Hour,
		"w": 7 * 24 * time.Hour,
	}
)

// ParseDuration adds the parts of a duration, each a number with a unit s, m,
// h, d or w, rounded down to the nanosecond. A total of no nanosecond, or of
// more than a time.Duration holds, is refused.
func ParseDuration(text string) (time.Duration, error) {
	total := new(big.Rat)
	if strings.HasPrefix(text, " ") {
		return 0, errUnit
	}
	for text != "" {
		part := durationPart.FindStringSubmatch(text)
		if part == nil {
			return 0, errUnit
		}
		count, ok := new(big.Rat).SetString(part[1])
		if !ok {
			return 0, errUnit
		}
		total.Add(total, count.Mul(count, new(big.Rat).SetInt64(int64(durationUnits[part[2]]))))
		text = text[len(part[0]):]
	}

	nanoseconds := new(big.Int).Quo(total.Num(), total.Denom())
	if !nanoseconds.IsInt64() || nanoseconds.Sign() == 0 {
		return 0, errUnit
	}

	return time.Duration(nanoseconds.Int64()), nil
}

// Span is what a time stands for, the instants from From up to and not
// including To: a date's whole day in UTC, and one nanosecond for any other
// time. Open is set where the span reaches past the latest time a record
// writes, year 9999, and To is then no bound.
type Span struct {
	From, To time.Time
	Open     bool

	// Relative is set for a time written from now.
	Relative bool
}

var datePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// ParseTime reads a time: a date, an RFC 3339 time as a request spells one
// (wire.Time), now, or now- and a duration.
func ParseTime(now time.Time, text string) (Span, error) {
	if text == "now" {
		return spanOf(now, now.Add(time.Nanosecond), true), nil
	}
	if ago, found := strings.CutPrefix(text, "now-"); found {
		before, err := ParseDuration(ago)
		if err != nil {
			return Span{}, err
		}
		at := now.Add(-before)
		return spanOf(at, at.Add(time.Nanosecond), true), nil
	}
	if datePattern.MatchString(text) {
		day, err := time.Parse(time.DateOnly, text)
		if err != nil {
			return Span{}, errUnit
		}
		return spanOf(day, day.AddDate(0, 0, 1), false), nil
	}

	// An instant is read as a request's timestamp is, so that none is
	// rounded and every one can be written back.
	var at wire.Time
	if err := at.UnmarshalText([]byte(text)); err != nil {
		return Span{}, errUnit
	}

	return spanOf(at.Time, at.Time.Add(time.Nanosecond), false), nil
}

// spanOf is the span from from up to to, open past year 9999, as a record's
// text times compare only to four-digit years.
func spanOf(from, to time.Time, relative bool) Span {
	return Span{From: from, To: to, Open: to.UTC().Year() > 9999, Relative: relative}
}
