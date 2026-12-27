// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// countAttributeKeys sets result's attribute keys of matched, the rows the
// query matches, with each storage's bound to one GROUP BY over their
// attributes.
func countAttributeKeys(ctx context.Context, tx *sql.Tx, matched []pathPair, result *storage.PathQueryResult) error {
	byStorage := map[int64][]string{}
	for _, pair := range matched {
		byStorage[pair.StoragePK] = append(byStorage[pair.StoragePK], pair.Path)
	}

	keys := map[string]*storage.AttributeKeyCount{}
	for storagePK, paths := range byStorage {
		rows, err := sqlcgen.New(tx).CountAttributeKeys(ctx, sqlcgen.CountAttributeKeysParams{StoragePk: storagePK, Paths: jsonArgument(paths)})
		if err != nil {
			return classify(err)
		}
		for _, row := range rows {
			key := keys[row.Key]
			if key == nil {
				key = &storage.AttributeKeyCount{Key: row.Key}
				keys[row.Key] = key
			}
			key.PathCount += row.PathCount
			key.NumberCount += row.NumberCount
			key.StringCount += row.StringCount
			key.ArrayCount += row.ArrayCount
			if row.NumberCount > 0 {
				least := row.Least
				greatest := row.Greatest
				if key.Min == nil || least < *key.Min {
					key.Min = &least
				}
				if key.Max == nil || greatest > *key.Max {
					key.Max = &greatest
				}
			}
		}
	}

	result.AttributeKeys = make([]storage.AttributeKeyCount, 0, len(keys))
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		result.AttributeKeys = append(result.AttributeKeys, *keys[name])
	}
	return nil
}

// groupMatches is the group members that match the whole query and that
// the list shows: those no GroupOnly entry keeps to one group alone, and
// not left out of the list (GroupMember.Unlisted).
func groupMatches(resources []selectedStorage, result storage.PathQueryResult) []pathPair {
	storagePKs := make(map[extid.StorageID]int64, len(resources))
	for _, resource := range resources {
		storagePKs[resource.ID] = resource.StoragePK
	}
	matched := make([]pathPair, 0, len(result.GroupMembers)-len(result.GroupOnly))
	for index, member := range result.GroupMembers {
		if _, only := result.GroupOnly[index]; !only && !member.Unlisted {
			matched = append(matched, pathPair{StoragePK: storagePKs[member.StorageID], Path: member.Path})
		}
	}
	return matched
}
