// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"slices"
)

// EffectiveTagValuePage is one page of the values of one key by its
// effective basis: each member is counted under its effective value of the
// key at keyIndex, the value it sets or the one it inherits, and a member
// the key does not apply to is counted nowhere. Values are in byte order,
// and Total counts every page together, as ListTagValuePage answers the
// values a key is set to.
func EffectiveTagValuePage(members []GroupMember, keyIndex int, query TagListQuery) TagValuePage {
	counts := map[string]int64{}
	for _, member := range members {
		if value := member.Values[keyIndex]; value != nil && !member.Unlisted {
			counts[*value]++
		}
	}

	values := make([]string, 0, len(counts))
	for value := range counts {
		values = append(values, value)
	}
	slices.Sort(values)

	page := TagValuePage{Items: []TagValueCount{}, Total: int64(len(values))}
	if query.After != nil {
		first, found := slices.BinarySearch(values, *query.After)
		if found {
			first++
		}
		values = values[first:]
	}
	if len(values) > query.Limit {
		values = values[:query.Limit]
		page.HasMore = true
	}
	for _, value := range values {
		page.Items = append(page.Items, TagValueCount{Value: value, PathCount: counts[value]})
	}

	return page
}
