// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/storagepath"
)

// QueryRepository filters, sorts and pages registered paths.
type QueryRepository interface {
	QueryPaths(context.Context, PathQuery) (PathQueryResult, error)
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
	// on a machine's Filesystem, and its length on a Bucket and on a remote
	// or imported Filesystem; rows without one never match.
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

// InPlace reports whether path, of the storage id, is at or under filter's
// Ancestor, or under it alone when the filter is StrictlyUnder; every path
// is when it has none.
func (filter PathFilter) InPlace(id extid.StorageID, path string) bool {
	ancestor := filter.Ancestor
	if ancestor == nil {
		return true
	}
	if !AtOrUnder(id, *ancestor, path) {
		return false
	}
	if !filter.StrictlyUnder {
		return true
	}
	// A Bucket ancestor named without its trailing / names that prefix too.
	prefix := storagepath.IsBucketObject(id.Type, *ancestor)
	return path != *ancestor && (!prefix || path != *ancestor+"/")
}

// NeedsOwnMetadata reports whether every row filter matches carries a tag
// or an attribute set on the path itself under a key outside
// ReservedKeyPrefix. No automatic registration carries one, because
// writing user metadata promotes the registration to manual; a store can
// use this to skip counting omitted automatic registrations.
func (filter PathFilter) NeedsOwnMetadata() bool {
	for key := range filter.DirectTags {
		if !strings.HasPrefix(key, ReservedKeyPrefix) {
			return true
		}
	}
	if filter.Condition == nil {
		return false
	}
	terms, _ := filter.Condition.AttributeConjuncts()
	for _, term := range terms {
		if !term.Negated && !strings.HasPrefix(term.Key, ReservedKeyPrefix) {
			return true
		}
	}

	return false
}

// PathCondition is pathcond.PathCondition.
type PathCondition = pathcond.PathCondition

// UnselectedCondition is the condition a repository checks on the rows its
// statements select: none when they check all of it, as its attribute
// conjuncts.
func UnselectedCondition(condition PathCondition) PathCondition {
	if condition == nil {
		return nil
	}
	if _, whole := condition.AttributeConjuncts(); whole {
		return nil
	}

	return condition
}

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

// ObservedStateOf is the refresh state of a path row whose retained
// observation has kind and coverage, kind "" for none.
func ObservedStateOf(kind observation.Kind, coverage observation.Coverage) ObservedState {
	switch {
	case kind == "":
		return ObservedNever
	case kind == observation.KindAbsent:
		return ObservedAbsent
	case coverage == observation.CoverageTruncated:
		return ObservedTruncated
	}
	return ObservedFull
}

// TimeRange is pathcond.TimeRange.
type TimeRange = pathcond.TimeRange

// emptyTimeBound is a valid UTC microsecond Instant used for both GTE and LT
// when a normalized TimeRange cannot match any stored instant, so even a
// caller that ignores the empty return value evaluates an unsatisfiable
// predicate (v >= t AND v < t).
var emptyTimeBound = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)

// NormalizeTimeRange normalizes r's bounds to microsecond-precision Instants
// via CeilInstant so every record store compares timestamps at the microsecond
// precision the record keeps.
//
// It reports empty for clearly unsatisfiable ranges (GTE at or after LT after
// ceiling, GTE past year 9999, or LT before year 0). When empty is true,
// normalized holds an unsatisfiable microsecond range [t, t) with Given set.
// When a non-nil bound is dropped as always satisfied (for example, LT rolling
// past year 9999), Given is set so null timestamps remain excluded.
func NormalizeTimeRange(r TimeRange) (normalized TimeRange, empty bool) {
	if !r.Given && r.GTE == nil && r.LT == nil {
		return TimeRange{}, false
	}

	var gte, lt *time.Time
	if r.GTE != nil {
		gte = new(CeilInstant(*r.GTE))
	}
	if r.LT != nil {
		lt = new(CeilInstant(*r.LT))
	}

	switch {
	case gte != nil && lt != nil && !gte.Before(*lt),
		gte != nil && gte.Year() > 9999,
		lt != nil && lt.Year() < 0:
		return TimeRange{GTE: new(emptyTimeBound), LT: new(emptyTimeBound), Given: true}, true
	}

	normalized.Given = true
	if gte != nil && gte.Year() >= 0 {
		normalized.GTE = gte
	}
	if lt != nil && lt.Year() <= 9999 {
		normalized.LT = lt
	}

	return normalized, false
}

// NormalizeTimeBounds returns filter with RegisteredAt, ObservedAt and
// ModifiedAt normalized to microsecond-precision Instants via
// NormalizeTimeRange. It reports empty when any normalized time range cannot
// match any stored instant.
func (filter PathFilter) NormalizeTimeBounds() (normalized PathFilter, empty bool) {
	normalized = filter
	var regEmpty, obsEmpty, modEmpty bool
	normalized.RegisteredAt, regEmpty = NormalizeTimeRange(filter.RegisteredAt)
	normalized.ObservedAt, obsEmpty = NormalizeTimeRange(filter.ObservedAt)
	normalized.ModifiedAt, modEmpty = NormalizeTimeRange(filter.ModifiedAt)

	return normalized, regEmpty || obsEmpty || modEmpty
}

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
	// IncludeFacets asks for typed value counts for each attribute key in Facets.
	IncludeFacets bool
	// Facets names 1 to MaxFacetKeys unique attribute keys to facet the
	// matching rows by. Required when IncludeFacets is true and refused otherwise.
	Facets []string
	// FacetLimit is the most typed value buckets to return for each facet key
	// (1 to MaxFacetLimit; 0 uses DefaultFacetLimit when IncludeFacets is true).
	FacetLimit int
}

// AttributeKeyCount is one attribute key set on matching paths: the paths
// that carry it, those of them whose value is a number, a string, or a
// string array, and the least and greatest number, nil when no value is one.
type AttributeKeyCount struct {
	Key         string
	PathCount   int64
	NumberCount int64
	StringCount int64
	ArrayCount  int64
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

// PathQuerySortKey is pathcond.PathQuerySortKey.
type PathQuerySortKey = pathcond.PathQuerySortKey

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
	// Facets are the typed value counts for the requested facet keys in
	// request order, when IncludeFacets asks for them.
	Facets []PathAttributeFacet
}
