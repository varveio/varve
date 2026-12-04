// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"
)

// childrenSortPageSize is how many entries one read of a level asks for.
const childrenSortPageSize = 200

// listingTime is a listed modification time as a response carries it: nil
// when it is outside the years 1 to 9999, which RFC 3339 cannot carry.
func listingTime(modified *time.Time) *time.Time {
	if modified == nil {
		return nil
	}
	if year := modified.UTC().Year(); year < 1 || year > 9999 {
		return nil
	}
	return modified
}

// childrenMaterializationContext bounds one level's read by duration; zero
// leaves it unbounded.
func childrenMaterializationContext(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	if duration == 0 {
		return context.WithCancel(ctx)
	}

	return context.WithTimeout(ctx, duration)
}
