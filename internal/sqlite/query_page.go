// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

const tagPairQueryChunkSize = 300

type pagePathRecord struct {
	StoragePK   int64
	StorageSlug *string
	Record      storage.PathRecord
	// Key is the registration's key; zero for a record built from a path
	// alone.
	Key storage.RegistrationKey
}

func refetchPathRecords(ctx context.Context, tx *sql.Tx, pairs []pathPair) ([]pagePathRecord, error) {
	if len(pairs) == 0 {
		return []pagePathRecord{}, nil
	}

	loaded := make(map[pathPair]pagePathRecord, len(pairs))
	records, err := pathRecordsForPairs(ctx, tx, pairs)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		attributes, attributesErr := listAttributes(ctx, sqlcgen.New(tx), record.StoragePK, record.Record.Path)
		if attributesErr != nil {
			return nil, attributesErr
		}
		record.Record.Attributes = attributes
		loaded[pathPair{StoragePK: record.StoragePK, Path: record.Record.Path}] = record
	}

	result := make([]pagePathRecord, 0, len(pairs))
	for _, pair := range pairs {
		record, exists := loaded[pair]
		if !exists {
			return nil, errors.New("database omitted selected prefix")
		}
		result = append(result, record)
	}

	return result, nil
}

func pathRecordsForPairs(ctx context.Context, tx *sql.Tx, pairs []pathPair) ([]pagePathRecord, error) {
	// sqlc cannot express the dynamically composed requested-path tuple list.
	var statement strings.Builder
	statement.WriteString(`WITH requested(storage_pk, path) AS (VALUES `)
	arguments := make([]any, 0, len(pairs)*2)
	for index, pair := range pairs {
		if index > 0 {
			statement.WriteString(", ")
		}
		statement.WriteString("(?, ?)")
		arguments = append(arguments, pair.StoragePK, pair.Path)
	}
	statement.WriteString(`)
SELECT
  p.registration_pk,
  p.storage_pk,
  s.resource_kind,
  s.storage_id,
  s.slug,
  p.path,
  p.description,
  p.registered_at,
  p.kind,
  p.coverage,
  p.entry_size_bytes,
  p.entry_allocated_bytes,
  p.entry_last_modified_at,
  p.subtree_file_count,
  p.subtree_size_bytes,
  p.subtree_allocated_bytes,
  p.subtree_last_modified_at,
  p.subtree_unsized_files,
  p.subtree_unmeasured_entries,
  p.observed_from,
  p.observed_at,
  p.observation_from_report,
  p.permission_denied_count,
  p.nested_mount_count,
  p.symlink_count,
  p.over_budget_count,
  p.io_error_count,
  p.unread_entries_only,
  p.observation_source,
  p.updated_at,
  p.observation_inventory_id,
  CASE
    WHEN p.observation_run IS NOT NULL
      AND s.inventory_id IS NOT NULL
      AND p.observation_inventory_id = s.inventory_id
      AND p.observation_run = coalesce(h.observation_lineage_sha256, h.manifest_sha256)
      THEN h.manifest_sha256
    ELSE p.observation_run
  END AS observation_run,
  p.version_inventory_id,
  CASE
    WHEN p.version_manifest_sha256 IS NOT NULL
      AND s.inventory_id IS NOT NULL
      AND p.version_inventory_id = s.inventory_id
      AND p.version_manifest_sha256 = coalesce(h.observation_lineage_sha256, h.manifest_sha256)
      THEN h.manifest_sha256
    ELSE p.version_manifest_sha256
  END AS version_manifest_sha256,
  p.registration_method
FROM requested AS r
JOIN paths AS p ON p.storage_pk = r.storage_pk
  AND p.path = r.path
JOIN storage_resources AS s ON s.storage_pk = p.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = p.storage_pk`)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}

	return scanPathPageRecords(rows)
}

func scanPathPageRecords(rows *sql.Rows) (_ []pagePathRecord, err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	result := []pagePathRecord{}
	for rows.Next() {
		var key, storagePK int64
		var kind string
		var payload []byte
		var slug *string
		var path string
		var row sqlcgen.GetRegisteredPathRow
		if err := rows.Scan(
			&key,
			&storagePK,
			&kind,
			&payload,
			&slug,
			&path,
			&row.Description,
			&row.RegisteredAt,
			&row.Kind,
			&row.Coverage,
			&row.EntrySizeBytes,
			&row.EntryAllocatedBytes,
			&row.EntryLastModifiedAt,
			&row.SubtreeFileCount,
			&row.SubtreeSizeBytes,
			&row.SubtreeAllocatedBytes,
			&row.SubtreeLastModifiedAt,
			&row.SubtreeUnsizedFiles,
			&row.SubtreeUnmeasuredEntries,
			&row.ObservedFrom,
			&row.ObservedAt,
			&row.ObservationFromReport,
			&row.PermissionDeniedCount,
			&row.NestedMountCount,
			&row.SymlinkCount,
			&row.OverBudgetCount,
			&row.IoErrorCount,
			&row.UnreadEntriesOnly,
			&row.ObservationSource,
			&row.UpdatedAt,
			&row.ObservationInventoryID,
			&row.ObservationRun,
			&row.VersionInventoryID,
			&row.VersionManifestSha256,
			&row.RegistrationMethod,
		); err != nil {
			return nil, classify(err)
		}
		id, err := storage.StorageIDOfKind(kind, payload)
		if err != nil {
			return nil, err
		}
		record, err := pathRecordFromRow(id.Owner(), path, row)
		if err != nil {
			return nil, err
		}
		result = append(result, pagePathRecord{StoragePK: storagePK, StorageSlug: slug, Record: record, Key: storage.RegistrationKey(key)})
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return result, nil
}

func pageAncestorTags(ctx context.Context, tx *sql.Tx, records []pagePathRecord) (map[string][]storage.TagRecord, error) {
	pairs := pageAncestorTagPairs(records)
	result := map[string][]storage.TagRecord{}
	for _, chunk := range pageTagPairChunks(pairs) {
		tags, err := pageTagsForPairs(ctx, tx, chunk)
		if err != nil {
			return nil, err
		}
		for _, tag := range tags {
			key := tag.StorageID.String()
			result[key] = append(result[key], tag.TagRecord)
		}
	}

	return result, nil
}

type pageTagPair struct {
	StoragePK int64
	StorageID extid.StorageOrMachineID
	Path      string
}

type pageTagRow struct {
	StorageID extid.StorageID
	storage.TagRecord
}

func pageAncestorTagPairs(records []pagePathRecord) []pageTagPair {
	type pairKey struct {
		StoragePK int64
		Path      string
	}

	unique := map[pairKey]pageTagPair{}
	for _, record := range records {
		ancestors := storage.AncestorsFor(record.Record.StorageID.Type, record.Record.Path)
		for path, ok := ancestors.Next(); ok; path, ok = ancestors.Next() {
			pair := pageTagPair{StoragePK: record.StoragePK, StorageID: record.Record.StorageID, Path: path}
			unique[pairKey{StoragePK: pair.StoragePK, Path: pair.Path}] = pair
		}
	}

	pairs := make([]pageTagPair, 0, len(unique))
	for _, pair := range unique {
		pairs = append(pairs, pair)
	}
	sort.Slice(pairs, func(left, right int) bool {
		comparison := storage.CompareOwners(pairs[left].StorageID, pairs[right].StorageID)
		if comparison == 0 {
			return pairs[left].Path < pairs[right].Path
		}
		return comparison < 0
	})

	return pairs
}

func compareStorageID(left, right extid.StorageID) int {
	return storage.CompareOwners(left.Owner(), right.Owner())
}

func pageTagPairChunks(pairs []pageTagPair) [][]pageTagPair {
	chunks := make([][]pageTagPair, 0, (len(pairs)+tagPairQueryChunkSize-1)/tagPairQueryChunkSize)
	for start := 0; start < len(pairs); start += tagPairQueryChunkSize {
		end := start + tagPairQueryChunkSize
		if end > len(pairs) {
			end = len(pairs)
		}
		chunks = append(chunks, pairs[start:end])
	}

	return chunks
}

func pageTagsForPairs(ctx context.Context, tx *sql.Tx, pairs []pageTagPair) (_ []pageTagRow, err error) {
	if len(pairs) == 0 {
		return []pageTagRow{}, nil
	}

	// sqlc cannot express the dynamically composed requested-path tuple list.
	var statement strings.Builder
	statement.WriteString(`WITH requested(storage_pk, path) AS (VALUES `)
	arguments := make([]any, 0, len(pairs)*2)
	for index, pair := range pairs {
		if index > 0 {
			statement.WriteString(", ")
		}
		statement.WriteString("(?, ?)")
		arguments = append(arguments, pair.StoragePK, pair.Path)
	}
	statement.WriteString(`)
SELECT
  s.resource_kind,
  s.storage_id,
  t.path,
  t.key,
  t.value
FROM requested AS r
JOIN storage_resources AS s ON s.storage_pk = r.storage_pk
JOIN path_tags AS t ON t.storage_pk = s.storage_pk
  AND t.path = r.path
ORDER BY
  s.resource_kind,
  s.storage_id,
  t.path,
  t.key`)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	result := []pageTagRow{}
	for rows.Next() {
		var kind string
		var payload []byte
		var tag pageTagRow
		if err := rows.Scan(&kind, &payload, &tag.Path, &tag.Key, &tag.Value); err != nil {
			return nil, classify(err)
		}
		tag.StorageID, err = storage.StorageIDOfKind(kind, payload)
		if err != nil {
			return nil, err
		}
		result = append(result, tag)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return result, nil
}
