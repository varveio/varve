// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// QueryRepository filters, sorts, pages and searches registered paths.
type QueryRepository interface {
	QueryPaths(context.Context, PathQuery) (PathQueryResult, error)
	SearchPaths(context.Context, PathSearch) (PathSearchResult, error)
}

// PathFilter is what the rows of a query meet: the storages and place
// they are in, and the conditions on each row.
type PathFilter struct {
	StorageIDs     []extid.StorageID
	MatchNoStorage bool
	Path           *string
	// Ancestor, when set, keeps the rows at or under it by whole
	// components, as AtOrUnder does. Without StorageIDs it applies to
	// every storage that can hold the path.
	Ancestor *string
	// StrictlyUnder leaves out the row at Ancestor itself, keeping only
	// the rows under it.
	StrictlyUnder bool
	// LeaveOutOwn leaves out Varve's own paths: every row at or under the
	// folder that holds a row Varve tagged with OwnContentsTag.
	LeaveOutOwn bool
	// Machine, when set, is exclusive with StorageIDs and Path: the rows of
	// the machine's Filesystems that its path covers. The repository expands
	// it in the snapshot of the read that uses it, and fails with
	// ErrMachineNotFound for a machine the record does not have.
	Machine      *MachineScope
	RegisteredAt TimeRange
	// Size bounds the observed size; rows without one never match a bound.
	Size ByteRange
	// SizeBytes bounds the observed sum of lengths, the entry's for a file
	// or object and the subtree's otherwise; rows without one never match.
	SizeBytes ByteRange
	// AllocatedBytes bounds the observed space on disk, the entry's for a
	// file and the subtree's for a folder; a Bucket's paths have none and
	// never match.
	AllocatedBytes ByteRange
	// ShownBytes bounds the figure a path is shown by: its space on disk
	// on a Filesystem and its length on a Bucket; rows without one never
	// match.
	ShownBytes ByteRange
	// FileCount bounds the number of files: 1 for a file or object and
	// the subtree's count otherwise; rows without one never match.
	FileCount ByteRange
	// ObservedAt bounds the last refresh time; never-refreshed rows never match a bound.
	ObservedAt TimeRange
	// ModifiedAt bounds the kind-governed newest source modification time;
	// rows without a known modification time never match a bound.
	ModifiedAt TimeRange
	// Terms are literal substrings that must each match the row's path,
	// direct description, direct tag value, or attribute key or string value.
	Terms []string
	// Observed admits rows in any of these refresh states; empty admits all.
	Observed []ObservedState
	// Automatic, when set, admits only the automatic registrations, or
	// only the manual ones (RegistrationMethod.Automatic);
	// RegistrationMethods, when any, only those registered by one of them
	// (PathRecord.RegistrationMethod). LeaveOutAutomatic leaves out the
	// automatic registrations.
	Automatic           *bool
	RegistrationMethods []RegistrationMethod
	LeaveOutAutomatic   bool
	// TagsMissing lists tag keys the row must have no effective value for.
	TagsMissing []string
	// DirectTags matches values set on the exact path row.
	DirectTags map[string][]string
	// Condition, when set, must hold for the row as well; the repository
	// checks it for each row the other members select.
	Condition  PathCondition
	Descending bool
}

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
	// level that read the tag key alone, as GroupUnfilteredKeys leaves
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

// MachineScope selects the rows of a machine's Filesystems at or below an
// absolute path on that machine, compared by components with each
// Filesystem's registration locator; "/" is the whole machine.
type MachineScope struct {
	ID   extid.MachineID
	Path string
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

// PathQuery applies ordinary and effective-tag filters before cursor seeking
// and pagination. Tags are returned only for the page rows when requested.
type PathQuery struct {
	Filter       PathFilter
	Tags         map[string][]string
	AfterStorage *extid.StorageID
	AfterPath    string
	AfterKey     PathQuerySortKey
	SortField    PathQuerySortField
	Limit        int
	IncludeTags  bool
	SkipItems    bool
	// GroupKeys, when set, asks for every matching row as a GroupMember
	// with its effective value of each key, in this order.
	GroupKeys []string
	// Summary asks for every matching row as a GroupMember, as GroupKeys
	// does, for the figures of them all.
	Summary bool
	// GroupUnfilteredKeys are group keys each excluded from its own
	// conditions: its effective, direct and missing tags and the parts
	// of Filter.Condition that read it alone. A member that fails only
	// one key's is a GroupOnly member of that key's group alone.
	GroupUnfilteredKeys []string
	// SortKey is the attribute key PathQuerySortAttribute orders by, or
	// the tag key PathQuerySortTag does.
	SortKey string
	// GroupAttributes are attribute keys whose values each GroupMember
	// carries, in this order.
	GroupAttributes []string
	// GroupRecordOnly reads no inventory for the GroupMembers: their
	// storages have none in use in InventoryInUse.
	GroupRecordOnly bool
	// ListAttributeKeys asks for the attribute keys of the matching rows,
	// and for Total when neither items nor groups are read.
	ListAttributeKeys bool
}

// AttributeKeyCount is one attribute key set on matching paths: the paths
// that carry it, those of them whose value is a number or a string, and
// the least and greatest number, nil when no value is one.
type AttributeKeyCount struct {
	Key         string
	PathCount   int64
	NumberCount int64
	StringCount int64
	Min         *float64
	Max         *float64
}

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
	// SortKey set on the row: numbers by value before strings by
	// bytes, a boolean as the string true or false, null without one.
	PathQuerySortAttribute PathQuerySortField = "attribute"
	// PathQuerySortTag orders by the effective value of the tag SortKey,
	// as TagOrder.Compare does, null when no value of it applies.
	PathQuerySortTag PathQuerySortField = "tag"
)

// PathQuerySortKey is one row's primary ordering value for a value-sorted query.
// Time and Number hold measured values.
// A nil Time or Number for the corresponding sort means an unknown value.
// Value is an attribute sort's float64 or string value, or a tag sort's
// string value, nil for none.
type PathQuerySortKey struct {
	Time   *time.Time
	Number *int64
	Value  any
}

// PathQueryResult is one stable-snapshot storage query result.
type PathQueryResult struct {
	Records []PathRecord
	Tags    map[string][]TagRecord
	Total   int64
	// OmittedAutomatic is how many automatic registrations the filter
	// matches but for LeaveOutAutomatic, which leaves them out.
	OmittedAutomatic int64
	HasMore          bool
	LastKey          PathQuerySortKey
	// StorageSlugs are the recorded slugs of the page's storages.
	StorageSlugs map[string]*string
	// GroupMembers are the rows that match the filter or contribute to a group.
	GroupMembers []GroupMember
	// GroupOnly maps a member offset to the sole group it can contribute to.
	GroupOnly map[int]string
	// GroupUnfilteredKeys are the keys whose groups count a set of members
	// of their own (PathQuery.GroupUnfilteredKeys), nil without.
	GroupUnfilteredKeys []string
	// InventoryInUse are the storages of GroupMembers that have an
	// inventory in use.
	InventoryInUse map[extid.StorageID]GroupInventory
	// AttributeKeys are the attribute keys of the matching rows in byte
	// order, when ListAttributeKeys asks for them.
	AttributeKeys []AttributeKeyCount
}

// SearchMatchedField identifies direct retained text that matched at least one term.
type SearchMatchedField string

const (
	// SearchMatchedPath reports a canonical path match.
	SearchMatchedPath SearchMatchedField = "path"
	// SearchMatchedDescription reports a direct description match.
	SearchMatchedDescription SearchMatchedField = "description"
	// SearchMatchedTagValue reports a direct tag-value match.
	SearchMatchedTagValue SearchMatchedField = "tag_value"
	// SearchMatchedAttribute reports a direct attribute key or string-value match.
	SearchMatchedAttribute SearchMatchedField = "attribute"
)

// PathSearch applies literal text terms and effective-tag filters to retained paths.
type PathSearch struct {
	Terms []string
	Tags  map[string][]string
	Limit int
}

// PathSearchMatch is one ordered retained path search match.
type PathSearchMatch struct {
	PathRecord
	// StorageSlug is nil for a Filesystem without an alias.
	StorageSlug   *string
	MatchedFields []SearchMatchedField
	MatchedKeys   []string
}

// PathSearchResult is one stable-snapshot search result and its projection tags.
type PathSearchResult struct {
	Records []PathSearchMatch
	Tags    map[string][]TagRecord
	Total   int64
}
