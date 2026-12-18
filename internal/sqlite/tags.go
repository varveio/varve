// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// ListUsageRegistrations reads the registered paths of a resource whose bytes
// begin with prefix, every one for an empty prefix, with their descriptions
// and direct tags, from one read-only snapshot, so a batch applied between
// the two reads cannot pair a path with the wrong tags.
func (store *Store) ListUsageRegistrations(ctx context.Context, id extid.StorageID, prefix string) ([]storage.Registration, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	return usageRegistrations(ctx, queries, storagePK, prefix)
}

// usageRegistrations reads, through queries, the registered paths of a
// storage whose bytes begin with prefix, with their descriptions and
// direct tags.
func usageRegistrations(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, prefix string) ([]storage.Registration, error) {
	paths, tags, err := usageRows(ctx, queries, storagePK, prefix)
	if err != nil {
		return nil, err
	}

	direct := map[string]map[string]string{}
	for _, tag := range tags {
		if direct[tag.Path] == nil {
			direct[tag.Path] = map[string]string{}
		}
		direct[tag.Path][tag.Key] = tag.Value
	}

	registrations := make([]storage.Registration, len(paths))
	for index, path := range paths {
		registrations[index] = storage.Registration{Path: path.Path, Tags: direct[path.Path], Automatic: storage.RegistrationMethod(path.RegistrationMethod).Automatic()}
		if text, ok := path.Description.(string); ok {
			registrations[index].Description = text
		}
	}

	return registrations, nil
}

// usageRows reads the paths of a storage whose bytes begin with prefix, with
// their descriptions, and their direct tags, in byte order of path.
func usageRows(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, prefix string) ([]sqlcgen.ListUsagePathsRow, []sqlcgen.ListUsageTagsRow, error) {
	upper, bounded := keyPrefixUpper(prefix)
	if !bounded {
		// Only the root has no upper bound: a path is UTF-8, so it never
		// ends in the byte 0xff.
		paths, err := queries.ListUsagePaths(ctx, storagePK)
		if err != nil {
			return nil, nil, err
		}
		tags, err := queries.ListUsageTags(ctx, storagePK)
		return paths, tags, err
	}

	ranged, err := queries.ListUsagePathsInRange(ctx, sqlcgen.ListUsagePathsInRangeParams{StoragePk: storagePK, LowerPath: prefix, UpperPath: upper})
	if err != nil {
		return nil, nil, err
	}
	rangedTags, err := queries.ListUsageTagsInRange(ctx, sqlcgen.ListUsageTagsInRangeParams{StoragePk: storagePK, LowerPath: prefix, UpperPath: upper})
	if err != nil {
		return nil, nil, err
	}

	paths := make([]sqlcgen.ListUsagePathsRow, len(ranged))
	for index, row := range ranged {
		paths[index] = sqlcgen.ListUsagePathsRow(row)
	}
	tags := make([]sqlcgen.ListUsageTagsRow, len(rangedTags))
	for index, row := range rangedTags {
		tags[index] = sqlcgen.ListUsageTagsRow(row)
	}

	return paths, tags, nil
}

func listTagsForPaths(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, paths []string) ([]sqlcgen.ListTagsForPathsRow, error) {
	paths = slices.Clone(paths)
	slices.Sort(paths)
	paths = slices.Compact(paths)

	rows := make([]sqlcgen.ListTagsForPathsRow, 0)
	for start := 0; start < len(paths); start += pathReadBatchSize {
		end := min(start+pathReadBatchSize, len(paths))
		batch, err := queries.ListTagsForPaths(ctx, sqlcgen.ListTagsForPathsParams{StoragePk: storagePK, Paths: paths[start:end]})
		if err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}

	return rows, nil
}

// ListTagsForPaths returns direct tags attached to exactly the requested paths.
func (store *Store) ListTagsForPaths(ctx context.Context, id extid.StorageOrMachineID, paths []string) ([]storage.TagRecord, error) {
	if id.Type == extid.Machine {
		state, err := machineRoot(ctx, sqlcgen.New(store.db), id)
		if err != nil || !slices.Contains(paths, "") {
			return nil, err
		}
		return state.Tags, nil
	}
	queries := sqlcgen.New(store.db)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return nil, err
	}

	rows, err := listTagsForPaths(ctx, queries, storagePK, paths)
	if err != nil {
		return nil, classify(err)
	}
	result := make([]storage.TagRecord, 0, len(rows))
	for _, row := range rows {
		result = append(result, storage.TagRecord{Path: row.Path, Key: row.Key, Value: row.Value})
	}
	return result, nil
}

// ListStorageTagKeys returns direct tag keys observed on registered paths.
func (store *Store) ListStorageTagKeys(ctx context.Context) ([]storage.TagKeyRecord, error) {
	rows, err := sqlcgen.New(store.db).ListStorageTagKeys(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := make([]storage.TagKeyRecord, len(rows))
	for index, row := range rows {
		result[index] = storage.TagKeyRecord{Key: row.Key, RegisteredCount: row.RegisteredCount}
	}

	return result, nil
}

// PatchTags atomically registers a path and adds or replaces direct tags.
func (store *Store) PatchTags(ctx context.Context, id extid.StorageOrMachineID, path string, tags map[string]string, now time.Time) (storage.RegistrationWriteResult, error) {
	if err := refuseMachinePath(id, path); err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	if id.Type == extid.Machine {
		patch := make(map[string]*string, len(tags))
		for key, value := range tags {
			patch[key] = &value
		}
		changed, err := store.patchMachineTags(ctx, id, patch, now)
		return storage.RegistrationWriteResult{MetadataChanged: changed}, err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	stamp := formatTime(now)
	created, err := ensureRegisteredPath(ctx, queries, storagePK, path, now, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	changed, err := upsertTags(ctx, queries, storagePK, path, tags)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	if changed {
		if err := queries.TouchRegisteredPath(ctx, sqlcgen.TouchRegisteredPathParams{UpdatedAt: stamp, StoragePk: storagePK, Path: path}); err != nil {
			return storage.RegistrationWriteResult{}, classify(err)
		}
	}

	if err := tx.Commit(); err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}

	return storage.RegistrationWriteResult{Created: created, MetadataChanged: changed}, nil
}

// DeleteTag atomically removes a direct tag without changing registration.
func (store *Store) DeleteTag(ctx context.Context, id extid.StorageOrMachineID, path, key string, now time.Time) (bool, error) {
	if id.Type == extid.Machine {
		if path != "" {
			return false, nil
		}
		return store.patchMachineTags(ctx, id, map[string]*string{key: nil}, now)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return false, err
	}
	result, err := queries.DeleteDirectTag(ctx, sqlcgen.DeleteDirectTagParams{StoragePk: storagePK, Path: path, Key: key})
	if err != nil {
		return false, classify(err)
	}
	changed, err := rowsChanged(result)
	if err != nil {
		return false, err
	}
	if changed {
		if err := queries.TouchRegisteredPath(ctx, sqlcgen.TouchRegisteredPathParams{UpdatedAt: formatTime(now), StoragePk: storagePK, Path: path}); err != nil {
			return false, classify(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}

	return changed, nil
}

func upsertTags(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, tags map[string]string) (bool, error) {
	changed := false
	for key, value := range tags {
		result, err := queries.UpsertTag(ctx, sqlcgen.UpsertTagParams{StoragePk: storagePK, Path: path, Key: key, Value: value})
		if err != nil {
			return false, classify(err)
		}
		rowChanged, err := rowsChanged(result)
		if err != nil {
			return false, err
		}
		changed = changed || rowChanged
	}
	return changed, nil
}

// ListTagKeyPage reads one page of the tag keys set on registered paths,
// with its total, from one read-only snapshot.
func (store *Store) ListTagKeyPage(ctx context.Context, query storage.TagListQuery) (storage.TagKeyPage, error) {
	page := storage.TagKeyPage{Items: []storage.TagKeyCount{}}
	err := store.readTags(ctx, query, func(tx *sql.Tx, own string, ownArguments []any) error {
		// sqlc cannot express the dynamically composed exclusion of Varve's own paths.
		total := "SELECT count(DISTINCT key) FROM path_tags WHERE 1" + own
		if err := tx.QueryRowContext(ctx, total, ownArguments...).Scan(&page.Total); err != nil {
			return classify(err)
		}

		// sqlc cannot express the dynamically composed own-path exclusion and seek past the cursor.
		statement := `SELECT
  key,
  count(*),
  count(DISTINCT value)
FROM path_tags
WHERE 1` + own
		arguments := append([]any(nil), ownArguments...)
		if query.After != nil {
			statement += " AND key > ?"
			arguments = append(arguments, *query.After)
		}
		statement += "\nGROUP BY key\nORDER BY key\nLIMIT ?"
		arguments = append(arguments, query.Limit+1)

		return scanTagPage(ctx, tx, statement, arguments, func(rows *sql.Rows) error {
			var item storage.TagKeyCount
			if err := rows.Scan(&item.Key, &item.PathCount, &item.ValueCount); err != nil {
				return err
			}
			if len(page.Items) == query.Limit {
				page.HasMore = true
				return nil
			}
			page.Items = append(page.Items, item)
			return nil
		})
	})

	return page, err
}

// ListTagValuePage reads one page of the values key is set to on
// registered paths, with its total, from one read-only snapshot.
func (store *Store) ListTagValuePage(ctx context.Context, key string, query storage.TagListQuery) (storage.TagValuePage, error) {
	page := storage.TagValuePage{Items: []storage.TagValueCount{}}
	err := store.readTags(ctx, query, func(tx *sql.Tx, own string, ownArguments []any) error {
		arguments := append([]any{key}, ownArguments...)
		// sqlc cannot express the dynamically composed exclusion of Varve's own paths.
		total := "SELECT count(DISTINCT value) FROM path_tags WHERE key = ?" + own
		if err := tx.QueryRowContext(ctx, total, arguments...).Scan(&page.Total); err != nil {
			return classify(err)
		}

		// sqlc cannot express the dynamically composed own-path exclusion and seek past the cursor.
		statement := `SELECT
  value,
  count(*)
FROM path_tags
WHERE key = ?` + own
		if query.After != nil {
			statement += " AND value > ?"
			arguments = append(arguments, *query.After)
		}
		statement += "\nGROUP BY value\nORDER BY value\nLIMIT ?"
		arguments = append(arguments, query.Limit+1)

		return scanTagPage(ctx, tx, statement, arguments, func(rows *sql.Rows) error {
			var item storage.TagValueCount
			if err := rows.Scan(&item.Value, &item.PathCount); err != nil {
				return err
			}
			if len(page.Items) == query.Limit {
				page.HasMore = true
				return nil
			}
			page.Items = append(page.Items, item)
			return nil
		})
	})

	return page, err
}

// readTags runs read in one read-only snapshot with the condition, and its
// arguments, that leaves out the tags of Varve's own paths when the query
// asks for that, and no condition otherwise.
func (store *Store) readTags(ctx context.Context, query storage.TagListQuery, read func(tx *sql.Tx, own string, ownArguments []any) error) error {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	var own strings.Builder
	ownArguments := []any{}
	if query.LeaveOutOwn {
		folders, err := ownFolders(ctx, sqlcgen.New(tx))
		if err != nil {
			return err
		}
		for storagePK, homes := range folders {
			for _, home := range homes {
				appendOwnTagCondition(&own, &ownArguments, storagePK, home)
			}
		}
	}
	if err := read(tx, own.String(), ownArguments); err != nil {
		return err
	}

	return classify(tx.Commit())
}

// appendOwnTagCondition leaves out the tags of the rows of storagePK at or
// under home, and all of its tags for a home at its root.
func appendOwnTagCondition(statement *strings.Builder, arguments *[]any, storagePK int64, home string) {
	if home == "" {
		statement.WriteString(" AND storage_pk <> ?")
		*arguments = append(*arguments, storagePK)
		return
	}

	statement.WriteString(" AND NOT (storage_pk = ? AND " + filesystemSubtreeCondition + ")")
	*arguments = append(*arguments, storagePK, home, home, home)
}

func scanTagPage(ctx context.Context, tx *sql.Tx, statement string, arguments []any, scan func(*sql.Rows) error) (err error) {
	rows, err := tx.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return classify(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	for rows.Next() {
		if err := scan(rows); err != nil {
			return classify(err)
		}
	}

	return classify(rows.Err())
}
