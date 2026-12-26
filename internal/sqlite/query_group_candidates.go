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

// queryGroupCandidates reads the rows of one resource that filter
// selects, in path order, and only those of paths when it is not nil.
func queryGroupCandidates(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter, paths []string) (*sql.Rows, error) {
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
  observed_from,
  observed_at,
  observation_from_report,
  permission_denied_count,
  nested_mount_count,
  symlink_count,
  over_budget_count,
  io_error_count,
  unread_entries_only,
  version_inventory_id,
  version_manifest_sha256`)
	arguments := []any{}
	candidateColumns{condition: storage.UnselectedCondition(filter.Condition)}.write(&statement, &arguments)
	statement.WriteString(`
FROM paths
WHERE storage_pk = ?`)
	arguments = append(arguments, resource.StoragePK)
	appendCandidateConditions(&statement, &arguments, resource, filter)
	if paths != nil {
		statement.WriteString(" AND path IN (SELECT value FROM json_each(?))")
		arguments = append(arguments, jsonArgument(paths))
	}
	appendPathOrder(&statement, false)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	return rows, classify(err)
}

// groupCandidateScan reads the rows of a cursor of group candidates, each
// into the same row.
type groupCandidateScan struct {
	path         string
	row          sqlcgen.GetRegisteredPathRow
	destinations []any
}

// newGroupCandidateScan scans a candidate's own columns, and the cursor's
// further columns into extra.
func newGroupCandidateScan(extra ...any) *groupCandidateScan {
	scan := &groupCandidateScan{}
	row := &scan.row
	scan.destinations = append([]any{
		&scan.path,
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
		&row.ObservedFrom,
		&row.ObservedAt,
		&row.ObservationFromReport,
		&row.PermissionDeniedCount,
		&row.NestedMountCount,
		&row.SymlinkCount,
		&row.OverBudgetCount,
		&row.IoErrorCount,
		&row.UnreadEntriesOnly,
		&row.VersionInventoryID,
		&row.VersionManifestSha256,
	}, extra...)

	return scan
}

// next reads the cursor's current row as a candidate, translating any
// stored observation lineage stamp under lineage.
func (scan *groupCandidateScan) next(rows groupCandidateRows, resourceType extid.Type, lineage storage.ObservationLineage) (groupCandidate, error) {
	if err := rows.Scan(scan.destinations...); err != nil {
		return groupCandidate{}, classify(err)
	}
	record, err := pathRecordFromRow(extid.StorageID{ID: extid.ID{Type: resourceType}}.Owner(), scan.path, scan.row)
	if err != nil {
		return groupCandidate{}, err
	}
	lineage.TranslateObservation(record.Observation)

	return groupCandidate{Path: scan.path, RegisteredAt: record.RegisteredAt, Observation: record.Observation}, nil
}
