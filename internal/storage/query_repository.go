// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathcond"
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

// PathCondition is pathcond.PathCondition.
type PathCondition = pathcond.PathCondition

// AttributeTerm is pathcond.AttributeTerm.
type AttributeTerm = pathcond.AttributeTerm

// ConditionRow is pathcond.ConditionRow.
type ConditionRow = pathcond.ConditionRow

// PathFacts is pathcond.PathFacts.
type PathFacts = pathcond.PathFacts

// MachineScope selects the rows of a machine's Filesystems at or below an
// absolute path on that machine, compared by components with each
// Filesystem's registration locator; "/" is the whole machine.
type MachineScope struct {
	ID   extid.MachineID
	Path string
}

// ObservedState is pathcond.ObservedState.
type ObservedState = pathcond.ObservedState

// The refresh states of a path row, as pathcond defines them.
const (
	ObservedNever     = pathcond.ObservedNever
	ObservedAbsent    = pathcond.ObservedAbsent
	ObservedTruncated = pathcond.ObservedTruncated
	ObservedFull      = pathcond.ObservedFull
)

// TimeRange is pathcond.TimeRange.
type TimeRange = pathcond.TimeRange

// ByteRange is pathcond.ByteRange.
type ByteRange = pathcond.ByteRange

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

// PathQuerySortField is pathcond.PathQuerySortField.
type PathQuerySortField = pathcond.PathQuerySortField

// The storage-query orderings, as pathcond defines them.
const (
	PathQuerySortPath           = pathcond.PathQuerySortPath
	PathQuerySortRegisteredAt   = pathcond.PathQuerySortRegisteredAt
	PathQuerySortSize           = pathcond.PathQuerySortSize
	PathQuerySortStatsCount     = pathcond.PathQuerySortStatsCount
	PathQuerySortObservedAt     = pathcond.PathQuerySortObservedAt
	PathQuerySortModifiedAt     = pathcond.PathQuerySortModifiedAt
	PathQuerySortSizeBytes      = pathcond.PathQuerySortSizeBytes
	PathQuerySortAllocatedBytes = pathcond.PathQuerySortAllocatedBytes
	PathQuerySortShownBytes     = pathcond.PathQuerySortShownBytes
	PathQuerySortFileCount      = pathcond.PathQuerySortFileCount
	PathQuerySortAttribute      = pathcond.PathQuerySortAttribute
	PathQuerySortTag            = pathcond.PathQuerySortTag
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
	// LastRegistration is the key of the last record's registration,
	// read in the result's own snapshot. It is required, nonzero, whenever
	// HasMore is set and Records are read, and keeps RegistrationKey's
	// guarantees: a cursor ending at a long path carries it in place of
	// the path. A zero key then is a failure of the store, which the
	// server answers INTERNAL.
	LastRegistration RegistrationKey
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
