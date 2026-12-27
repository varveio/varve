// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"sort"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/storage"
)

// queryItem is a matching path as a query returns it. tags are the tags of
// the page's paths and the paths above them in this path's storage; terms
// are the query's, none for a query without them.
func queryItem(record storage.PathRecord, tags []storage.TagRecord, terms []string) (apiv1.PathQueryItem, error) {
	id, ok := record.StorageID.Storage()
	if !ok {
		return apiv1.PathQueryItem{}, unanswerable("storage_id")
	}
	above := tagsAbove(id, record.Path, tags)
	path, err := pathFromRecord(record, above)
	if err != nil {
		return apiv1.PathQueryItem{}, err
	}

	item := apiv1.PathQueryItem{
		StorageID:          path.StorageID,
		Path:               path.Path,
		RegisteredAt:       path.RegisteredAt,
		UpdatedAt:          path.UpdatedAt,
		Description:        path.Description,
		Tags:               path.Tags,
		EffectiveTags:      path.EffectiveTags,
		Attributes:         path.Attributes,
		RegistrationMethod: string(path.RegistrationMethod),
		Observation:        path.Observation,
	}
	if len(terms) > 0 {
		match := pathMatch(record, path.Tags, terms)
		if len(match.Fields) == 0 {
			return apiv1.PathQueryItem{}, unanswerable("match.fields")
		}
		item.Match = &match
	}

	return item, nil
}

// tagsAbove keeps the tags set on path and on the paths above it.
func tagsAbove(id extid.StorageID, path string, tags []storage.TagRecord) []storage.TagRecord {
	above := map[string]bool{}
	for _, ancestor := range storage.PathAndAbove(id, path) {
		above[ancestor] = true
	}

	kept := []storage.TagRecord{}
	for _, tag := range tags {
		if above[tag.Path] {
			kept = append(kept, tag)
		}
	}

	return kept
}

// pathMatch says where the terms were found, by the rule the record's
// filter applies: a literal substring, ASCII letters in either case, in
// the path, the description, a tag value set on the path, or an attribute
// key or string value.
func pathMatch(record storage.PathRecord, own apiv1.Tags, terms []string) apiv1.PathMatch {
	match := apiv1.PathMatch{Fields: []apiv1.PathMatchFields{}, Keys: []string{}}
	if anyTermIn(record.Path, terms) {
		match.Fields = append(match.Fields, apiv1.PathMatchFieldsPath)
	}
	if record.Description != nil && anyTermIn(*record.Description, terms) {
		match.Fields = append(match.Fields, apiv1.PathMatchFieldsDescription)
	}
	for _, value := range own {
		if anyTermIn(value, terms) {
			match.Fields = append(match.Fields, apiv1.PathMatchFieldsTags)
			break
		}
	}

	for key, value := range record.Attributes {
		if anyTermIn(key, terms) || attributeValueMatchesTerms(value, terms) {
			match.Keys = append(match.Keys, key)
		}
	}
	if len(match.Keys) > 0 {
		sort.Strings(match.Keys)
		match.Fields = append(match.Fields, apiv1.PathMatchFieldsAttributes)
	}

	return match
}

func attributeValueMatchesTerms(value storage.AttributeValue, terms []string) bool {
	switch typed := value.(type) {
	case string:
		return anyTermIn(typed, terms)
	case []string:
		for _, member := range typed {
			if anyTermIn(member, terms) {
				return true
			}
		}
	case []any:
		for _, elem := range typed {
			if member, ok := elem.(string); ok && anyTermIn(member, terms) {
				return true
			}
		}
	}

	return false
}

func anyTermIn(text string, terms []string) bool {
	folded := foldASCII(text)
	for _, term := range terms {
		if strings.Contains(folded, foldASCII(term)) {
			return true
		}
	}

	return false
}

// foldASCII lowers ASCII letters only: free text matches only those in
// either case (api/v1/spec/api/schemas/PathFilter.md).
func foldASCII(text string) string { return pathcond.FoldASCII(text) }

// groupFromDomain reports the rule used by each contributing storage, and
// each value's figures of the attribute keys.
func groupFromDomain(group explore.PathGroup, inventories map[extid.StorageID]storage.GroupInventory, attributeKeys []string) apiv1.PathGroup {
	answer := apiv1.PathGroup{
		Basis:       apiv1.PathGroupBasisSubtree,
		Storages:    make([]apiv1.PathGroupStorage, len(group.Storages)),
		Overlaps:    group.Overlaps,
		TotalValues: group.TotalValues,
		Values:      make([]apiv1.PathGroupValue, len(group.Values)),
	}
	partitioned := 0
	for index, id := range group.Storages {
		basis := apiv1.PathGroupStorageBasisSubtree
		inventory, inventoried := inventories[id]
		if inventoried {
			basis = apiv1.PathGroupStorageBasisPartition
			partitioned++
		}
		answer.Storages[index] = apiv1.PathGroupStorage{StorageID: id.String(), Basis: basis, Pricing: pricingFromDomain(inventory.Pricing)}
	}
	// A group of some of the members, as a value's columns are, counts
	// only the storages of its own paths.
	if partitioned > 0 {
		answer.Basis = apiv1.PathGroupBasisMixed
		if partitioned == len(group.Storages) {
			answer.Basis = apiv1.PathGroupBasisPartition
		}
	}
	for index, value := range group.Values {
		var estimate *apiv1.EstimatedStorageCost
		if value.CostUnknownCount < value.MemberCount {
			estimate = usageCost(&value.Cost, value.ObjectsAtMinimum)
		}
		answer.Values[index] = apiv1.PathGroupValue{
			Value:                    value.Value,
			PathCount:                value.PathCount,
			EstimatedStorageCost:     estimate,
			CostUnknownCount:         value.CostUnknownCount,
			FileCount:                value.FileCount,
			SizeBytes:                value.SizeBytes,
			AllocatedBytes:           value.AllocatedBytes,
			UnsizedFiles:             value.UnsizedFiles,
			UnmeasuredEntries:        value.UnmeasuredEntries,
			SizeUnknownCount:         value.SizeUnknownCount,
			AllocationUnknownCount:   value.AllocationUnknownCount,
			LastModifiedAt:           optionalTimestamp(value.LastModifiedAt),
			UnobservedCount:          value.UnobservedCount,
			WithoutStoredTotalsCount: value.WithoutStoredTotalsCount,
			TotalsInAncestorCount:    value.TotalsInAncestorCount,
			TruncatedCount:           value.TruncatedCount,
			OldestObservedAt:         optionalTimestamp(value.OldestObservedAt),
			NewestObservedAt:         optionalTimestamp(value.NewestObservedAt),
		}
		if attributeKeys != nil {
			figures := make(map[string]apiv1.PathGroupAttribute, len(attributeKeys))
			for at, key := range attributeKeys {
				figure := value.Attributes[at]
				wire := apiv1.PathGroupAttribute{Count: figure.Count, OtherCount: figure.OtherCount}
				if figure.Count > 0 {
					wire.Sum, wire.Min, wire.Max = &figure.Sum, &figure.Min, &figure.Max
				}
				figures[key] = wire
			}
			answer.Values[index].Attributes = &figures
		}
	}

	return answer
}
