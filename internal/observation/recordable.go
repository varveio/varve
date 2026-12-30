// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package observation

import "time"

// Recordable reports whether the record can hold an instant: it is in the
// years 1 to 9999 in UTC, as a wire.Time is, and cut to the microsecond, as
// the record keeps it, it is not the first instant of year 1. That is the
// zero time.Time, which stands for no time.
func Recordable(at time.Time) bool {
	year := at.UTC().Year()
	return year >= 1 && year <= 9999 && !at.Truncate(time.Microsecond).IsZero()
}
