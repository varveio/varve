// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

type groupCandidate struct {
	Path         string
	RegisteredAt time.Time
	Observation  *storage.ObservationRecord
}

type groupCandidateRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

func queryGroupCandidates(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter) (*sql.Rows, error) {
	// sqlc cannot express the dynamically composed group filter and sort clauses.
	var statement strings.Builder
	statement.WriteString(`SELECT
  path,
  registered_at,
  updated_at,
  observation_source,
  observation_inventory_id,
  kind,
  coverage,
  entry_size_bytes,
  entry_allocated_bytes,
  entry_last_modified_at,
  subtree_file_count,
  subtree_size_bytes,
  subtree_allocated_bytes,
  subtree_last_modified_at,
  subtree_unsized_files,
  subtree_unmeasured_entries,
  observed_at,
  permission_denied_count,
  nested_mount_count,
  symlink_count,
  over_budget_count,
  io_error_count,
  unread_entries_only,
  version_inventory_id,
  version_manifest_sha256`)
	arguments := []any{}
	candidateColumns{filter.Condition}.write(&statement, &arguments)
	statement.WriteString(`
FROM paths
WHERE storage_pk = ?`)
	arguments = append(arguments, resource.StoragePK)
	appendCandidateConditions(&statement, &arguments, resource, filter)
	appendPathOrder(&statement, false)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	return rows, classify(err)
}

// scanGroupCandidate reads one candidate row, and the cursor's further
// columns into extra.
func scanGroupCandidate(rows groupCandidateRows, resourceType extid.Type, extra ...any) (groupCandidate, error) {
	var candidate groupCandidate
	var row sqlcgen.GetRegisteredPathRow
	destinations := []any{
		&candidate.Path,
		&row.RegisteredAt,
		&row.UpdatedAt,
		&row.ObservationSource,
		&row.ObservationInventoryID,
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
		&row.ObservedAt,
		&row.PermissionDeniedCount,
		&row.NestedMountCount,
		&row.SymlinkCount,
		&row.OverBudgetCount,
		&row.IoErrorCount,
		&row.UnreadEntriesOnly,
		&row.VersionInventoryID,
		&row.VersionManifestSha256,
	}
	if err := rows.Scan(append(destinations, extra...)...); err != nil {
		return groupCandidate{}, classify(err)
	}
	record, err := pathRecordFromRow(extid.StorageID{ID: extid.ID{Type: resourceType}}.Owner(), candidate.Path, row)
	if err != nil {
		return groupCandidate{}, err
	}
	candidate.RegisteredAt = record.RegisteredAt
	candidate.Observation = record.Observation

	return candidate, nil
}
