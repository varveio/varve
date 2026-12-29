// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// Kind identifies what a source observed at the selected physical target.
type Kind string

const (
	// KindAbsent means the selected address was proven absent.
	KindAbsent Kind = "absent"
	// KindFile means a Filesystem address contains a regular file.
	KindFile Kind = "file"
	// KindDirectory means a Filesystem address contains a directory.
	KindDirectory Kind = "directory"
	// KindSymlink means a Filesystem address contains a symbolic link.
	KindSymlink Kind = "symlink"
	// KindOther means a Filesystem address contains another node kind.
	KindOther Kind = "other"
	// KindObject means a Bucket address contains an exact object.
	KindObject Kind = "object"
	// KindPrefix means a Bucket address contains a navigable prefix.
	KindPrefix Kind = "prefix"
	// KindObjectAndPrefix means a Bucket address contains both an object and a navigable prefix.
	KindObjectAndPrefix Kind = "object_and_prefix"
)

// BucketKind is what a registered path of a Bucket is in a listing: the
// root a prefix; a path ending in "/" absent where it holds no object,
// an object where it holds only the object at its key (self), a prefix
// where that object is not there, and both otherwise; and any other path
// an object where self, absent otherwise. objects counts every object at
// or under the path.
func BucketKind(path string, objects int64, self bool) Kind {
	switch {
	case path == "":
		return KindPrefix
	case strings.HasSuffix(path, "/"):
		switch {
		case objects == 0:
			return KindAbsent
		case self && objects == 1:
			return KindObject
		case self:
			return KindObjectAndPrefix
		default:
			return KindPrefix
		}
	case self:
		return KindObject
	}
	return KindAbsent
}

// KindValidFor reports whether kind can describe an observation of resource.
func KindValidFor(resource extid.Type, kind Kind) bool {
	if kind == KindAbsent {
		return resource == extid.Filesystem || resource == extid.Bucket
	}

	switch resource {
	case extid.Filesystem:
		switch kind {
		case KindFile, KindDirectory, KindSymlink, KindOther:
			return true
		}
	case extid.Bucket:
		switch kind {
		case KindObject, KindPrefix, KindObjectAndPrefix:
			return true
		}
	}

	return false
}

// Coverage describes whether all permitted evidence below a target was visited.
type Coverage string

const (
	// CoverageFull means every permitted entry was visited.
	CoverageFull Coverage = "full"
	// CoverageTruncated means some evidence was omitted.
	CoverageTruncated Coverage = "truncated"
)

// Consistency describes the temporal guarantees of an observation.
type Consistency string

const (
	// ConsistencyBestEffort means an observation is not a point-in-time snapshot.
	ConsistencyBestEffort Consistency = "best_effort"
)

// Target is one canonical path within an already-bound storage resource.
type Target struct {
	Path string
}

// Limits bounds producer work. Zero values mean no caller-requested limit.
type Limits struct {
	MaxEntries  int64
	MaxDuration time.Duration
}

// MultiSource derives observations for a fixed set of paths from one walk of
// the addressed scope. Results with Meaningful false deliberately retain their
// prior persisted observation.
type MultiSource interface {
	ObserveMany(context.Context, Target, []string, Limits) ([]TargetResult, error)
}

// TargetResult is one captured path outcome from a multi-target observation.
// Meaningful reports whether Result may replace the path's prior observation.
type TargetResult struct {
	Path       string
	Result     Result
	Meaningful bool
	// Blocked reports that the read cannot determine absence at this target.
	Blocked bool
	// Unwalked reports that a walk of the folder above the target, which
	// started, never handed on the target's entry, which its lookup found:
	// the result is the lookup's alone, as for a target inside a folder
	// that can be searched but not listed.
	Unwalked bool
	// LeftOutByDesign reports that the target lies at or under a folder
	// the walk leaves out by design, the inventory's own folder: the read
	// did not reach it (Blocked), and that is no shortfall of the read.
	LeftOutByDesign bool
}

// Exclusions contains the fixed diagnostic counters retained with an aggregate.
type Exclusions struct {
	PermissionDenied int64
	NestedMount      int64
	Symlink          int64
	Budget           int64
	IOError          int64
}

// Stats is one inclusive aggregate for a navigable observation scope. Its
// sums are of the known values (Known): UnsizedFiles counts the files of
// Count whose length, and UnmeasuredEntries the entries of a directory
// whose space on disk, the source does not record, as the root's own
// blocks are not in an inventory.
type Stats struct {
	Count int64
	Bytes int64
	// SizeBytes is the file length or sum of lengths for a local measurement.
	// A filesystem inventory may omit lengths while reporting allocation.
	SizeBytes         *int64
	ModifiedAt        *time.Time
	UnsizedFiles      int64
	UnmeasuredEntries int64
	// AllocationUnavailable marks an EntryTree observation that carries logical
	// sizes without POSIX block allocation, so AllocatedBytes stays nil.
	AllocationUnavailable bool
}

// Known is a sum of the known values, measured of which have one and
// missing none (api/v1/spec/api/schemas/Measure.md, "A sum of what is known"): nil when
// some are missing and none was measured, a measured zero included, so that the
// sum is not known to be anything.
func Known(sum, measured, missing int64) *int64 {
	if missing > 0 && measured == 0 && sum == 0 {
		return nil
	}
	return &sum
}

// Exact is the fact group for the exact file or object at an address.
type Exact struct {
	Bytes int64
	// SizeBytes is the file length or sum of lengths for a local measurement.
	// A filesystem inventory may omit lengths while reporting allocation.
	SizeBytes  *int64
	ModifiedAt *time.Time
	// AllocationUnavailable marks an EntryTree observation that carries logical
	// size without POSIX block allocation, so AllocatedBytes stays nil.
	AllocationUnavailable bool
}

// Result is one complete or meaningful lower-bound aggregate observation.
type Result struct {
	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	Kind            Kind
	Coverage        Coverage
	Consistency     Consistency
	Exact           *Exact
	Stats           *Stats
	StartedAt       time.Time
	ObservedAt      time.Time
	Producer        string
	ProducerVersion string
	Exclusions      Exclusions
}
