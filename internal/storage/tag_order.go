// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathcond"
)

// TagOrder is pathcond.TagOrder.
type TagOrder = pathcond.TagOrder

// NewTagOrder reads a tag value for ordering, as pathcond.NewTagOrder does.
func NewTagOrder(text string) TagOrder {
	return pathcond.NewTagOrder(text)
}

// TagSortPair is one effective key and value used in a listing sort.
type TagSortPair struct {
	Key   string `json:"k"`
	Value string `json:"v"`
}

// TagSortIndex groups direct tags by address for effective tag lookups.
type TagSortIndex map[string]map[string]string

// IndexSortTags indexes the direct tags of one storage.
func IndexSortTags(tags []TagRecord) TagSortIndex {
	index := make(TagSortIndex)
	for _, tag := range tags {
		if index[tag.Path] == nil {
			index[tag.Path] = make(map[string]string)
		}
		index[tag.Path][tag.Key] = tag.Value
	}
	return index
}

// Effective returns the effective pairs in byte order by key.
func (index TagSortIndex) Effective(id extid.StorageID, path string) []TagSortPair {
	effective := make(map[string]string)
	for _, ancestor := range PathAndAbove(id, path) {
		for key, value := range index[ancestor] {
			if _, seen := effective[key]; !seen {
				effective[key] = value
			}
		}
	}
	var pairs []TagSortPair
	for _, key := range slices.Sorted(maps.Keys(effective)) {
		pairs = append(pairs, TagSortPair{Key: key, Value: effective[key]})
	}
	return pairs
}

// CompareTagSortPairs orders two sorted effective tag-pair slices bytewise by
// key then value, matching EntrySortTags and listPaths tag ordering.
func CompareTagSortPairs(left, right []TagSortPair) int {
	return slices.CompareFunc(left, right, func(left, right TagSortPair) int {
		if order := cmp.Compare(left.Key, right.Key); order != 0 {
			return order
		}
		return cmp.Compare(left.Value, right.Value)
	})
}

// TagListQuery asks for one page of the tag keys in use, or of one key's
// values: those after After, at most Limit, leaving out Varve's own paths
// when LeaveOutOwn is set.
type TagListQuery struct {
	LeaveOutOwn bool
	After       *string
	Limit       int
}

// TagKeyCount is one tag key in use: the paths it is set on and its
// different values.
type TagKeyCount struct {
	Key        string
	PathCount  int64
	ValueCount int64
}

// TagValueCount is one value a key is set to, and on how many paths.
type TagValueCount struct {
	Value     string
	PathCount int64
}

// TagKeyPage is one page of the keys in use, in key order comparing bytes;
// Total counts every page together.
type TagKeyPage struct {
	Items   []TagKeyCount
	Total   int64
	HasMore bool
}

// TagValuePage is one page of a key's values, in value order comparing
// bytes; Total counts every page together.
type TagValuePage struct {
	Items   []TagValueCount
	Total   int64
	HasMore bool
}
