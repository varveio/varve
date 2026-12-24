// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"maps"
	"slices"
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
