// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/wire"
)

// oneValue refuses a built-in term of more than one value that is not a
// range.
func oneValue(term *termNode) error {
	if len(term.values) > 1 && !term.isRange {
		return queryError(term.start, term.end, "%s: takes one value, a comparison or a range", term.key)
	}

	return nil
}

// narrowRange narrows the range of a size, count or time by a built-in term; *
// alone asks for a value. A range left empty matches nothing.
func (lw *lowering) narrowRange(term *termNode) error {
	if err := oneValue(term); err != nil {
		return err
	}
	star := term.values[0].star()

	if term.kind.isSize() {
		target := lw.query.sizeRange(term.kind)
		if star {
			target.Given = true
			return nil
		}
		gte, lt, nothing, err := sizeBounds(term)
		if err != nil {
			return err
		}
		if nothing {
			lw.matchNothing(field{kind: term.kind, key: term.key})
			return nil
		}
		target.GTE = tighter(target.GTE, gte, func(a, b int64) bool { return a > b })
		target.LT = tighter(target.LT, lt, func(a, b int64) bool { return a < b })
		target.Given = true
		lw.query.MatchesNothing = lw.query.MatchesNothing || target.GTE != nil && target.LT != nil && *target.GTE >= *target.LT
		return nil
	}

	target := lw.query.timeRange(term.kind)
	if star {
		target.Given = true
		return nil
	}
	gte, lt, nothing, err := lw.timeBounds(term)
	if err != nil {
		return err
	}
	if nothing {
		lw.matchNothing(field{kind: term.kind, key: term.key})
		return nil
	}
	target.GTE = tighter(target.GTE, gte, func(a, b time.Time) bool { return a.After(b) })
	target.LT = tighter(target.LT, lt, func(a, b time.Time) bool { return a.Before(b) })
	target.Given = true
	lw.query.MatchesNothing = lw.query.MatchesNothing || target.GTE != nil && target.LT != nil && !target.GTE.Before(*target.LT)

	return nil
}

// sizeRange is the query's range of a size or count field.
func (query *Query) sizeRange(kind fieldKind) *pathcond.ByteRange {
	switch kind {
	case fieldSize:
		return &query.Size
	case fieldFileSize:
		return &query.FileSize
	case fieldOnDisk:
		return &query.OnDisk
	}

	return &query.Files
}

// timeRange is the query's range of a time field.
func (query *Query) timeRange(kind fieldKind) *pathcond.TimeRange {
	switch kind {
	case fieldModified:
		return &query.Modified
	case fieldRegistered:
		return &query.Registered
	}

	return &query.Refreshed
}

// sizeBounds is the range [gte, lt) a size or count term means; nothing
// is set when no size can meet it, as >, past the largest size.
func sizeBounds(term *termNode) (gte, lt *int64, nothing bool, err error) {
	var intervals [2][2]*int64
	for index, v := range term.values {
		var low, high *int64
		if term.kind == fieldFiles {
			low, high, err = filesInterval(v)
		} else {
			low, high, err = sizeInterval(v)
		}
		if err != nil {
			return nil, nil, false, orTag(term, v, err)
		}
		intervals[index] = [2]*int64{low, high}
	}
	gte, lt = narrowed(term, intervals[0], intervals[1])
	if gte == nil && lt == nil {
		// Past the largest size: > allows none, <= allows every size.
		if term.operator == ">" {
			return nil, nil, true, nil
		}
		gte = new(int64)
	}

	return gte, lt, false, nil
}

// timeBounds is the range [gte, lt) a time term means; nothing is set
// when no time can meet it, as >, past the latest time.
func (lw *lowering) timeBounds(term *termNode) (gte, lt *time.Time, nothing bool, err error) {
	var intervals [2][2]*time.Time
	for index, v := range term.values {
		if term.kind == fieldRefreshed && !v.quoted && !v.wild() && slices.Contains(refreshWords, pathcond.ObservedState(v.text())) {
			if v.text() == "never" {
				return nil, nil, false, queryError(v.start, v.end, "refreshed: takes a time; write refresh:never, or -refreshed:*")
			}
			return nil, nil, false, queryError(v.start, v.end, "refreshed: takes a time; write refresh:%s", v.text())
		}
		low, high, readsNow, err := timeInterval(lw.now, v)
		if err != nil {
			return nil, nil, false, orTag(term, v, err)
		}
		lw.query.ReadsNow = lw.query.ReadsNow || readsNow
		intervals[index] = [2]*time.Time{low, high}
	}
	gte, lt = narrowed(term, intervals[0], intervals[1])
	// Past the latest time, > allows none and <= every time.
	if gte == nil && lt == nil && term.operator == ">" {
		return nil, nil, true, nil
	}

	return gte, lt, false, nil
}

// wordPattern is a value that reads as a word, as no figure or time does.
var wordPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z_-]*$`)

// orTag is err, a built-in term's refusal of its value v, or, when v is a
// word, a pointer to the tag of the field's name, which a word more
// likely means. refresh, which takes words, says which.
func orTag(term *termNode, v value, err error) error {
	if v.quoted || v.wild() || !wordPattern.MatchString(v.text()) {
		return err
	}
	field := term.key + " is a built-in field"
	switch term.kind {
	case fieldRefresh:
		field = refreshTakes
	case fieldAutomatic:
		field = automaticTakes
	case fieldRegistrationMethod:
		field = registrationMethodTakes
	}
	negation := ""
	if term.negated {
		negation = "-"
	}

	return queryError(term.start, term.end, `%s; for a tag named %s, write %s"%s":%s`, field, term.key, negation, term.key, term.match)
}

// narrowed is the range a built-in term means, given the interval
// [low, high) each of its values stands for: a size stands for its whole
// bytes, a date for its day and an instant for itself.
func narrowed[T any](term *termNode, first, second [2]*T) (*T, *T) {
	switch {
	case term.isRange:
		return first[0], second[1]
	case term.operator == ">":
		return first[1], nil
	case term.operator == ">=":
		return first[0], nil
	case term.operator == "<":
		return nil, first[0]
	case term.operator == "<=":
		return nil, first[1]
	}

	return first[0], first[1]
}

// tighter keeps the tighter of two bounds, nil being open; narrower
// reports whether its first argument is the tighter.
func tighter[T any](current, candidate *T, narrower func(a, b T) bool) *T {
	if current == nil || (candidate != nil && narrower(*candidate, *current)) {
		return candidate
	}

	return current
}

// sizeInterval is [low, high) of the whole bytes a size stands for: 1.5K
// none, 1536 itself; high is nil past the largest size.
func sizeInterval(v value) (*int64, *int64, error) {
	if v.wild() {
		return nil, nil, queryError(v.start, v.end, "a size takes no wildcard")
	}
	whole, fraction, err := ParseSize(v.text())
	if err != nil {
		return nil, nil, queryError(v.start, v.end, "a size is a number and a unit, as 10GiB, 500M or 1.5TB")
	}

	low := whole
	if fraction {
		low++
	}
	if whole == math.MaxInt64 {
		return &low, nil, nil
	}
	high := whole + 1

	return &low, &high, nil
}

var wholePattern = regexp.MustCompile(`^[0-9]+$`)

// filesInterval is [n, n+1) for a whole number of files n; high is nil at
// the largest.
func filesInterval(v value) (*int64, *int64, error) {
	n, err := strconv.ParseInt(v.text(), 10, 64)
	if v.wild() || !wholePattern.MatchString(v.text()) || err != nil {
		return nil, nil, queryError(v.start, v.end, "files: takes a whole number of files, as 100, with no unit")
	}
	if n == math.MaxInt64 {
		return &n, nil, nil
	}
	high := n + 1

	return &n, &high, nil
}

var datePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// timeInterval is [low, high) of the instants a time stands for: a day for
// a date, and one instant for now, now-N or an RFC 3339 time; high is nil
// past the latest time a query takes, as a record's text times compare
// only to four-digit years. readsNow is set when the time is written
// relative to now.
func timeInterval(now time.Time, v value) (low, high *time.Time, readsNow bool, err error) {
	text := v.text()
	interval := func(at, end time.Time) (*time.Time, *time.Time) {
		if end.UTC().Year() > 9999 {
			return &at, nil
		}
		return &at, &end
	}
	instant := func(at time.Time) (*time.Time, *time.Time) {
		return interval(at, at.Add(time.Nanosecond))
	}
	switch {
	case v.wild():
		return nil, nil, false, queryError(v.start, v.end, "a time takes no wildcard")
	case text == "now":
		low, high = instant(now)
		return low, high, true, nil
	case strings.HasPrefix(text, "now-"):
		before, err := ParseDuration(text[len("now-"):])
		if err != nil {
			break
		}
		low, high = instant(now.Add(-before))
		return low, high, true, nil
	case datePattern.MatchString(text):
		day, err := time.Parse(time.DateOnly, text)
		if err != nil || day.Year() < 1 {
			break
		}
		low, high = interval(day, day.AddDate(0, 0, 1))
		return low, high, false, nil
	default:
		// An instant is read as a request's timestamp is, so that none is
		// rounded and every one can be written back.
		var at wire.Time
		if err := at.UnmarshalText([]byte(text)); err == nil {
			low, high = instant(at.Time)
			return low, high, false, nil
		}
		if _, err := ParseDuration(text); err == nil {
			return nil, nil, false, queryError(v.start, v.end, "write now-%s for %s before now", text, text)
		}
	}

	return nil, nil, false, queryError(v.start, v.end, "a time is now, now-90d, a date as 2026-01-31, or an RFC 3339 time")
}
