// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/childsqlc"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

const pathReadBatchSize = 200

// ListNearestRegisteredChildren returns the query-relative nearest registered
// paths in byte order, without hydrating their retained state.
func (store *Store) ListNearestRegisteredChildren(ctx context.Context, id extid.StorageID, scope string) ([]string, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}

	var paths []string
	if scope == "" {
		paths, err = queries.ListRegisteredDescendantPathsAtRoot(ctx, storagePK)
	} else {
		lower := scope + "/"
		upper := scope + "0"
		if id.Type == extid.Bucket {
			if !strings.HasSuffix(scope, "/") {
				return []string{}, nil
			}
			lower = scope
			upper = strings.TrimSuffix(scope, "/") + "0"
		}
		paths, err = queries.ListRegisteredDescendantPathsInRange(ctx, sqlcgen.ListRegisteredDescendantPathsInRangeParams{
			StoragePk: storagePK,
			LowerPath: lower,
			UpperPath: upper,
		})
	}
	if err != nil {
		return nil, classify(err)
	}

	selected := make([]string, 0)
	selectedSet := make(map[string]bool)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// BINARY query order puts ancestors first. Any skipped ancestor is
		// already hidden by a selected ancestor of this path.
		iterator := storage.AncestorsFor(id.Type, path)
		_, _ = iterator.Next()
		hidden := false
		for ancestor, ok := iterator.Next(); ok && len(ancestor) > len(scope); ancestor, ok = iterator.Next() {
			if selectedSet[ancestor] {
				hidden = true
				break
			}
		}
		if !hidden {
			selected = append(selected, path)
			selectedSet[path] = true
		}
	}

	return selected, nil
}

// ListRegistrationsForPaths reads present sparse path state for exactly the
// requested paths. Sorted children may request a large physical page, so the
// SQL input is split into bounded batches.
func (store *Store) ListRegistrationsForPaths(ctx context.Context, id extid.StorageID, paths []string) ([]storage.PathRecord, error) {
	if len(paths) == 0 {
		return []storage.PathRecord{}, nil
	}
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}

	records := make([]storage.PathRecord, 0)
	for start := 0; start < len(paths); start += pathReadBatchSize {
		end := min(start+pathReadBatchSize, len(paths))
		encoded, err := json.Marshal(paths[start:end])
		if err != nil {
			return nil, err
		}
		batch, err := readPathBatch(ctx, store.children, id, storagePK, string(encoded))
		if err != nil {
			return nil, err
		}
		records = append(records, batch...)
	}

	return records, nil
}

func readPathBatch(ctx context.Context, queries *childsqlc.Queries, id extid.StorageID, storagePK int64, pathsJSON string) ([]storage.PathRecord, error) {
	rows, err := queries.ListRegistrationsForPaths(ctx, childsqlc.ListRegistrationsForPathsParams{StoragePk: storagePK, PathsJson: pathsJSON})
	if err != nil {
		return nil, classify(err)
	}

	records := make([]storage.PathRecord, 0, len(rows))
	batch := make(map[string]int, len(rows))
	for _, row := range rows {
		record, err := pathRecordFromRow(id.Owner(), row.Path, registrationRow(row))
		if err != nil {
			return nil, err
		}
		record.Attributes = make(map[string]storage.AttributeValue)
		records = append(records, record)
		batch[row.Path] = len(records) - 1
	}

	attributes, err := queries.ListAttributesForPaths(ctx, childsqlc.ListAttributesForPathsParams{StoragePk: storagePK, PathsJson: pathsJSON})
	if err != nil {
		return nil, classify(err)
	}
	for _, attribute := range attributes {
		index, ok := batch[attribute.Path]
		if !ok {
			continue
		}
		value, err := parseAttributeValue(attribute.ValueJson)
		if err != nil {
			return nil, err
		}
		records[index].Attributes[attribute.Key] = value
	}

	return records, nil
}

func registrationRow(row childsqlc.ListRegistrationsForPathsRow) sqlcgen.GetRegisteredPathRow {
	return sqlcgen.GetRegisteredPathRow{
		Description:              row.Description,
		RegisteredAt:             row.RegisteredAt,
		UpdatedAt:                row.UpdatedAt,
		ObservationInventoryID:   row.ObservationInventoryID,
		RefreshGeneration:        row.RefreshGeneration,
		Kind:                     row.Kind,
		Coverage:                 row.Coverage,
		EntrySizeBytes:           row.EntrySizeBytes,
		EntryAllocatedBytes:      row.EntryAllocatedBytes,
		EntryLastModifiedAt:      row.EntryLastModifiedAt,
		SubtreeFileCount:         row.SubtreeFileCount,
		SubtreeSizeBytes:         row.SubtreeSizeBytes,
		SubtreeAllocatedBytes:    row.SubtreeAllocatedBytes,
		SubtreeLastModifiedAt:    row.SubtreeLastModifiedAt,
		SubtreeUnsizedFiles:      row.SubtreeUnsizedFiles,
		SubtreeUnmeasuredEntries: row.SubtreeUnmeasuredEntries,
		ObservedAt:               row.ObservedAt,
		PermissionDeniedCount:    row.PermissionDeniedCount,
		NestedMountCount:         row.NestedMountCount,
		SymlinkCount:             row.SymlinkCount,
		OverBudgetCount:          row.OverBudgetCount,
		IoErrorCount:             row.IoErrorCount,
		UnreadEntriesOnly:        row.UnreadEntriesOnly,
		ObservationSource:        row.ObservationSource,
		ObservationRun:           row.ObservationRun,
		VersionInventoryID:       row.VersionInventoryID,
		VersionManifestSha256:    row.VersionManifestSha256,
		RegistrationMethod:       row.RegistrationMethod,
	}
}
