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

// FirstObservationReplaces reports whether a first-observation publication
// ended at observedAt may write over a path whose stored observation ended
// at stored (nil when unobserved). An unobserved path is written whether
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
