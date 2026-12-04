// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathrun

import (
	"math"
	"time"
)

// Sample is swath's progress file, in swath's vocabulary.
type Sample struct {
	AttemptID    string
	State        string
	RowsFetched  int64
	RowsRetained *int64
	ObjectBytes  *int64
	AsOf         time.Time
}

// Manifest is the facts of a committed manifest the settlement reads.
type Manifest struct {
	SHA256 string

	// OfResource is true when the manifest names the inventory's resource
	// as the source it listed, and Whole when it records a listing of the
	// whole of that source rather than of a prefix.
	OfResource bool
	Whole      bool

	// Complete is the manifest's own statement that the listing covers its
	// scope, and ReachedEnd is true when the listing stopped at the end of
	// its scope: a listing that reached the end but could not read some
	// entries is not Complete.
	Complete   bool
	ReachedEnd bool
	Unreadable int64

	// Filtered is true when any filter applied, and UnacceptedFilter when
	// one of them leaves out entries a refresh of the resource would
	// count. A Filesystem listing kept to its root's filesystem is
	// filtered by a filter its resource accepts.
	Filtered         bool
	UnacceptedFilter bool

	// NothingLeftOut is true only when the manifest shows that the listing
	// left out nothing a refresh of the resource would count: it is
	// Complete, could read every entry, excludes at most its own output
	// folder, and has no filter, or only the one that keeps a Filesystem to its
	// root's filesystem where no directory the listing met is the top of
	// another mount. A reader that does not look leaves it false.
	NothingLeftOut bool

	ListingStartedAt     *time.Time
	ListingFinishedAt    time.Time
	CommittedObjectBytes *int64
	Rows                 int64

	// DatasetBytes is the bytes of each file the parts name, counted once
	// however many parts select rows of it, plus the manifest file's own
	// size: the dataset's space on disk (DatasetSize). Nil when a part
	// records no size.
	DatasetBytes *int64
}

// DatasetSize is a dataset's space on disk from its manifest: the parts'
// bytes plus the manifest's own length. It is nil, an unknown size, when
// a part's size is negative or the total does not fit an int64.
func DatasetSize(manifestLength int, partBytes []int64) *int64 {
	total := int64(manifestLength)
	for _, bytes := range partBytes {
		if bytes < 0 || total > math.MaxInt64-bytes {
			return nil
		}
		total += bytes
	}
	return &total
}
