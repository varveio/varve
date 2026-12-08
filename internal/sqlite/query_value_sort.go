// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"cmp"
	"container/heap"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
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

// selectPathsBySortKey orders the filtered rows by the sort key and seeks
// past the cursor using the same key and tie breakers. Each storage reads
// its rows with one statement, and a page and one more past the cursor
// are kept of them all, ordered by key, storage and path.
func selectPathsBySortKey(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	result := pathSelection{Pairs: []pathPair{}}
	order := newSortOrder(request)
	var page []sortedPath
	var err error
	if matchesInGo(request) {
		page, result.Matched, result.Total, err = selectMatchedPathsBySortKey(ctx, tx, resources, request, order)
	} else {
		page, result.Total, err = selectCandidatePathsBySortKey(ctx, tx, resources, request, order)
	}
	if err != nil {
		return pathSelection{}, err
	}

	if len(page) > request.Limit {
		page = page[:request.Limit]
		result.HasMore = true
	}
	for _, path := range page {
		result.Pairs = append(result.Pairs, path.Pair)
	}
	if len(page) > 0 {
		key, err := scannedSortKey(request.SortField, page[len(page)-1].Key)
		if err != nil {
			return pathSelection{}, err
		}
		result.LastKey = key
	}

	return result, nil
}

// selectCandidatePathsBySortKey sorts rows SQL matches alone: each storage
// is counted, and seeks past the cursor in SQL for its first page and one
// more.
func selectCandidatePathsBySortKey(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, order sortOrder) ([]sortedPath, int64, error) {
	page := sortedPage{Order: order, Limit: request.Limit + 1}
	var total int64
	for _, resource := range resources {
		count, err := countCandidatePaths(ctx, tx, resource, request.Filter)
		if err != nil {
			return nil, 0, err
		}
		total += count

		sorted, err := sortedCandidatePaths(ctx, tx, resource, request, order)
		if err != nil {
			return nil, 0, err
		}
		for _, path := range sorted {
			page.add(path)
		}
	}

	return page.sorted(), total, nil
}

// selectMatchedPathsBySortKey sorts rows some of whose conditions are
// matched in Go: each storage's candidates are read once, in path order,
// with their sort keys, and matched as they arrive; every match is
// counted, and of those past the cursor the first page and one more are
// kept. An attribute's keys are read once a storage's candidates are
// drained, for its matches: a lookup in the candidates' statement would
// cost one for every candidate. Every match is kept too, not nil, when the
// request lists attribute keys.
func selectMatchedPathsBySortKey(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, order sortOrder) ([]sortedPath, []pathPair, int64, error) {
	scan := newMatchScan(request)
	if order.Field != storage.PathQuerySortAttribute {
		scan.columns.order = &order
	}
	page := sortedPage{Order: order, Limit: request.Limit + 1, Cursor: order.cursor(request)}

	var matched []pathPair
	if request.ListAttributeKeys {
		matched = []pathPair{}
	}
	var total int64
	for _, resource := range resources {
		var unkeyed []string
		candidateCount, err := scan.drain(ctx, tx, resource, func(path string, _ *storageTags, values *candidateValues) error {
			total++
			if request.ListAttributeKeys {
				matched = append(matched, pathPair{StoragePK: resource.StoragePK, Path: path})
			}
			if scan.columns.order == nil {
				unkeyed = append(unkeyed, path)
				return nil
			}
			page.add(sortedPath{Storage: resource.ID, Pair: pathPair{StoragePK: resource.StoragePK, Path: path}, Key: textSortKey(values.sortKey)})
			return nil
		})
		if err != nil {
			return nil, nil, 0, err
		}

		if len(unkeyed) == 0 {
			continue
		}
		keys, err := attributeSortKeys(ctx, tx, resource, order.Attribute, unkeyed, candidateCount)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, path := range unkeyed {
			page.add(sortedPath{Storage: resource.ID, Pair: pathPair{StoragePK: resource.StoragePK, Path: path}, Key: keys[path]})
		}
	}

	return page.sorted(), matched, total, nil
}

// attributeSortKeys are the sort keys of the attribute key of one
// storage's paths that carry it, by path, as attributeSortExpression gives
// them. A lookup by path costs some times a row of a scan of the storage's
// attributes, so the keys of paths that are a quarter of the candidates
// or more are read by a scan.
func attributeSortKeys(ctx context.Context, tx *sql.Tx, resource selectedStorage, key string, paths []string, candidateCount int) (map[string]any, error) {
	queries := sqlcgen.New(tx)
	var rows []sqlcgen.ListAttributeSortKeysRow
	var err error
	if 4*len(paths) >= candidateCount {
		rows, err = queries.ListAttributeSortKeys(ctx, sqlcgen.ListAttributeSortKeysParams{StoragePk: resource.StoragePK, Key: key})
	} else {
		var ofPaths []sqlcgen.ListAttributeSortKeysOfPathsRow
		ofPaths, err = queries.ListAttributeSortKeysOfPaths(ctx, sqlcgen.ListAttributeSortKeysOfPathsParams{StoragePk: resource.StoragePK, Key: key, Paths: jsonArgument(paths)})
		for _, row := range ofPaths {
			rows = append(rows, sqlcgen.ListAttributeSortKeysRow(row))
		}
	}
	if err != nil {
		return nil, classify(err)
	}
	keys := make(map[string]any, len(rows))
	for _, row := range rows {
		keys[row.Path] = textSortKey(row.SortKey)
	}

	return keys, nil
}

// sortedPage keeps the first Limit rows past Cursor of a value sort given
// in any order, as a heap whose root is the last of them.
type sortedPage struct {
	Order  sortOrder
	Limit  int
	Cursor *sortedPath
	Rows   []sortedPath
}

func (page *sortedPage) Len() int { return len(page.Rows) }

func (page *sortedPage) Less(left, right int) bool {
	return page.Order.compare(page.Rows[left], page.Rows[right]) > 0
}

func (page *sortedPage) Swap(left, right int) {
	page.Rows[left], page.Rows[right] = page.Rows[right], page.Rows[left]
}

func (page *sortedPage) Push(path any) { page.Rows = append(page.Rows, path.(sortedPath)) }

func (page *sortedPage) Pop() any {
	last := page.Rows[len(page.Rows)-1]
	page.Rows = page.Rows[:len(page.Rows)-1]
	return last
}

func (page *sortedPage) add(path sortedPath) {
	switch {
	case page.Cursor != nil && page.Order.compare(path, *page.Cursor) <= 0:
	case len(page.Rows) < page.Limit:
		heap.Push(page, path)
	case page.Order.compare(path, page.Rows[0]) < 0:
		page.Rows[0] = path
		heap.Fix(page, 0)
	}
}

// sorted is the rows kept, in order.
func (page *sortedPage) sorted() []sortedPath {
	slices.SortFunc(page.Rows, page.Order.compare)
	return page.Rows
}

// sortedPath is one row of a value sort, with its sort key as SQLite gave
// it.
type sortedPath struct {
	Storage extid.StorageID
	Pair    pathPair
	Key     any
}

// sortOrder is a value sort: the key it orders by, Field's and for an
// attribute Attribute's, and its order: by key, nulls last in either
// direction, then by storage ID and path, ascending either way.
type sortOrder struct {
	Field        storage.PathQuerySortField
	Attribute    string
	Descending   bool
	KeyOperator  string
	KeyDirection string
}

func newSortOrder(request storage.PathQuery) sortOrder {
	order := sortOrder{Field: request.SortField, Attribute: request.SortKey, KeyOperator: ">", KeyDirection: "ASC"}
	if request.Filter.Descending {
		order.Descending = true
		order.KeyOperator, order.KeyDirection = "<", "DESC"
	}

	return order
}

// appendKey writes the sort key's expression, named sort_key.
func (order sortOrder) appendKey(statement *strings.Builder, arguments *[]any) {
	statement.WriteString(sortKeyColumns[order.Field] + " AS sort_key")
	if order.Field == storage.PathQuerySortAttribute {
		*arguments = append(*arguments, order.Attribute)
	}
}

// cursor is the place the request's cursor names, as a row of the sort,
// nil without one.
func (order sortOrder) cursor(request storage.PathQuery) *sortedPath {
	if request.AfterStorage == nil {
		return nil
	}
	value, _ := sortCursorValue(request.AfterKey)

	return &sortedPath{Storage: *request.AfterStorage, Pair: pathPair{Path: request.AfterPath}, Key: value}
}

// compare orders two rows of a value sort.
func (order sortOrder) compare(left, right sortedPath) int {
	switch {
	case left.Key == nil && right.Key != nil:
		return 1
	case left.Key != nil && right.Key == nil:
		return -1
	case left.Key != nil:
		comparison := compareSortKeys(left.Key, right.Key)
		if order.Descending {
			comparison = -comparison
		}
		if comparison != 0 {
			return comparison
		}
	}

	if comparison := compareStorageID(left.Storage, right.Storage); comparison != 0 {
		return comparison
	}
	return strings.Compare(left.Pair.Path, right.Pair.Path)
}

// compareSortKeys orders two sort keys that are not null as SQLite orders
// values: numbers by value, integers and reals compared exactly, before
// text, compared by bytes.
func compareSortKeys(left, right any) int {
	leftText, leftIsText := left.(string)
	rightText, rightIsText := right.(string)
	switch {
	case leftIsText && rightIsText:
		return strings.Compare(leftText, rightText)
	case leftIsText:
		return 1
	case rightIsText:
		return -1
	}

	leftInteger, leftIsInteger := left.(int64)
	rightInteger, rightIsInteger := right.(int64)
	leftReal, _ := left.(float64)
	rightReal, _ := right.(float64)
	switch {
	case leftIsInteger && rightIsInteger:
		return cmp.Compare(leftInteger, rightInteger)
	case leftIsInteger:
		return -compareRealInteger(rightReal, leftInteger)
	case rightIsInteger:
		return compareRealInteger(leftReal, rightInteger)
	}
	return cmp.Compare(leftReal, rightReal)
}

// compareRealInteger compares a real and an integer exactly, where
// converting the integer to a real could round it.
func compareRealInteger(real float64, integer int64) int {
	switch {
	case real < math.MinInt64:
		return -1
	case real >= -math.MinInt64:
		return 1
	}
	if comparison := cmp.Compare(int64(real), integer); comparison != 0 {
		return comparison
	}

	return cmp.Compare(real, math.Trunc(real))
}

// sortedCandidatePaths reads one storage's rows in sort order past the
// request's cursor, at most a page and one more.
func sortedCandidatePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, request storage.PathQuery, order sortOrder) (_ []sortedPath, err error) {
	// sqlc cannot express the dynamically composed filter, sort, and cursor clauses.
	var statement strings.Builder
	statement.WriteString(`SELECT
  path,
  sort_key
FROM (
  SELECT
    path,
    `)
	arguments := []any{}
	order.appendKey(&statement, &arguments)
	statement.WriteString(`
  FROM paths
  WHERE storage_pk = ?`)
	arguments = append(arguments, resource.StoragePK)
	appendCandidateConditions(&statement, &arguments, resource, request.Filter)
	statement.WriteString("\n) AS sorted")
	if !appendSortCursor(&statement, &arguments, resource, request, order) {
		return nil, nil
	}
	statement.WriteString(`
ORDER BY
  sort_key ` + order.KeyDirection + ` NULLS LAST,
  path ASC
LIMIT ?`)
	arguments = append(arguments, request.Limit+1)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	result := []sortedPath{}
	for rows.Next() {
		path := sortedPath{Storage: resource.ID, Pair: pathPair{StoragePK: resource.StoragePK}}
		if err := rows.Scan(&path.Pair.Path, &path.Key); err != nil {
			return nil, classify(err)
		}
		path.Key = textSortKey(path.Key)
		result = append(result, path)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return result, nil
}

// textSortKey is a scanned sort key with text read as a string.
func textSortKey(key any) any {
	if text, isBlob := key.([]byte); isBlob {
		return string(text)
	}
	return key
}

// appendSortCursor keeps one storage's rows past the request's cursor:
// those of a greater key, or of a null key after a value; of the cursor's
// key, those of a storage after the cursor's, or of the cursor's own
// storage with a later path. It reports false when none of the
// storage's rows can be past it.
func appendSortCursor(statement *strings.Builder, arguments *[]any, resource selectedStorage, request storage.PathQuery, order sortOrder) bool {
	if request.AfterStorage == nil {
		return true
	}

	relation := compareStorageID(resource.ID, *request.AfterStorage)
	value, null := sortCursorValue(request.AfterKey)
	switch {
	case null && relation < 0:
		return false
	case null && relation == 0:
		statement.WriteString("\nWHERE sort_key IS NULL\n  AND path > ?")
		*arguments = append(*arguments, request.AfterPath)
	case null:
		statement.WriteString("\nWHERE sort_key IS NULL")
	case relation < 0:
		statement.WriteString("\nWHERE sort_key IS NULL\n  OR sort_key " + order.KeyOperator + " ?")
		*arguments = append(*arguments, value)
	case relation == 0:
		statement.WriteString("\nWHERE sort_key IS NULL\n  OR sort_key " + order.KeyOperator + " ?\n  OR (sort_key = ? AND path > ?)")
		*arguments = append(*arguments, value, value, request.AfterPath)
	default:
		statement.WriteString("\nWHERE sort_key IS NULL\n  OR sort_key " + order.KeyOperator + "= ?")
		*arguments = append(*arguments, value)
	}

	return true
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
