// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import "time"

// PathCondition is a condition on one row, read from the row's path, its
// effective values of TagKeys, the values of DirectTagKeys set on the row
// itself, its own values of AttributeKeys and, when ReadsFacts, its facts.
type PathCondition interface {
	TagKeys() []string
	DirectTagKeys() []string
	AttributeKeys() []string
	ReadsFacts() bool
	// Matches reports whether the row meets the condition; a key the row
	// does not carry is absent from its maps.
	Matches(row ConditionRow) bool
	// MatchesWithout is Matches without the conditions joined at the top
	// level that read the tag key alone, as storage.PathQuery.GroupUnfilteredKeys leaves
	// them out.
	MatchesWithout(row ConditionRow, key string) bool
	// AttributeConjuncts are tests on attributes that every row meeting
	// the condition meets, so a repository may select rows by them first.
	// Whole reports that a row meeting them all meets the condition.
	AttributeConjuncts() (terms []AttributeTerm, whole bool)
}

// AttributeTerm is a test on one attribute: the row carries Key; with
// Operator, its value compares to Bound by it, ">", ">=", "<" or "<=",
// Bound and the value both a float64 or both a string compared by bytes;
// otherwise, with Values or Globs, its value equals one of Values, each
// a string, float64 or bool, or is text a glob of Globs matches: the
// glob's parts in order, any text between them, the first at the start
// and the last at the end.
type AttributeTerm struct {
	Key      string
	Operator string
	Bound    any
	Values   []any
	Globs    [][]string
}

// ConditionRow is what a PathCondition reads of one row. Tags are its
// effective values of the condition's TagKeys, DirectTags the values of
// its DirectTagKeys set on the row itself, and Attributes its values of
// AttributeKeys as JSON decodes them. Facts is nil unless the condition
// ReadsFacts.
type ConditionRow struct {
	Path       string
	Tags       map[string]string
	DirectTags map[string]string
	Attributes map[string]any
	Facts      *PathFacts
}

// PathFacts are the figures and times of a row's last refresh, as a
// query's built-in fields name them: ShownBytes for size, SizeBytes for
// file_size, AllocatedBytes for on_disk, FileCount for files, ModifiedAt,
// RefreshedAt and RegisteredAt for modified, refreshed and registered,
// and Refresh for refresh. A nil figure or time is one the row has none
// of.
type PathFacts struct {
	ShownBytes, SizeBytes, AllocatedBytes, FileCount *int64
	ModifiedAt, RefreshedAt                          *time.Time
	RegisteredAt                                     time.Time
	Refresh                                          ObservedState
	RegistrationMethod                               RegistrationMethod
}

// ObservedState is the refresh state of a path row's retained observation.
// The four states are mutually exclusive.
type ObservedState string

const (
	// ObservedNever is a row with no retained observation.
	ObservedNever ObservedState = "never"
	// ObservedAbsent is a row whose last refresh found nothing at its path.
	ObservedAbsent ObservedState = "absent"
	// ObservedTruncated is a present row whose last refresh had truncated coverage.
	ObservedTruncated ObservedState = "truncated"
	// ObservedFull is a present row whose last refresh had full coverage.
	ObservedFull ObservedState = "full"
)

// TimeRange bounds a nullable timestamp with an inclusive lower bound and an
// exclusive upper bound. Given means the range was supplied, so a row with
// no timestamp does not match even when both bounds are open.
type TimeRange struct {
	GTE   *time.Time
	LT    *time.Time
	Given bool
}

// ByteRange bounds a nullable byte count with an inclusive lower bound and an
// exclusive upper bound. Given means the range was supplied, so a row with
// no count does not match even when both bounds are open.
type ByteRange struct {
	GTE   *int64
	LT    *int64
	Given bool
}
