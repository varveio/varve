// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
)

// TagCondition is one condition on a tag key's value: one of Accepted, or
// no value at all when Missing.
type TagCondition struct {
	Key      string
	Accepted map[string]struct{}
	Missing  bool
}

// TagConditions are the conditions that each key of requested has one of
// its values, by key, then that each key of missing has none.
func TagConditions(requested map[string][]string, missing []string) []TagCondition {
	conditions := make([]TagCondition, 0, len(requested)+len(missing))
	for _, key := range slices.Sorted(maps.Keys(requested)) {
		accepted := make(map[string]struct{}, len(requested[key]))
		for _, value := range requested[key] {
			accepted[value] = struct{}{}
		}
		conditions = append(conditions, TagCondition{Key: key, Accepted: accepted})
	}
	for _, key := range missing {
		conditions = append(conditions, TagCondition{Key: key, Missing: true})
	}
	return conditions
}

// Meets reports whether a value of the key, or none unless found, meets the
// condition.
func (condition TagCondition) Meets(value string, found bool) bool {
	if condition.Missing {
		return !found
	}
	_, accepted := condition.Accepted[value]
	return found && accepted
}

// GroupTagFilter is the tag conditions of a grouped query: Effective on
// effective tags, Direct on tags read where they are set, and Unfiltered
// the keys a path may fail alone and still count in that key's group
// (PathQuery.GroupUnfilteredKeys).
type GroupTagFilter struct {
	Effective, Direct []TagCondition
	Unfiltered        []string
}

// Match reports whether a path whose values effective and direct give
// counts in the groups, and the key whose group it counts in alone, "" for
// every group: the one unfiltered key that every condition it fails is on.
// only is the key whose group it is known to count in alone already, "" for
// none.
func (filter GroupTagFilter) Match(only string, effective, direct func(key string) (value string, found bool)) (string, bool) {
	admits := func(condition TagCondition, value string, found bool) bool {
		switch {
		case condition.Meets(value, found):
			return true
		case only != "":
			return only == condition.Key
		case !slices.Contains(filter.Unfiltered, condition.Key):
			return false
		}
		only = condition.Key
		return true
	}
	for _, condition := range filter.Effective {
		if value, found := effective(condition.Key); !admits(condition, value, found) {
			return "", false
		}
	}
	for _, condition := range filter.Direct {
		if value, found := direct(condition.Key); !admits(condition, value, found) {
			return "", false
		}
	}
	return only, true
}

// AdmitsCondition reports whether a row already admitted to every group
// (only == "") or to only's group alone meets condition, and the group it
// then counts in: "" for every group when it meets condition whole, and
// otherwise the one key of Unfiltered whose own conditions are all it
// fails. A nil condition admits the row to its existing group.
func (filter GroupTagFilter) AdmitsCondition(condition PathCondition, row ConditionRow, only string) (string, bool) {
	if condition == nil {
		return only, true
	}
	switch {
	case only != "":
		if condition.MatchesWithout(row, only) {
			return only, true
		}
		return "", false
	case condition.Matches(row):
		return "", true
	}
	for _, key := range filter.Unfiltered {
		if condition.MatchesWithout(row, key) {
			return key, true
		}
	}

	return "", false
}

// DeferAutomatic reports whether a matching automatic registration that
// has a manual registration above it in the query's place should be
// deferred so its objects count under that manual ancestor instead of as
// its own group match. It returns false when request explicitly selects
// automatic registrations or excludes manual ones, or when condition
// matches the row only because of its registration method.
func (filter GroupTagFilter) DeferAutomatic(request PathFilter, condition PathCondition, row ConditionRow, only string) bool {
	if request.Automatic != nil && *request.Automatic {
		return false
	}
	if len(request.RegistrationMethods) > 0 && !slices.Contains(request.RegistrationMethods, RegisteredManually) {
		return false
	}
	if condition == nil || row.Facts == nil {
		return true
	}
	facts := *row.Facts
	facts.RegistrationMethod = RegisteredManually
	row.Facts = &facts
	_, manual := filter.AdmitsCondition(condition, row, only)
	return manual
}

// GroupInsideFilter evaluates whether a registered path that a grouped
// query's filter did not match is inside its nearest matching ancestor
// path on the partition basis.
type GroupInsideFilter struct {
	Tags      GroupTagFilter
	Condition PathCondition
}

// NewGroupInsideFilter builds the inside-membership filter for request.
// Tags.Direct holds every direct-tag condition of request.Filter, because
// paths inside a match were not pre-filtered by direct-tag predicates.
func NewGroupInsideFilter(request PathQuery) GroupInsideFilter {
	return GroupInsideFilter{
		Tags: GroupTagFilter{
			Effective:  TagConditions(request.Tags, request.Filter.TagsMissing),
			Direct:     TagConditions(request.Filter.DirectTags, nil),
			Unfiltered: request.GroupUnfilteredKeys,
		},
		Condition: UnselectedCondition(request.Filter.Condition),
	}
}

// TagKeys returns the sorted, deduplicated tag keys that Inside may read
// (effective, missing, direct and condition tag keys).
func (filter GroupInsideFilter) TagKeys() []string {
	var keys []string
	for _, condition := range filter.Tags.Effective {
		keys = append(keys, condition.Key)
	}
	for _, condition := range filter.Tags.Direct {
		keys = append(keys, condition.Key)
	}
	if filter.Condition != nil {
		keys = append(keys, filter.Condition.TagKeys()...)
		keys = append(keys, filter.Condition.DirectTagKeys()...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// Inside reports whether path, which the query's filter did not match, is
// inside ancestor (the nearest matching path above it), and the group it
// then counts in alone ("" for every group).
//
// The filter is evaluated with path's effective tags, and for direct-tag
// conditions with the value set nearest path from path up to ancestor
// (inclusive); every other fact of ancestorRow (path, attributes, facts)
// stays ancestor's. only is the group ancestor counts in alone, "" for
// every group.
func (filter GroupInsideFilter) Inside(
	kind extid.Type,
	path, ancestor string,
	only string,
	ancestorRow ConditionRow,
	effective func(key string) (value string, found bool),
	directAt func(at, key string) (value string, found bool),
) (string, bool) {
	setToAncestor := func(key string) (string, bool) {
		above := AncestorsFor(kind, path)
		for at, ok := above.Next(); ok; at, ok = above.Next() {
			if value, set := directAt(at, key); set {
				return value, true
			}
			if at == ancestor {
				break
			}
		}
		return "", false
	}

	groupOnly, ok := filter.Tags.Match(only, effective, setToAncestor)
	if !ok {
		return "", false
	}
	if filter.Condition == nil {
		return groupOnly, true
	}

	row := ancestorRow
	row.Tags = make(map[string]string, len(filter.Condition.TagKeys()))
	for _, key := range filter.Condition.TagKeys() {
		if value, found := effective(key); found {
			row.Tags[key] = value
		}
	}
	row.DirectTags = make(map[string]string, len(filter.Condition.DirectTagKeys()))
	for _, key := range filter.Condition.DirectTagKeys() {
		if value, found := setToAncestor(key); found {
			row.DirectTags[key] = value
		}
	}
	return filter.Tags.AdmitsCondition(filter.Condition, row, groupOnly)
}

// InsideCandidates returns, of the registered paths of one storage of type
// kind, those not in a set of sets that are inside the nearest path above
// them in that set, keyed by path with the sorted set keys ("" for the
// summary, and each unfiltered key whose group it counts in). inside
// reports whether path is inside ancestor and the sole group key it counts
// in, or "" for every group.
func InsideCandidates(kind extid.Type, registered []string, sets map[string][]string, inside func(path, ancestor string) (only string, ok bool)) map[string][]string {
	result := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(sets)) {
		matched := make(map[string]bool, len(sets[key]))
		for _, path := range sets[key] {
			matched[path] = true
		}
		for _, path := range registered {
			if matched[path] {
				continue
			}
			ancestor, ok := NearestAbove(kind, path, func(above string) bool { return matched[above] })
			if !ok {
				continue
			}
			if only, ok := inside(path, ancestor); ok && (only == "" || only == key) {
				result[path] = append(result[path], key)
			}
		}
	}
	return result
}
