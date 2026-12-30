// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"encoding/json"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/childsqlc"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

const pathReadBatchSize = 200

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
	byPath := make(map[string][]storage.AttributeRow)
	for _, attribute := range attributes {
		if _, ok := batch[attribute.Path]; !ok {
			continue
		}
		num, err := nullableFloat64(attribute.NumericValue)
		if err != nil {
			return nil, err
		}
		byPath[attribute.Path] = append(byPath[attribute.Path], storage.AttributeRow{
			Key:   attribute.Key,
			Kind:  storage.AttributeKind(attribute.Kind),
			Value: attribute.Value,
			Num:   num,
		})
	}
	for path, attrRows := range byPath {
		decoded, err := storage.DecodeAttributeRows(attrRows)
		if err != nil {
			return nil, err
		}
		records[batch[path]].Attributes = decoded
	}

	return records, nil
}

func registrationRow(row childsqlc.ListRegistrationsForPathsRow) sqlcgen.GetRegisteredPathRow {
	return sqlcgen.GetRegisteredPathRow{
		PathPk:                        row.PathPk,
		Description:                   row.Description,
		RegisteredAt:                  row.RegisteredAt,
		UpdatedAt:                     row.UpdatedAt,
		RefreshGeneration:             row.RefreshGeneration,
		ObservedKind:                  row.ObservedKind,
		ObservationCoverage:           row.ObservationCoverage,
		EntrySizeBytes:                row.EntrySizeBytes,
		EntryAllocatedBytes:           row.EntryAllocatedBytes,
		EntryLastModifiedAt:           row.EntryLastModifiedAt,
		SubtreeFileCount:              row.SubtreeFileCount,
		SubtreeSizeBytes:              row.SubtreeSizeBytes,
		SubtreeAllocatedBytes:         row.SubtreeAllocatedBytes,
		SubtreeLastModifiedAt:         row.SubtreeLastModifiedAt,
		ObservedFrom:                  row.ObservedFrom,
		ObservedAt:                    row.ObservedAt,
		CurrentThroughAt:              row.CurrentThroughAt,
		ObservationSource:             row.ObservationSource,
		ObservationInventoryID:        row.ObservationInventoryID,
		ObservationVersionStampSha256: row.ObservationVersionStampSha256,
		ObservationDetails:            row.ObservationDetails,
		RegistrationMethod:            row.RegistrationMethod,
	}
}
