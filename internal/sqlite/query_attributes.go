// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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

// emptyFacets returns empty PathAttributeFacet entries in request order when
// request asks for facets, and nil otherwise.
func emptyFacets(request storage.PathQuery) []storage.PathAttributeFacet {
	if !request.IncludeFacets {
		return nil
	}
	facets := make([]storage.PathAttributeFacet, len(request.Facets))
	for i, key := range request.Facets {
		facets[i] = storage.PathAttributeFacet{
			Key:     key,
			Buckets: []storage.PathFacetBucket{},
		}
	}
	return facets
}

// countAttributeFacets computes typed value facet counts over matched paths for
// each key in facetKeys, returning facets in request order with buckets sorted
// by storage.SortFacetBuckets and truncated to facetLimit.
func countAttributeFacets(ctx context.Context, tx *sql.Tx, matched []pathPair, facetKeys []string, facetLimit int, result *storage.PathQueryResult) error {
	byStorage := map[int64][]string{}
	for _, pair := range matched {
		byStorage[pair.StoragePK] = append(byStorage[pair.StoragePK], pair.Path)
	}

	type bucketKey struct {
		kind  string
		value string
	}
	countsByKey := make(map[string]map[bucketKey]int64, len(facetKeys))
	for _, key := range facetKeys {
		countsByKey[key] = map[bucketKey]int64{}
	}

	queries := sqlcgen.New(tx)
	for storagePK, paths := range byStorage {
		rows, err := queries.CountAttributeFacets(ctx, sqlcgen.CountAttributeFacetsParams{
			StoragePk: storagePK,
			Paths:     jsonArgument(paths),
			Keys:      facetKeys,
		})
		if err != nil {
			return classify(err)
		}
		for _, row := range rows {
			counts := countsByKey[row.Key]
			if counts == nil {
				continue
			}
			counts[bucketKey{kind: row.BucketKind, value: row.Value}] += row.PathCount
		}
	}

	result.Facets = make([]storage.PathAttributeFacet, len(facetKeys))
	for i, key := range facetKeys {
		counts := countsByKey[key]
		buckets := make([]storage.PathFacetBucket, 0, len(counts))
		for bk, count := range counts {
			val, err := decodeFacetBucketValue(bk.kind, bk.value)
			if err != nil {
				return fmt.Errorf("facet %q: %w", key, err)
			}
			buckets = append(buckets, storage.PathFacetBucket{
				Value:     val,
				PathCount: count,
			})
		}
		storage.SortFacetBuckets(buckets)
		truncated := false
		if len(buckets) > facetLimit {
			truncated = true
			buckets = buckets[:facetLimit]
		}
		result.Facets[i] = storage.PathAttributeFacet{
			Key:       key,
			Buckets:   buckets,
			Truncated: truncated,
		}
	}
	return nil
}

func decodeFacetBucketValue(kind, value string) (storage.AttributeValue, error) {
	switch storage.AttributeKind(kind) {
	case storage.AttributeKindString:
		return value, nil
	case storage.AttributeKindBool:
		switch value {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return nil, fmt.Errorf("database contains invalid boolean facet value %q", value)
		}
	case storage.AttributeKindNumber:
		decoded, err := storage.DecodeAttributeValue(value)
		if err != nil {
			return nil, err
		}
		num, ok := decoded.(json.Number)
		if !ok {
			return nil, fmt.Errorf("database contains non-numeric facet value %q", value)
		}
		return num, nil
	default:
		return nil, fmt.Errorf("database contains unknown facet bucket kind %q", kind)
	}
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
