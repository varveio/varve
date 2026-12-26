// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "time"

// TimeComparison is the ordering of two instants, or TimeUnknown when either
// instant is absent.
type TimeComparison int

const (
	// TimeUnknown means at least one instant is absent.
	TimeUnknown TimeComparison = iota
	// TimeEarlier means the first instant is strictly before the second.
	TimeEarlier
	// TimeEqual means both instants represent the same point in time.
	TimeEqual
	// TimeLater means the first instant is strictly after the second.
	TimeLater
)

// String returns the name of the comparison outcome.
func (c TimeComparison) String() string {
	switch c {
	case TimeUnknown:
		return "unknown"
	case TimeEarlier:
		return "earlier"
	case TimeEqual:
		return "equal"
	case TimeLater:
		return "later"
	default:
		return "invalid"
	}
}

// CompareTimes compares a and b, either of which may be nil (absent). It
// answers TimeUnknown when either is nil, TimeEarlier when a is before b,
// TimeEqual when they represent the same instant, and TimeLater when a is
// after b.
//
// The function compares; each caller states its own policy for equal and
// unknown times.
func CompareTimes(a, b *time.Time) TimeComparison {
	if a == nil || b == nil {
		return TimeUnknown
	}
	if a.Before(*b) {
		return TimeEarlier
	}
	if a.After(*b) {
		return TimeLater
	}
	return TimeEqual
}

// reportLag is how long before the time it states a store's own report is
// taken to be complete: it can lack writes and deletes of that time. No store
// gives a bound, so this is Varve's choice.
const reportLag = 48 * time.Hour

// CurrentThrough is the time up to which figures dated at are taken to be
// current: at itself for what was read from the storage, live or by a listing,
// and an earlier time for what comes from a store's own report. Which of two
// figures is newer, and whether a path was registered after one, is always
// decided by it. The date shown, sorted and queried is at.
func CurrentThrough(at time.Time, fromReport bool) time.Time {
	if !fromReport || at.IsZero() {
		return at
	}
	return at.Add(-reportLag)
}

// CurrentThroughPtr is CurrentThrough of a time that can be absent (nil).
func CurrentThroughPtr(at *time.Time, fromReport bool) *time.Time {
	if at == nil {
		return nil
	}
	return new(CurrentThrough(*at, fromReport))
}

// FirstObservationReplaces reports whether a first-observation publication
// current through observedAt may write over a path whose stored observation is
// current through stored (nil when unobserved). An unobserved path is written whether
// replace is true or false. A stored observation is never replaced when
// replace is false; when replace is true, it is replaced when stored ended
// at or before observedAt (equal is replaced).
func FirstObservationReplaces(stored *time.Time, observedAt time.Time, replace bool) bool {
	switch CompareTimes(stored, &observedAt) {
	case TimeUnknown:
		return true
	case TimeEarlier, TimeEqual:
		return replace
	default:
		return false
	}
}
