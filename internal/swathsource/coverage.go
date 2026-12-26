// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import "github.com/varveio/swath/reader"

// ReachedScopeEnd requires explicit evidence in a manifest that its listing
// went to the end of its scope and excluded nothing.
func ReachedScopeEnd(coverage reader.Coverage) bool {
	return coverage.Complete != nil &&
		coverage.StopReason != nil && *coverage.StopReason == "end_of_scope" &&
		coverage.Unreadable != nil && *coverage.Unreadable >= 0 &&
		coverage.Filters != nil && coverage.Exclusions != nil && len(coverage.Exclusions) == 0
}

// ReadEverything is the account a walk gives (listing.WalkSummary.Complete) of
// a listing that holds no refreshed range, read from its coverage alone: it
// reached the end of its scope, read every entry, filtered and excluded
// nothing, and records no place it did not read.
func ReadEverything(coverage *reader.Coverage) bool {
	return coverage != nil && ReachedScopeEnd(*coverage) && len(coverage.Filters) == 0 &&
		*coverage.Complete && *coverage.Unreadable == 0 && len(coverage.Unread) == 0 && !coverage.UnreadTruncated
}
