// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

const (
	tagAncestorQueryChunkSize = 200
	tagKeyQueryChunkSize      = 500
)

// nearestTagAncestry admits `nearest` tag rows on paths.path or an ancestor:
// component-wise for a Filesystem, literal delimiter spelling for a Bucket.
func nearestTagAncestry(resourceType extid.Type) string {
	if resourceType == extid.Bucket {
		return `nearest.path = paths.path
        OR nearest.path = ''
        OR (
          substr(nearest.path, -1) = '/'
          AND substr(paths.path, 1, length(nearest.path)) = nearest.path
        )`
	}

	return `nearest.path = paths.path
        OR nearest.path = ''
        OR (
          paths.path >= nearest.path || '/'
          AND paths.path < nearest.path || '0'
        )`
}

// appendEffectiveTagCondition matches, for every key of tags, the nearest
// ancestor-or-self value of the key against its values, as
// effectiveTagFilter.matches does in Go.
func appendEffectiveTagCondition(statement *strings.Builder, arguments *[]any, resourceType extid.Type, tags map[string][]string) {
	statement.WriteString(`
    AND NOT EXISTS (
      SELECT 1
      FROM json_each(?) AS wanted
      WHERE coalesce((
        SELECT nearest.value
        FROM path_tags AS nearest
        WHERE nearest.storage_pk = paths.storage_pk
          AND nearest.key = wanted.key
          AND (
          ` + nearestTagAncestry(resourceType) + `
          )
        ORDER BY length(nearest.path) DESC
        LIMIT 1
      ) IN (SELECT value FROM json_each(wanted.value)), 0) = 0
    )`)
	*arguments = append(*arguments, jsonArgument(tags))
}

type effectiveTagKey struct {
	Key      string
	Accepted map[string]struct{}
}

type effectiveTagFilter []effectiveTagKey

func newEffectiveTagFilter(requested map[string][]string) effectiveTagFilter {
	keys := make([]string, 0, len(requested))
	for key := range requested {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	result := make(effectiveTagFilter, 0, len(keys))
	for _, key := range keys {
		accepted := make(map[string]struct{}, len(requested[key]))
		for _, value := range requested[key] {
			accepted[value] = struct{}{}
		}
		result = append(result, effectiveTagKey{Key: key, Accepted: accepted})
	}

	return result
}

type directTagIndex map[string]map[string]string

func (index directTagIndex) add(path, key, value string) {
	byKey := index[path]
	if byKey == nil {
		byKey = map[string]string{}
		index[path] = byKey
	}
	byKey[key] = value
}

func (filter effectiveTagFilter) matches(resourceType extid.Type, path string, direct directTagIndex) bool {
	for _, requested := range filter {
		resolved := false
		ancestors := storage.AncestorsFor(resourceType, path)
		for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
			value, exists := direct[ancestor][requested.Key]
			if !exists {
				continue
			}
			if _, accepted := requested.Accepted[value]; !accepted {
				return false
			}
			resolved = true
			break
		}
		if !resolved {
			return false
		}
	}

	return true
}

func selectFilteredPaths(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	filter := newEffectiveTagFilter(request.Tags)
	scan := filteredPathScan{Request: request, Filter: filter}
	for _, resource := range resources {
		direct, err := loadFilterTags(ctx, tx, resource, filter, resource.scopePath(request.Filter))
		if err != nil {
			return pathSelection{}, err
		}

		rows, err := candidatePathCursor(ctx, tx, resource, request.Filter)
		if err != nil {
			return pathSelection{}, err
		}
		if err := drainFilteredCandidatePaths(rows, &scan, resource, direct); err != nil {
			return pathSelection{}, err
		}
	}

	return scan.Selection, nil
}

func loadFilterTags(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter effectiveTagFilter, scope *string) (directTagIndex, error) {
	if scope != nil && *scope != "" {
		return loadScopedFilterTags(ctx, tx, resource, filter, *scope)
	}

	result := directTagIndex{}
	for _, chunk := range tagKeyChunks(filter) {
		keys := make([]string, len(chunk))
		for index, key := range chunk {
			keys[index] = key.Key
		}

		rows, err := sqlcgen.New(tx).ListFilterTags(ctx, sqlcgen.ListFilterTagsParams{
			StoragePk: resource.StoragePK,
			Keys:      keys,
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
func loadScopedFilterTags(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter effectiveTagFilter, scope string) (directTagIndex, error) {
	paths := []string{}
	iterator := storage.AncestorsFor(resource.ID.Type, scope)
	for path, ok := iterator.Next(); ok; path, ok = iterator.Next() {
		paths = append(paths, path)
	}

	lower, upper := scope, scope
	if resource.ID.Type == extid.Filesystem {
		lower, upper = scope+"/", scope+"0"
	} else if strings.HasSuffix(scope, "/") {
		upper = scope[:len(scope)-1] + "0"
	}

	result := directTagIndex{}
	for _, chunk := range tagKeyChunks(filter) {
		keys := make([]string, len(chunk))
		for index, key := range chunk {
			keys[index] = key.Key
		}

		queries := sqlcgen.New(tx)
		// Scope depth must not grow the statement past SQLite's bind limit.
		for start := 0; start < len(paths); start += tagAncestorQueryChunkSize {
			end := min(start+tagAncestorQueryChunkSize, len(paths))
			ancestorRows, err := queries.ListFilterAncestorTags(ctx, sqlcgen.ListFilterAncestorTagsParams{
				StoragePk: resource.StoragePK,
				Ancestors: paths[start:end],
				Keys:      keys,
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
			Keys:      keys,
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

func tagKeyChunks(filter effectiveTagFilter) []effectiveTagFilter {
	chunks := make([]effectiveTagFilter, 0, (len(filter)+tagKeyQueryChunkSize-1)/tagKeyQueryChunkSize)
	for start := 0; start < len(filter); start += tagKeyQueryChunkSize {
		end := start + tagKeyQueryChunkSize
		if end > len(filter) {
			end = len(filter)
		}
		chunks = append(chunks, filter[start:end])
	}

	return chunks
}

func candidatePathCursor(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter) (*sql.Rows, error) {
	// sqlc cannot express the dynamically composed filter and sort clauses.
	var statement strings.Builder
	statement.WriteString("SELECT path FROM paths WHERE storage_pk = ?")
	arguments := []any{resource.StoragePK}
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

type filteredPathScan struct {
	Request   storage.PathQuery
	Filter    effectiveTagFilter
	Selection pathSelection
}

func (scan *filteredPathScan) consider(resource selectedStorage, path string, direct directTagIndex) {
	if !scan.Filter.matches(resource.ID.Type, path, direct) {
		return
	}

	scan.Selection.Total++
	if !recordAfterCursor(resource, path, scan.Request) {
		return
	}
	if len(scan.Selection.Pairs) < scan.Request.Limit {
		scan.Selection.Pairs = append(scan.Selection.Pairs, pathPair{StoragePK: resource.StoragePK, Path: path})
		return
	}

	scan.Selection.HasMore = true
}

// drainFilteredCandidatePaths has no transaction handle by design: it must
// exhaust and close the path cursor before the caller issues another statement.
func drainFilteredCandidatePaths(rows candidatePathRows, scan *filteredPathScan, resource selectedStorage, direct directTagIndex) (err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return classify(err)
		}
		scan.consider(resource, path, direct)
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

func effectiveTagValue(resourceType extid.Type, path string, direct directTagIndex, key string) (string, bool) {
	ancestors := storage.AncestorsFor(resourceType, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		if value, exists := direct[ancestor][key]; exists {
			return value, true
		}
	}

	return "", false
}
