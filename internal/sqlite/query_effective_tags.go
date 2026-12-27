// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

const (
	tagAncestorQueryChunkSize = 200
	tagKeyQueryChunkSize      = 500
)

// nearestTagAncestry admits `ancestor` path rows at paths.path or an ancestor:
// component-wise for a Filesystem, literal delimiter spelling for a Bucket.
func nearestTagAncestry(resourceType extid.Type) string {
	if resourceType == extid.Bucket {
		return `ancestor.path = paths.path
        OR ancestor.path = ''
        OR (
          substr(ancestor.path, -1) = '/'
          AND substr(paths.path, 1, length(ancestor.path)) = ancestor.path
        )`
	}

	return `ancestor.path = paths.path
        OR ancestor.path = ''
        OR (
          paths.path >= ancestor.path || '/'
          AND paths.path < ancestor.path || '0'
        )`
}

// appendEffectiveTagCondition matches, for every key of tags, the nearest
// ancestor-or-self value of the key against its values, as
// effectiveTagFilter.matches does in Go (ancestor-first plan: resolve
// registered ancestors in paths(storage_pk, path) and probe
// path_tags(path_pk, key) by PK).
func appendEffectiveTagCondition(statement *strings.Builder, arguments *[]any, resourceType extid.Type, tags map[string][]string) {
	statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM json_each(?) AS wanted
      WHERE coalesce((
        SELECT nearest.value
        FROM paths AS ancestor
        JOIN path_tags AS nearest
          ON nearest.path_pk = ancestor.path_pk
        WHERE ancestor.storage_pk = paths.storage_pk
          AND nearest.key = wanted.key
          AND (
          ` + nearestTagAncestry(resourceType) + `
          )
        ORDER BY length(ancestor.path) DESC
        LIMIT 1
      ) IN (SELECT value FROM json_each(wanted.value)), 0) = 0
    )`)
	*arguments = append(*arguments, jsonArgument(tags))
}

// effectiveTagFilter are the conditions on a path's effective tags. SQL can
// only find that a path has no value of a key by reading every tag of the
// key for each row, so a missing key is matched here, with the effective
// values, over the candidates.
type effectiveTagFilter []storage.TagCondition

type directTagIndex map[string]map[string]string

func (index directTagIndex) add(path, key, value string) {
	byKey := index[path]
	if byKey == nil {
		byKey = map[string]string{}
		index[path] = byKey
	}
	byKey[key] = value
}

func (filter effectiveTagFilter) matches(path string, tags *storageTags) bool {
	for _, requested := range filter {
		if !requested.Meets(tags.value(path, requested.Key)) {
			return false
		}
	}

	return true
}

// selectFilteredPaths pages the rows the query matches, its effective and
// missing tags and its PathCondition matched in Go over the rows SQL
// selects by the rest.
func selectFilteredPaths(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	scan := filteredPathScan{Request: request}
	if needsMatched(request) {
		scan.Selection.Matched = []pathPair{}
	}
	err := forEachMatch(ctx, tx, resources, request, nil, func(resource selectedStorage, path string, _ *storageTags) error {
		scan.consider(resource, path)
		return nil
	})

	return scan.Selection, err
}

// forEachMatch calls visit with each row the request's filter matches,
// ignoring its cursor and limit: its effective and missing tags and its
// PathCondition are matched in Go over the rows SQL selects by the rest.
// Rows come storage by storage, in path order, each with the tags loaded
// for its storage, which hold the effective values of extraKeys too.
func forEachMatch(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, extraKeys []string, visit func(resource selectedStorage, path string, tags *storageTags) error) error {
	scan := newMatchScan(request, extraKeys...)
	for _, resource := range resources {
		_, err := scan.drain(ctx, tx, resource, func(path string, tags *storageTags, _ *candidateValues) error {
			return visit(resource, path, tags)
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// matchScan reads the rows a request's filter matches, one storage at a
// time: SQL selects candidates by every member it can check, and Go
// matches the effective and missing tags and the PathCondition.
type matchScan struct {
	filter     effectiveTagFilter
	load       []string
	candidates storage.PathFilter
	columns    candidateColumns
}

func newMatchScan(request storage.PathQuery, extraKeys ...string) matchScan {
	candidates := request.Filter
	candidates.TagsMissing = nil

	return matchScan{
		filter:     storage.TagConditions(request.Tags, request.Filter.TagsMissing),
		load:       loadedTagKeys(request, extraKeys...),
		candidates: candidates,
		columns:    candidateColumns{condition: storage.UnselectedCondition(request.Filter.Condition)},
	}
}

// drain calls visit with each of the storage's matching rows, in path
// order, and reports how many candidates it read.
func (scan matchScan) drain(ctx context.Context, tx *sql.Tx, resource selectedStorage, visit func(path string, tags *storageTags, values *candidateValues) error) (int, error) {
	tags, err := resource.readTags(ctx, tx, scan.load, scan.candidates)
	if err != nil {
		return 0, err
	}
	rows, err := candidatePathCursor(ctx, tx, resource, scan.candidates, scan.columns)
	if err != nil {
		return 0, err
	}
	read := 0
	err = drainFilteredCandidatePaths(rows, scan.columns, func(path string, values *candidateValues) error {
		read++
		if !scan.filter.matches(path, tags) {
			return nil
		}
		holds, err := conditionHolds(scan.columns.condition, path, tags, values)
		if err != nil || !holds {
			return err
		}
		return visit(path, tags, values)
	})

	return read, err
}

// readTags are the tags of keys read for the resource's paths the filter
// scopes. The resource's tags read before serve when they were read for
// the same scope and hold every one of keys: a tag filter SQL selects
// reads the tags of a sort by tag too, so that the sort need not.
func (resource selectedStorage) readTags(ctx context.Context, tx *sql.Tx, keys []string, filter storage.PathFilter) (*storageTags, error) {
	scope := resource.scopePath(filter)
	if read := resource.tags; read != nil && equalString(read.scope, scope) && !slices.ContainsFunc(keys, func(key string) bool { return !slices.Contains(read.keys, key) }) {
		return read, nil
	}
	direct, err := loadFilterTags(ctx, tx, resource, keys, scope)
	if err != nil {
		return nil, err
	}

	return &storageTags{resourceType: resource.ID.Type, keys: keys, scope: scope, direct: direct}, nil
}

func loadFilterTags(ctx context.Context, tx *sql.Tx, resource selectedStorage, keys []string, scope *string) (directTagIndex, error) {
	if scope != nil && *scope != "" {
		return loadScopedFilterTags(ctx, tx, resource, keys, *scope)
	}

	result := directTagIndex{}
	for chunk := range slices.Chunk(keys, tagKeyQueryChunkSize) {
		rows, err := sqlcgen.New(tx).ListFilterTags(ctx, sqlcgen.ListFilterTagsParams{
			StoragePk: resource.StoragePK,
			Keys:      chunk,
		})
		if err != nil {
			return nil, classify(err)
		}
		for _, row := range rows {
			result.add(row.Path, row.Key, row.Value)
		}
	}

	return result, nil
}

// loadScopedFilterTags keeps ancestors outside the scope because their tags
// may win inside it. The ancestor and strict descendant sets are disjoint.
func loadScopedFilterTags(ctx context.Context, tx *sql.Tx, resource selectedStorage, keys []string, scope string) (directTagIndex, error) {
	paths := []string{}
	iterator := storage.AncestorsFor(resource.ID.Type, scope)
	for path, ok := iterator.Next(); ok; path, ok = iterator.Next() {
		paths = append(paths, path)
	}

	lower, upper := scope, scope
	if under := storage.PrefixUnder(resource.ID.Type, scope); under != nil {
		lower, upper = prefixRange(*under)
	}

	result := directTagIndex{}
	for chunk := range slices.Chunk(keys, tagKeyQueryChunkSize) {
		queries := sqlcgen.New(tx)
		// Scope depth must not grow the statement past SQLite's bind limit.
		for start := 0; start < len(paths); start += tagAncestorQueryChunkSize {
			end := min(start+tagAncestorQueryChunkSize, len(paths))
			ancestorRows, err := queries.ListFilterAncestorTags(ctx, sqlcgen.ListFilterAncestorTagsParams{
				StoragePk: resource.StoragePK,
				Ancestors: paths[start:end],
				Keys:      chunk,
			})
			if err != nil {
				return nil, classify(err)
			}
			for _, row := range ancestorRows {
				result.add(row.Path, row.Key, row.Value)
			}
		}

		rows, err := queries.ListFilterDescendantTags(ctx, sqlcgen.ListFilterDescendantTagsParams{
			StoragePk: resource.StoragePK,
			LowerPath: lower,
			UpperPath: upper,
			Keys:      chunk,
		})
		if err != nil {
			return nil, classify(err)
		}
		for _, row := range rows {
			result.add(row.Path, row.Key, row.Value)
		}
	}

	return result, nil
}

func candidatePathCursor(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter, columns candidateColumns) (*sql.Rows, error) {
	// sqlc cannot express the dynamically composed filter and sort clauses.
	var statement strings.Builder
	statement.WriteString("SELECT path")
	arguments := []any{}
	columns.write(&statement, &arguments)
	statement.WriteString(" FROM paths WHERE storage_pk = ?")
	arguments = append(arguments, resource.StoragePK)
	appendCandidateConditions(&statement, &arguments, resource, filter)
	appendPathOrder(&statement, filter.Descending)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	return rows, classify(err)
}

type candidatePathRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

// filteredPathScan pages the rows a query matches, as they are read in
// its order.
type filteredPathScan struct {
	Request   storage.PathQuery
	Selection pathSelection
}

// consider counts a row the query matches, and keeps it when it is past
// the cursor and the page has room.
func (scan *filteredPathScan) consider(resource selectedStorage, path string) {
	scan.Selection.Total++
	if needsMatched(scan.Request) {
		scan.Selection.Matched = append(scan.Selection.Matched, pathPair{StoragePK: resource.StoragePK, Path: path})
	}
	if !recordAfterCursor(resource, path, scan.Request) {
		return
	}
	if len(scan.Selection.Pairs) < scan.Request.Limit {
		scan.Selection.Pairs = append(scan.Selection.Pairs, pathPair{StoragePK: resource.StoragePK, Path: path})
		return
	}
	scan.Selection.HasMore = true
}

// drainFilteredCandidatePaths gives consider each row the cursor reads. It
// has no transaction handle by design: it must exhaust and close the path
// cursor before the caller issues another statement.
func drainFilteredCandidatePaths(rows candidatePathRows, columns candidateColumns, consider func(path string, values *candidateValues) error) (err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	// Each row is scanned into the same values, which consider reads
	// before the next row.
	var path string
	var values candidateValues
	destinations := append([]any{&path}, columns.destinations(&values)...)
	for rows.Next() {
		if err := rows.Scan(destinations...); err != nil {
			return classify(err)
		}
		if err := consider(path, &values); err != nil {
			return err
		}
	}

	return classify(rows.Err())
}

func recordAfterCursor(resource selectedStorage, path string, request storage.PathQuery) bool {
	if request.AfterStorage == nil {
		return true
	}

	comparison := resourceCursorRelation(resource, request.AfterStorage)
	if comparison == 0 {
		comparison = strings.Compare(path, request.AfterPath)
	}
	if request.Filter.Descending {
		return comparison < 0
	}

	return comparison > 0
}

// effectiveTagValue is path's value of key set on it or on its nearest
// ancestor that has one.
func effectiveTagValue(resourceType extid.Type, path string, direct directTagIndex, key string) (string, bool) {
	ancestors := storage.AncestorsFor(resourceType, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		if value, exists := direct[ancestor][key]; exists {
			return value, true
		}
	}

	return "", false
}
