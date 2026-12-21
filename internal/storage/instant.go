// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "time"

// Instant is at as Varve keeps and answers an instant: in UTC, cut to the
// microsecond. A source may give nanoseconds, a filesystem's modified times
// among them; they are dropped where the instant enters the domain, from a
// clock or a source, so that every instant compares at the precision the
// record stores ("Times" in api/v1/spec/api/wire-rules.md). A clock is cut
// where it is read for an instant the domain keeps, never for a duration or
// a deadline: Instant drops the monotonic reading those need.
func Instant(at time.Time) time.Time {
	return at.UTC().Truncate(time.Microsecond)
}

// InstantPtr is *at as an Instant, nil for nil.
func InstantPtr(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	return new(Instant(*at))
}
