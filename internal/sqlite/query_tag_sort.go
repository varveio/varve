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
// ID and path ascending. SQL reads each value's paths when it selects
// the matching rows and the key's intervals are few; otherwise every
// matching row and the tags of the key are read, and sorted in Go.
func selectPathsByTagSort(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	if !matchesInGo(request) {
		resources = slices.Clone(resources)
		rows, total, inSQL, err := tagSortedInSQL(ctx, tx, resources, request)
		if err != nil || inSQL {
			page := tagSortedPage(rows, request)
			page.Total = total
			return page, err
		}
	}

	var rows []tagSorted
	matched := []pathPair{}
	err := forEachMatch(ctx, tx, resources, request, []string{request.SortKey}, func(resource selectedStorage, path string, tags *storageTags) error {
		if request.ListAttributeKeys {
			matched = append(matched, pathPair{StoragePK: resource.StoragePK, Path: path})
		}
		value, found := tags.value(path, request.SortKey)
		rows = append(rows, tagSorted{pk: resource.StoragePK, id: resource.ID, path: path, value: storage.NewTagOrder(value), found: found})
		return nil
	})
	if err != nil {
		return pathSelection{}, err
	}

	page := tagSortedPage(rows, request)
	page.Total = int64(len(rows))
	if request.ListAttributeKeys {
		page.Matched = matched
	}
	return page, nil
}

// tagSortedPage is the page past the request's cursor of rows sorted by
// tag, which hold that page and the row after it.
func tagSortedPage(rows []tagSorted, request storage.PathQuery) pathSelection {
	descending := request.Filter.Descending
	slices.SortFunc(rows, func(left, right tagSorted) int { return compareTagSorted(left, right, descending) })
	first := 0
	if request.AfterStorage != nil {
		value, found := request.AfterKey.Value.(string)
		after := tagSorted{id: *request.AfterStorage, path: request.AfterPath, value: storage.NewTagOrder(value), found: found}
		first = sort.Search(len(rows), func(index int) bool { return compareTagSorted(rows[index], after, descending) > 0 })
	}

	result := pathSelection{Pairs: []pathPair{}}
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

	return result
}

// tagSortedInSQL reads, of each storage, the first page and one more
// past the cursor of a sort by tag whose matching rows SQL selects: the
// runs of the path order of each value of the key, by ranges of the
// paths index, ordered by the values' rank, then path, in statements of
// one value, then two, four and so on until the page fills, so that a
// page of the first values reads only theirs and many values take few
// statements; the runs with no value after them only if the page needs
// them;
// and the matching rows' count. It reports false, having read no paths,
// when a storage has more than maxTagSpans rows or intervals of the key,
// or when no more rows match than the key is set on, which Go sorts for
// less than it takes to find the runs. Each storage keeps the tags read,
// for a sort in Go to use.
func tagSortedInSQL(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) ([]tagSorted, int64, bool, error) {
	tagged := make([][]string, len(resources))
	var taggedCount int64
	for index := range resources {
		tags, err := resources[index].readTags(ctx, tx, []string{request.SortKey}, request.Filter)
		if err != nil {
			return nil, 0, false, err
		}
		resources[index].tags = tags
		var few bool
		if tagged[index], few = tags.tagged(request.SortKey, maxTagSpans, everyValue); !few {
			return nil, 0, false, nil
		}
		taggedCount += int64(len(tagged[index]))
	}

	sorted := make([][]tagValueRuns, len(resources))
	for index, resource := range resources {
		var fewRuns bool
		if sorted[index], fewRuns = resource.tags.valueRuns(request.SortKey, tagged[index], request.Filter.Descending); !fewRuns {
			return nil, 0, false, nil
		}
	}

	var total int64
	for _, resource := range resources {
		count, err := countCandidatePaths(ctx, tx, resource, request.Filter)
		if err != nil {
			return nil, 0, false, err
		}
		total += count
	}
	if total <= taggedCount {
		return nil, 0, false, nil
	}

	var rows []tagSorted
	ascending := request
	ascending.Filter.Descending = false
	cursorValue, cursorFound := request.AfterKey.Value.(string)
	cursor := tagSorted{value: storage.NewTagOrder(cursorValue), found: cursorFound}
	for index, resource := range resources {
		relation := resourceCursorRelation(resource, request.AfterStorage)
		var valued []tagValueRuns
		var unset []tagInterval
		for _, values := range sorted[index] {
			runs := values.runs
			if resource.spans != nil {
				runs = intersectSpans(resource.spans, runs)
			}
			if request.AfterStorage != nil {
				order := compareTagSorted(values.key, cursor, request.Filter.Descending)
				if order < 0 || order == 0 && relation < 0 {
					continue
				}
				if order == 0 && relation == 0 {
					runs = intersectSpans(runs, []tagInterval{{Low: request.AfterPath + "\x00"}})
				}
			}
			if values.key.found {
				valued = append(valued, tagValueRuns{key: values.key, runs: runs})
			} else {
				unset = runs
			}
		}

		var page []tagSorted
		for start, size := 0, 1; start < len(valued) && len(page) <= request.Limit; start, size = start+size, 2*size {
			batch, err := rankedPagePaths(ctx, tx, resource, request.Filter, valued[start:min(start+size, len(valued))], request.Limit+1-len(page))
			if err != nil {
				return nil, 0, false, err
			}
			page = append(page, batch...)
		}
		if len(page) <= request.Limit && len(unset) > 0 {
			none := resource
			none.spans = unset
			paths, err := candidatePagePaths(ctx, tx, none, ascending, false, request.Limit+1-len(page))
			if err != nil {
				return nil, 0, false, err
			}
			for _, path := range paths {
				page = append(page, tagSorted{pk: resource.StoragePK, id: resource.ID, path: path})
			}
		}
		rows = append(rows, page...)
	}
	return rows, total, true, nil
}

// rankedPagePaths are the first limit of the resource's rows the filter
// selects in the runs of valued, by their value's place in it, then by
// path.
func rankedPagePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter, valued []tagValueRuns, limit int) (_ []tagSorted, err error) {
	runs := [][3]any{}
	for rank, values := range valued {
		for _, run := range values.runs {
			runs = append(runs, [3]any{run.Low, runEnd(run.High), rank})
		}
	}
	if len(runs) == 0 {
		return nil, nil
	}

	// sqlc cannot express the dynamically composed runs and candidate filter clauses.
	var statement strings.Builder
	statement.WriteString(`SELECT path, run_rank
FROM (
  SELECT value ->> 0 AS run_low, coalesce(value ->> 1, x'') AS run_high, value ->> 2 AS run_rank
  FROM json_each(?)
) AS run
CROSS JOIN paths
  ON paths.storage_pk = ?
  AND paths.path >= run_low
  AND paths.path < run_high
WHERE TRUE`)
	arguments := []any{jsonArgument(runs), resource.StoragePK}
	resource.spans = nil
	appendCandidateConditions(&statement, &arguments, resource, filter)
	statement.WriteString("\nORDER BY run_rank, path LIMIT ?")
	arguments = append(arguments, limit)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	var page []tagSorted
	for rows.Next() {
		row := tagSorted{pk: resource.StoragePK, id: resource.ID, found: true}
		var rank int
		if err := rows.Scan(&row.path, &rank); err != nil {
			return nil, classify(err)
		}
		row.value = valued[rank].key.value
		page = append(page, row)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return page, nil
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
