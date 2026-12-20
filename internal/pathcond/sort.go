// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

// PathQuerySortField selects the primary storage-query ordering key.
type PathQuerySortField string

const (
	// PathQuerySortPath orders by storage ID and path.
	PathQuerySortPath PathQuerySortField = "path"
	// PathQuerySortRegisteredAt orders by registration time, with nulls last.
	PathQuerySortRegisteredAt PathQuerySortField = "registered_at"
	// PathQuerySortSize orders by kind-governed bytes (a Filesystem's space on disk): inclusive stats
	// bytes for a navigable path, exact bytes for a file or object, and null
	// for every other or unobserved kind.
	PathQuerySortSize PathQuerySortField = "size"
	// PathQuerySortStatsCount orders by inclusive stats count, null when the row
	// has no stats.
	PathQuerySortStatsCount PathQuerySortField = "stats.count"
	// PathQuerySortObservedAt orders by retained observation time, null when
	// unobserved.
	PathQuerySortObservedAt PathQuerySortField = "observed_at"
	// PathQuerySortModifiedAt orders by kind-governed newest source modification
	// time: inclusive stats time for a navigable path, exact time for a file
	// or object, and null for every other kind or unknown time.
	PathQuerySortModifiedAt PathQuerySortField = "modified_at"
	// PathQuerySortSizeBytes orders by the sum of lengths: the entry's for a
	// file or object, the subtree's for any other kind, null without one.
	PathQuerySortSizeBytes PathQuerySortField = "size_bytes"
	// PathQuerySortAllocatedBytes orders by the observation's space on
	// disk, null for a Bucket's paths.
	PathQuerySortAllocatedBytes PathQuerySortField = "allocated_bytes"
	// PathQuerySortShownBytes orders by the figure a path is shown by:
	// space on disk on a Filesystem, length on a Bucket.
	PathQuerySortShownBytes PathQuerySortField = "shown_bytes"
	// PathQuerySortFileCount orders by 1 for a file or object and the
	// subtree's file count for any other kind, null without one.
	PathQuerySortFileCount PathQuerySortField = "file_count"
	// PathQuerySortAttribute orders by the value of the attribute
	// the query's sort key (storage.PathQuery.SortKey) names: numbers by value before strings by
	// bytes, a boolean as the string true or false, null without one.
	PathQuerySortAttribute PathQuerySortField = "attribute"
	// PathQuerySortTag orders by the effective value of the tag the sort key names,
	// as TagOrder.Compare does, null when no value of it applies.
	PathQuerySortTag PathQuerySortField = "tag"
)
