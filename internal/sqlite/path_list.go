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

// ListPaths reads one page of the registered paths of one storage, with
// their tags and the tags above them, in one read snapshot. It writes
// nothing. A storage the record does not hold is ErrStorageNotFound.
func (store *Store) ListPaths(ctx context.Context, list storage.PathList) (storage.PathListPage, error) {
	// ReadOnly keeps the driver's immediate-lock option from making this
	// snapshot a write transaction.
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.PathListPage{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, list.Storage)
	if err != nil {
		return storage.PathListPage{}, err
	}
	selected, err := orderedPaths(ctx, tx, storagePK, list)
	if err != nil {
		return storage.PathListPage{}, err
	}

	page, total, hasMore := list.Page(selected)
	pairs := make([]pathPair, len(page))
	for index, position := range page {
		pairs[index] = pathPair{StoragePK: storagePK, Path: position.Path}
	}
	records, err := refetchPathRecords(ctx, tx, pairs)
	if err != nil {
		return storage.PathListPage{}, err
	}
	tags, err := pageAncestorTags(ctx, tx, records)
	if err != nil {
		return storage.PathListPage{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.PathListPage{}, classify(err)
	}

	result := storage.PathListPage{Records: make([]storage.PathRecord, len(records)), Tags: tags[list.Storage.String()], Total: total, HasMore: hasMore}
	for index, record := range records {
		result.Records[index] = record.Record
	}
	if hasMore {
		result.Last = page[len(page)-1]
		result.LastRegistration = records[len(records)-1].Key
	}
	return result, nil
}

func orderedPaths(ctx context.Context, tx *sql.Tx, storagePK int64, list storage.PathList) ([]storage.PathPosition, error) {
	if list.Nearest || list.Sort == storage.PathSortTags || (!list.Descending && (list.Sort == "" || list.Sort == storage.PathSortPath)) {
		paths, err := pathsAtOrUnder(ctx, sqlcgen.New(tx), storagePK, list.Storage, list.Ancestor)
		if err != nil {
			return nil, err
		}
		// Unless asked, a build's registrations change no list (pathcond.RegistrationMethod).
		if !list.IncludeAutomatic {
			if paths, err = withoutAutomatic(ctx, sqlcgen.New(tx), storagePK, paths); err != nil {
				return nil, err
			}
		}
		paths = list.Selected(paths)
		switch list.Sort {
		case storage.PathSortTags:
			return pathsByTags(ctx, tx, storagePK, list, paths)
		case "", storage.PathSortPath:
			positions := make([]storage.PathPosition, len(paths))
			for i, path := range paths {
				positions[i].Path = path
			}
			if list.Descending {
				slices.Reverse(positions)
			}
			return positions, nil
		default:
			if len(paths) == 0 {
				return nil, nil
			}
			return pathsByScalar(ctx, tx, storagePK, list, paths)
		}
	}
	return pathsByScalar(ctx, tx, storagePK, list, nil)
}

func pathsByTags(ctx context.Context, tx *sql.Tx, storagePK int64, list storage.PathList, paths []string) ([]storage.PathPosition, error) {
	records := make([]pagePathRecord, len(paths))
	for i, path := range paths {
		records[i] = pagePathRecord{StoragePK: storagePK, Record: storage.PathRecord{StorageID: list.Storage.Owner(), Path: path}}
	}
	tags, err := pageAncestorTags(ctx, tx, records)
	if err != nil {
		return nil, err
	}

	index := storage.IndexSortTags(tags[list.Storage.String()])
	positions := make([]storage.PathPosition, len(paths))
	for i, path := range paths {
		positions[i] = storage.PathPosition{Path: path, Tags: index.Effective(list.Storage, path)}
	}
	slices.SortFunc(positions, list.ComparePositions)
	return positions, nil
}

const pathKindSort = `CASE observed_kind
    WHEN 'absent' THEN 0
    WHEN 'file' THEN 1
    WHEN 'directory' THEN 2
    WHEN 'symlink' THEN 3
    WHEN 'other' THEN 4
    WHEN 'object' THEN 5
    WHEN 'prefix' THEN 6
    WHEN 'object_and_prefix' THEN 7
  END`

var pathSortExpressions = map[storage.PathSort]string{
	storage.PathSortRegisteredAt:   "registered_at",
	storage.PathSortObservedAt:     "observed_at",
	storage.PathSortSizeBytes:      sizeBytesExpression,
	storage.PathSortFileCount:      fileCountExpression,
	storage.PathSortLastModifiedAt: modifiedSortExpression,
	storage.PathSortAllocatedBytes: allocatedBytesExpression,
	storage.PathSortShownBytes:     shownBytesExpression,
	storage.PathSortKind:           pathKindSort,
}

func pathsByScalar(ctx context.Context, tx *sql.Tx, storagePK int64, list storage.PathList, selected []string) ([]storage.PathPosition, error) {
	expression, byValue := pathSortExpressions[list.Sort]
	if !byValue {
		expression = "NULL"
	}
	direction := " ASC"
	if list.Descending {
		direction = " DESC"
	}

	// sqlc cannot express the dynamically composed scope and sort clauses.
	var statement strings.Builder
	statement.WriteString("SELECT\n  path,\n  " + expression + " AS sort_value\nFROM paths\nWHERE storage_pk = ?")
	args := []any{storagePK}
	if selected == nil {
		appendAncestorCondition(&statement, &args, list.Storage.Type, list.Ancestor)
		// Unless asked, a build's registrations change no list (pathcond.RegistrationMethod).
		if !list.IncludeAutomatic {
			statement.WriteString("\n  AND registration_method = 'manual'")
		}
	} else {
		statement.WriteString("\n  AND path IN (SELECT value FROM json_each(?))")
		args = append(args, jsonArgument(selected))
	}
	if byValue {
		statement.WriteString("\nORDER BY\n  sort_value" + direction + " NULLS LAST,\n  path COLLATE BINARY")
	} else {
		statement.WriteString("\nORDER BY path COLLATE BINARY" + direction)
	}

	rows, err := tx.QueryContext(ctx, statement.String(), args...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()

	var positions []storage.PathPosition
	for rows.Next() {
		var position storage.PathPosition
		var value sql.NullInt64
		if err := rows.Scan(&position.Path, &value); err != nil {
			return nil, classify(err)
		}
		if list.Sort.IsInstant() {
			position.Time = nullTimeOf(value)
		} else {
			position.Number = int64Pointer(value)
		}
		positions = append(positions, position)
	}
	return positions, classify(rows.Err())
}

// withoutAutomatic is paths, in their order, without the automatic
// registrations of the storage.
func withoutAutomatic(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, paths []string) ([]string, error) {
	rows, err := queries.ListAutomaticPaths(ctx, storagePK)
	if err != nil || len(rows) == 0 {
		return paths, classify(err)
	}
	automatic := make(map[string]bool, len(rows))
	for _, row := range rows {
		automatic[row.Path] = true
	}
	return slices.DeleteFunc(paths, func(path string) bool { return automatic[path] }), nil
}

// pathsAtOrUnder reads the paths of one storage at or under ancestor in
// byte order. The range read is every key that begins with the ancestor's
// bytes, compared as bytes so that no character of the path is read as a
// pattern; storage.AtOrUnder then keeps whole components in a Filesystem.
func pathsAtOrUnder(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, id extid.StorageID, ancestor string) ([]string, error) {
	var paths []string
	var err error
	if upper, bounded := keyPrefixUpper(ancestor); bounded {
		paths, err = queries.ListStoragePathsInRange(ctx, sqlcgen.ListStoragePathsInRangeParams{
			StoragePk: storagePK,
			LowerPath: ancestor,
			UpperPath: upper,
		})
	} else {
		// Only the root has no upper bound: a path is UTF-8, so it never
		// ends in the byte 0xff.
		paths, err = queries.ListStoragePaths(ctx, storagePK)
	}
	if err != nil {
		return nil, classify(err)
	}

	kept := paths[:0]
	for _, path := range paths {
		if storage.AtOrUnder(id, ancestor, path) {
			kept = append(kept, path)
		}
	}
	return kept, nil
}
