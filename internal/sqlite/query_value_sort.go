// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// sortKeyColumns give the SQL expression for each value sort.
var sortKeyColumns = map[storage.PathQuerySortField]string{
	storage.PathQuerySortRegisteredAt:   "registered_at",
	storage.PathQuerySortObservedAt:     "observed_at",
	storage.PathQuerySortModifiedAt:     modifiedSortExpression,
	storage.PathQuerySortSize:           sizeSortExpression,
	storage.PathQuerySortStatsCount:     statsCountSortExpression,
	storage.PathQuerySortSizeBytes:      sizeBytesExpression,
	storage.PathQuerySortAllocatedBytes: allocatedBytesExpression,
	storage.PathQuerySortShownBytes:     shownBytesExpression,
	storage.PathQuerySortFileCount:      fileCountExpression,
	storage.PathQuerySortAttribute:      attributeSortExpression,
}

// attributeSortExpression is the row's value of the attribute whose key
// is bound to it: a number or string as itself, a boolean as the string
// true or false, so that no boolean orders among the numbers.
const attributeSortExpression = `(
    SELECT CASE json_type(sort_attribute.value_json)
        WHEN 'true' THEN 'true'
        WHEN 'false' THEN 'false'
        ELSE json_extract(sort_attribute.value_json, '$')
      END
    FROM path_attributes AS sort_attribute
    WHERE sort_attribute.storage_pk = paths.storage_pk
      AND sort_attribute.path = paths.path
      AND sort_attribute.key = ?
  )`

const modifiedSortExpression = `CASE
    WHEN kind IN ('directory', 'prefix', 'object_and_prefix') THEN subtree_last_modified_at
    WHEN kind IN ('file', 'object') THEN entry_last_modified_at
  END`

const statsCountSortExpression = `CASE
    WHEN kind IN ('directory', 'prefix', 'object_and_prefix') THEN subtree_file_count
  END`

func isValueSort(field storage.PathQuerySortField) bool {
	_, found := sortKeyColumns[field]
	return found
}

// selectPathsBySortKey orders the filtered population and seeks past
// the cursor using the same primary key and tie breakers.
func selectPathsBySortKey(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	result := pathSelection{Pairs: []pathPair{}}
	if len(resources) == 0 {
		return result, nil
	}

	ranked := append([]selectedStorage(nil), resources...)
	sort.Slice(ranked, func(left, right int) bool {
		return compareStorageID(ranked[left].ID, ranked[right].ID) < 0
	})
	// The conditions matched in Go are matched as for a page without a
	// value sort, and the population keeps those rows alone.
	var matched []string
	if matchesInGo(request) {
		selection, err := selectFilteredPaths(ctx, tx, resources, storage.PathQuery{Filter: request.Filter, Tags: request.Tags, Limit: math.MaxInt})
		if err != nil {
			return pathSelection{}, err
		}
		result.Total = selection.Total
		if result.Total == 0 {
			if request.ListAttributeKeys {
				result.Matched = []pathPair{}
			}
			return result, nil
		}
		if request.ListAttributeKeys {
			result.Matched = selection.Pairs
		}
		matched = make([]string, len(selection.Pairs))
		for index, pair := range selection.Pairs {
			matched[index] = strconv.FormatInt(pair.StoragePK, 10) + "/" + pair.Path
		}
		request.Tags = nil
		request.Filter.TagsMissing = nil
		request.Filter.Condition = nil
	}
	var population strings.Builder
	populationArguments := []any{}
	appendSortPopulation(&population, &populationArguments, ranked, request)
	if matched != nil {
		population.WriteString("\n    AND paths.storage_pk || '/' || paths.path IN (SELECT value FROM json_each(?))")
		populationArguments = append(populationArguments, jsonArgument(matched))
	} else {
		// sqlc cannot express the dynamically composed population filter.
		countStatement := "SELECT count(*)\nFROM " + population.String()
		if err := tx.QueryRowContext(ctx, countStatement, populationArguments...).Scan(&result.Total); err != nil {
			return pathSelection{}, classify(err)
		}
	}

	statement, arguments := sortPageStatement(ranked, request, population.String(), populationArguments)
	rows, err := tx.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return pathSelection{}, classify(err)
	}
	defer rows.Close()

	for rows.Next() {
		var pair pathPair
		var rawKey any
		if err := rows.Scan(&pair.StoragePK, &pair.Path, &rawKey); err != nil {
			return pathSelection{}, classify(err)
		}
		if len(result.Pairs) == request.Limit {
			result.HasMore = true
			break
		}

		key, err := scannedSortKey(request.SortField, rawKey)
		if err != nil {
			return pathSelection{}, err
		}
		result.Pairs = append(result.Pairs, pair)
		result.LastKey = key
	}
	if err := rows.Err(); err != nil {
		return pathSelection{}, classify(err)
	}

	return result, nil
}

// appendSortPopulation writes the FROM and WHERE clauses of the rows the
// value sort reads: the selected storage resources, bound as rows of one JSON
// array and joined with their paths; for each kind present, the
// conditions that depend on it; then each resource's own folders and scope,
// read from its row by fixed predicates; then the conditions shared by all.
// A resource's rank is its index in the array, which is in storage ID order.
// The statement is the same whatever the number of resources, so its
// expression depth does not grow with them.
func appendSortPopulation(statement *strings.Builder, arguments *[]any, resources []selectedStorage, request storage.PathQuery) {
	rows := make([]sortResource, len(resources))
	kinds := map[extid.Type]bool{}
	for index, resource := range resources {
		rows[index] = newSortResource(resource)
		kinds[resource.ID.Type] = true
	}

	statement.WriteString(`(
    SELECT
      key AS resource_rank,
      json_extract(value, '$.pk') AS resource_pk,
      json_extract(value, '$.kind') AS resource_kind,
      json_extract(value, '$.own') AS resource_own,
      json_extract(value, '$.scope') AS resource_scope
    FROM json_each(?)
  ) AS resource
  JOIN paths ON paths.storage_pk = resource.resource_pk
  WHERE (`)
	*arguments = append(*arguments, jsonArgument(rows))

	written := 0
	for _, kind := range []extid.Type{extid.Filesystem, extid.Bucket} {
		if !kinds[kind] {
			continue
		}
		if written > 0 {
			statement.WriteString("\n    OR ")
		}
		written++
		appendSortKindConditions(statement, arguments, kind, request)
	}
	statement.WriteString(`)
    AND NOT EXISTS (
      SELECT 1
      FROM json_each(resource.resource_own) AS own
      WHERE ` + filesystemSubtreeOf("own.value") + `
    )
    AND (
      resource.resource_scope IS NULL
      OR EXISTS (
        SELECT 1
        FROM json_each(resource.resource_scope) AS scope
        WHERE (
            json_extract(scope.value, '$.path') = ''
            OR ` + filesystemSubtreeOf("json_extract(scope.value, '$.path')") + `
          )
          AND NOT EXISTS (
            SELECT 1
            FROM json_each(scope.value, '$.excluding') AS excluded
            WHERE ` + filesystemSubtreeOf("excluded.value") + `
          )
      )
    )`)
	appendSharedConditions(statement, arguments, request.Filter)
}

// sortResource is one selected storage resource as a row of the value
// sort's JSON relation. A nil Scope reads the filter's path instead.
type sortResource struct {
	PK    int64       `json:"pk"`
	Kind  string      `json:"kind"`
	Own   []string    `json:"own"`
	Scope []sortScope `json:"scope"`
}

// sortScope is one subtree of a machine scope, less the paths it excludes.
type sortScope struct {
	Path      string   `json:"path"`
	Excluding []string `json:"excluding,omitempty"`
}

func newSortResource(resource selectedStorage) sortResource {
	row := sortResource{
		PK:   resource.StoragePK,
		Kind: string(resource.ID.Type),
		Own:  resource.Own,
	}
	if resource.Scope != nil {
		row.Scope = make([]sortScope, len(resource.Scope))
		for index, subtree := range resource.Scope {
			row.Scope[index] = sortScope{Path: subtree.Path, Excluding: subtree.Excluding}
		}
	}

	return row
}

// appendSortKindConditions writes the conditions of the resources of one
// kind: the ancestor, and the filter's path for a resource without a scope.
func appendSortKindConditions(statement *strings.Builder, arguments *[]any, kind extid.Type, request storage.PathQuery) {
	filter := request.Filter
	statement.WriteString("(resource.resource_kind = ?")
	*arguments = append(*arguments, string(kind))
	appendFilterAncestor(statement, arguments, kind, filter)
	if path := filter.Path; path != nil && *path != "" {
		statement.WriteString(" AND (resource.resource_scope IS NOT NULL OR (1")
		unscoped := selectedStorage{ID: extid.StorageID{ID: extid.ID{Type: kind}}}
		appendResourceConditions(statement, arguments, unscoped, storage.PathFilter{Path: path})
		statement.WriteString("))")
	}
	statement.WriteString(")")
}

// filesystemSubtreeOf holds the Filesystem path value and every row path
// below it, as filesystemSubtreeCondition does for a bound path.
func filesystemSubtreeOf(value string) string {
	return "(paths.path COLLATE BINARY = " + value +
		" OR (paths.path COLLATE BINARY >= " + value + " || '/'" +
		" AND paths.path COLLATE BINARY < " + value + " || '0'))"
}

func sortPageStatement(ranked []selectedStorage, request storage.PathQuery, population string, populationArguments []any) (string, []any) {
	column := sortKeyColumns[request.SortField]
	direction, operator := "ASC", ">"
	if request.Filter.Descending {
		direction, operator = "DESC", "<"
	}

	// sqlc cannot express the dynamically composed population, sort, and cursor clauses.
	var statement strings.Builder
	statement.WriteString(`SELECT
  storage_pk,
  path,
  sort_key
FROM (
  SELECT
    storage_pk,
    path,
    ` + column + ` AS sort_key,
    resource.resource_rank AS storage_rank
  FROM ` + population + `
) AS ranked`)
	arguments := populationArguments
	if request.SortField == storage.PathQuerySortAttribute {
		// The key's placeholder comes before the population's.
		arguments = append([]any{request.SortKey}, populationArguments...)
	}

	if request.AfterStorage != nil {
		cursorRank := sortCursorRank(ranked, *request.AfterStorage)
		// Ties are in storage and path order, ascending either way.
		tie := "(storage_rank > ? OR (storage_rank = ? AND path > ?))"
		tieArguments := []any{cursorRank, cursorRank, request.AfterPath}
		cursorValue, cursorNull := sortCursorValue(request.AfterKey)
		if cursorNull {
			statement.WriteString("\nWHERE sort_key IS NULL\n  AND " + tie)
			arguments = append(arguments, tieArguments...)
		} else {
			statement.WriteString("\nWHERE sort_key IS NULL\n  OR sort_key " + operator + " ?\n  OR (sort_key = ? AND " + tie + ")")
			arguments = append(arguments, cursorValue, cursorValue)
			arguments = append(arguments, tieArguments...)
		}
	}

	statement.WriteString(`
ORDER BY
  sort_key ` + direction + ` NULLS LAST,
  storage_rank ASC,
  path ASC
LIMIT ?`)
	arguments = append(arguments, request.Limit+1)

	return statement.String(), arguments
}

// sortCursorRank places a cursor storage among the ranked resources. A storage
// no longer selected sits between its neighbors, so equality never matches.
func sortCursorRank(ranked []selectedStorage, after extid.StorageID) float64 {
	before := 0
	for index, resource := range ranked {
		comparison := compareStorageID(resource.ID, after)
		if comparison == 0 {
			return float64(index)
		}
		if comparison < 0 {
			before++
		}
	}

	return float64(before) - 0.5
}

func sortCursorValue(key storage.PathQuerySortKey) (any, bool) {
	if key.Value != nil {
		return key.Value, false
	}
	if key.Number != nil {
		return *key.Number, false
	}
	if key.Time != nil {
		return formatTime(*key.Time), false
	}

	return nil, true
}

func scannedSortKey(field storage.PathQuerySortField, raw any) (storage.PathQuerySortKey, error) {
	if raw == nil {
		return storage.PathQuerySortKey{}, nil
	}

	switch field {
	case storage.PathQuerySortAttribute:
		switch value := raw.(type) {
		case int64:
			return storage.PathQuerySortKey{Value: float64(value)}, nil
		case float64:
			return storage.PathQuerySortKey{Value: value}, nil
		}
		value, valid := nullableString(raw)
		if !valid {
			return storage.PathQuerySortKey{}, errors.New("database contains invalid attribute sort value")
		}
		return storage.PathQuerySortKey{Value: value}, nil
	case storage.PathQuerySortSize, storage.PathQuerySortStatsCount, storage.PathQuerySortSizeBytes, storage.PathQuerySortAllocatedBytes, storage.PathQuerySortShownBytes, storage.PathQuerySortFileCount:
		value, valid := raw.(int64)
		if !valid {
			return storage.PathQuerySortKey{}, errors.New("database contains invalid prefix sort number")
		}
		return storage.PathQuerySortKey{Number: &value}, nil
	default:
		value, valid := nullableTime(raw)
		if !valid {
			return storage.PathQuerySortKey{}, errors.New("database contains invalid prefix sort time")
		}
		return storage.PathQuerySortKey{Time: &value}, nil
	}
}
