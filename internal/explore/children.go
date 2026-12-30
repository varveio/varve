// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// childrenSortPageSize is how many entries one read of a level asks for.
const childrenSortPageSize = 200

// listingTime is a stored modification time as a response carries it: nil
// when it is not observation.Recordable, which reads as no time. It
// keeps the digits the record holds, an earlier release's nanoseconds
// among them.
func listingTime(modified *time.Time) *time.Time {
	if modified == nil || !observation.Recordable(*modified) {
		return nil
	}
	return modified
}

// listedTime is a modification time a listing or a live read gives, as a
// response carries it: an Instant, nil as for listingTime.
func listedTime(modified *time.Time) *time.Time {
	return listingTime(storage.InstantPtr(modified))
}

// childrenMaterializationContext bounds one level's read by duration; zero
// leaves it unbounded.
func childrenMaterializationContext(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	if duration == 0 {
		return context.WithCancel(ctx)
	}

	return context.WithTimeout(ctx, duration)
}
