// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// tagSorted is one matching row of a sort by tag: its storage and path,
// and its effective value of the key, if one applies, read for ordering.
type tagSorted struct {
	pk    int64
	id    extid.StorageID
	path  string
	value storage.TagOrder
	found bool
}

// selectPathsByTagSort pages the rows the query matches by their effective
// value of the tag request.SortKey, as storage.TagOrder orders two
// values: a row with no value last in either direction, ties by storage
// ID and path ascending. It reads every matching row and the tags of the
// key, then seeks past the cursor in Go.
func selectPathsByTagSort(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	var rows []tagSorted
	matched := []pathPair{}
	err := forEachMatch(ctx, tx, resources, request, []string{request.SortKey}, func(resource selectedStorage, path string, direct directTagIndex) error {
		if request.ListAttributeKeys {
			matched = append(matched, pathPair{StoragePK: resource.StoragePK, Path: path})
		}
		value, found := effectiveTagValue(resource.ID.Type, path, direct, request.SortKey)
		rows = append(rows, tagSorted{pk: resource.StoragePK, id: resource.ID, path: path, value: storage.NewTagOrder(value), found: found})
		return nil
	})
	if err != nil {
		return pathSelection{}, err
	}

	descending := request.Filter.Descending
	slices.SortFunc(rows, func(left, right tagSorted) int { return compareTagSorted(left, right, descending) })
	first := 0
	if request.AfterStorage != nil {
		value, found := request.AfterKey.Value.(string)
		after := tagSorted{id: *request.AfterStorage, path: request.AfterPath, value: storage.NewTagOrder(value), found: found}
		first = sort.Search(len(rows), func(index int) bool { return compareTagSorted(rows[index], after, descending) > 0 })
	}

	result := pathSelection{Pairs: []pathPair{}, Total: int64(len(rows))}
	if request.ListAttributeKeys {
		result.Matched = matched
	}
	page := rows[first:]
	if len(page) > request.Limit {
		page, result.HasMore = page[:request.Limit], true
	}
	for _, row := range page {
		result.Pairs = append(result.Pairs, pathPair{StoragePK: row.pk, Path: row.path})
	}
	if len(page) > 0 {
		if last := page[len(page)-1]; last.found {
			result.LastKey.Value = last.value.Text
		}
	}

	return result, nil
}

// compareTagSorted orders two rows of a sort by tag: by value in the
// direction asked, a row with none last, then by storage ID and path.
func compareTagSorted(left, right tagSorted, descending bool) int {
	switch {
	case left.found && right.found:
		order := left.value.Compare(right.value)
		if descending {
			order = -order
		}
		if order != 0 {
			return order
		}
	case left.found:
		return -1
	case right.found:
		return 1
	}
	if order := compareStorageID(left.id, right.id); order != 0 {
		return order
	}

	return strings.Compare(left.path, right.path)
}
