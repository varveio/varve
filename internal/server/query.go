// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// ListTagKeys answers one page of the tag keys set on registered paths,
// read from the record alone. Varve's own paths are not counted unless
// include_varve is true.
func (ops *operations) ListTagKeys(ctx context.Context, request apiv1.ListTagKeysRequestObject) (apiv1.ListTagKeysResponseObject, error) {
	if ops.backend.Store == nil {
		return nil, errNotImplemented
	}
	params := request.Params
	query, fingerprint, err := tagListQuery("", "", params.IncludeVarve, params.Limit, params.Cursor)
	if err != nil {
		return nil, err
	}

	page, err := ops.backend.Store.ListTagKeyPage(ctx, query)
	if err != nil {
		return nil, domainError(err, "")
	}

	answer := apiv1.TagKeyPage{Items: make([]apiv1.TagKeySummary, len(page.Items)), Total: page.Total}
	for index, item := range page.Items {
		answer.Items[index] = apiv1.TagKeySummary{Key: item.Key, PathCount: item.PathCount, ValueCount: item.ValueCount}
	}
	if page.HasMore {
		answer.NextCursor = nextTagListCursor(fingerprint, page.Items[len(page.Items)-1].Key)
	}

	return apiv1.ListTagKeys200JSONResponse(answer), nil
}

// ListTagValues answers one page of the values one tag key is set to on
// registered paths, each with the paths counted under it by the basis
// asked for. A key nobody uses has an empty page.
func (ops *operations) ListTagValues(ctx context.Context, request apiv1.ListTagValuesRequestObject) (apiv1.ListTagValuesResponseObject, error) {
	if ops.backend.Store == nil {
		return nil, errNotImplemented
	}
	if err := storage.CheckReadKey(request.TagKey); err != nil {
		return nil, err
	}
	params := request.Params
	basis := apiv1.ListTagValuesParamsBasisSet
	if params.Basis != nil {
		basis = *params.Basis
		if !basis.Valid() {
			return nil, invalidParameter("basis", "basis must be set or effective")
		}
	}
	query, fingerprint, err := tagListQuery(request.TagKey, basis, params.IncludeVarve, params.Limit, params.Cursor)
	if err != nil {
		return nil, err
	}

	var page storage.TagValuePage
	if basis == apiv1.ListTagValuesParamsBasisEffective {
		page, err = ops.effectiveTagValues(ctx, request.TagKey, query)
	} else {
		page, err = ops.backend.Store.ListTagValuePage(ctx, request.TagKey, query)
	}
	if err != nil {
		return nil, domainError(err, "")
	}

	answer := apiv1.TagValuePage{Key: request.TagKey, Items: make([]apiv1.TagValueSummary, len(page.Items)), Total: page.Total}
	for index, item := range page.Items {
		answer.Items[index] = apiv1.TagValueSummary{Value: item.Value, PathCount: item.PathCount}
	}
	if page.HasMore {
		answer.NextCursor = nextTagListCursor(fingerprint, page.Items[len(page.Items)-1].Value)
	}

	return apiv1.ListTagValues200JSONResponse(answer), nil
}

// effectiveTagValues reads every registered path with its effective value
// of the key, in one snapshot, as grouping by the key reads them, and
// counts the paths under each value, the automatic registrations left out
// as in every query. It counts paths alone, so it reads no figures.
func (ops *operations) effectiveTagValues(ctx context.Context, key string, query storage.TagListQuery) (storage.TagValuePage, error) {
	result, err := ops.backend.Store.QueryPaths(ctx, storage.PathQuery{
		Filter:          storage.PathFilter{LeaveOutOwn: query.LeaveOutOwn, LeaveOutAutomatic: true},
		SkipItems:       true,
		GroupKeys:       []string{key},
		GroupRecordOnly: true,
	})
	if err != nil {
		return storage.TagValuePage{}, err
	}

	return storage.EffectiveTagValuePage(result.GroupMembers, 0, query), nil
}

// QueryPaths answers one query of the registered paths: a page of the
// matching paths, their total and the groups asked for, all read from the
// record in one snapshot.
func (ops *operations) QueryPaths(ctx context.Context, request apiv1.QueryPathsRequestObject) (apiv1.QueryPathsResponseObject, error) {
	if ops.backend.Store == nil {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	query, err := pathQueryFromWire(*request.Body, time.Now(), ops.anchors)
	if err != nil {
		return nil, err
	}
	if err := query.anchorPath(ctx, ops.backend.Store); err != nil {
		return nil, err
	}
	if query.readsNow {
		keepNoAnswer(ctx)
	}

	result, err := ops.backend.Store.QueryPaths(ctx, query.request)
	if errors.Is(err, storage.ErrMachineNotFound) && query.request.Filter.Machine != nil {
		machine := query.request.Filter.Machine.ID.String()
		return nil, apierr.New(apierr.CodeMachineNotFound, fmt.Sprintf(`no machine is called "%s"`, machine), map[string]any{"machine": machine})
	}
	if err != nil {
		return nil, domainError(err, "")
	}

	// A Filesystem's inventory in use is read for its grouped figures; a
	// Bucket's are the record's.
	if err := ops.backend.Explore.ReadGroupInventories(ctx, result, admitOf(ctx)); err != nil {
		return nil, domainError(err, "")
	}
	prices, err := explore.PriceGroupFigures(result)
	if err != nil {
		return nil, domainError(err, "")
	}

	answer, err := query.answer(result, prices)
	if err != nil {
		return nil, err
	}

	return apiv1.QueryPaths200JSONResponse(answer), nil
}

// answer is the contract's result for what the record returned, its
// stored own totals at prices.
func (query pathQuery) answer(result storage.PathQueryResult, prices explore.GroupPrices) (apiv1.PathQueryResult, error) {
	answer := apiv1.PathQueryResult{Items: []apiv1.PathQueryItem{}, Total: result.Total, OmittedAutomaticCount: result.OmittedAutomatic, Groups: map[string]apiv1.PathGroup{}}
	if !query.items && (len(query.groupKeys) > 0 || query.request.Summary) {
		answer.Total = 0
		for index, member := range result.GroupMembers {
			if _, only := result.GroupOnly[index]; !only && !member.Unlisted {
				answer.Total++
			}
		}
	}

	for _, record := range result.Records {
		item, err := queryItem(record, result.Tags[record.StorageID.String()], query.request.Filter.Terms)
		if err != nil {
			return apiv1.PathQueryResult{}, err
		}
		item.StorageSlug = result.StorageSlugs[item.StorageID]
		if query.itemAttributes != nil {
			maps.DeleteFunc(item.Attributes, func(key string, _ apiv1.AttributeValue) bool { return !query.itemAttributes[key] })
		}
		answer.Items = append(answer.Items, item)
	}
	if result.HasMore && len(answer.Items) > 0 {
		if result.LastRegistration == 0 {
			return apiv1.PathQueryResult{}, errNoLastRegistration
		}
		last := answer.Items[len(answer.Items)-1]
		answer.NextCursor = query.nextCursor(last.StorageID, last.Path, result.LastKey, result.LastRegistration)
	}

	if query.request.ListAttributeKeys {
		keys := make([]apiv1.AttributeKeySummary, len(result.AttributeKeys))
		for index, key := range result.AttributeKeys {
			keys[index] = apiv1.AttributeKeySummary{
				Key:         key.Key,
				PathCount:   key.PathCount,
				NumberCount: key.NumberCount,
				StringCount: key.StringCount,
				ArrayCount:  key.ArrayCount,
				Min:         key.Min,
				Max:         key.Max,
			}
		}
		answer.AttributeKeys = &keys
	}

	if query.request.IncludeFacets {
		source := result.Facets
		if len(source) == 0 && len(query.request.Facets) > 0 {
			source = make([]storage.PathAttributeFacet, len(query.request.Facets))
			for i, key := range query.request.Facets {
				source[i] = storage.PathAttributeFacet{Key: key}
			}
		}
		facets := make([]apiv1.PathAttributeFacet, len(source))
		for index, facet := range source {
			buckets := make([]apiv1.PathFacetBucket, len(facet.Buckets))
			for bucketIndex, bucket := range facet.Buckets {
				buckets[bucketIndex] = apiv1.PathFacetBucket{
					Value:     bucket.Value,
					PathCount: bucket.PathCount,
				}
			}
			facets[index] = apiv1.PathAttributeFacet{
				Key:       facet.Key,
				Buckets:   buckets,
				Truncated: facet.Truncated,
			}
		}
		answer.Facets = &facets
	}

	groups, err := query.groups(result, prices)
	if err != nil {
		return apiv1.PathQueryResult{}, err
	}
	answer.Groups = groups

	if query.request.Summary {
		summary, err := query.summary(result, prices)
		if err != nil {
			return apiv1.PathQueryResult{}, err
		}
		answer.Summary = &summary
	}

	return answer, nil
}

// groups returns the totals for each requested key.
func (query pathQuery) groups(result storage.PathQueryResult, prices explore.GroupPrices) (map[string]apiv1.PathGroup, error) {
	groups := map[string]apiv1.PathGroup{}
	for index, key := range query.groupKeys {
		members := groupMembers(result, key)
		group, err := explore.GroupPaths(members, prices, index, query.groupSort, query.groupLimit)
		if err != nil {
			return nil, err
		}
		answer := groupFromDomain(group, result.InventoryInUse, query.request.GroupAttributes)
		if query.columnKey != "" && key != query.columnKey {
			if err := query.groupColumns(&answer, group, members, prices, index, result.InventoryInUse); err != nil {
				return nil, err
			}
		}
		groups[key] = answer
	}

	return groups, nil
}

// summary is the figures of every matching path, as one value of a group
// that they all have, with that group's storages.
func (query pathQuery) summary(result storage.PathQueryResult, prices explore.GroupPrices) (apiv1.PathSummary, error) {
	group, err := explore.SummarizePaths(groupMembers(result, ""), prices, len(query.request.GroupAttributes))
	if err != nil {
		return apiv1.PathSummary{}, err
	}
	wire := groupFromDomain(group, result.InventoryInUse, query.request.GroupAttributes)
	value := wire.Values[0]

	return apiv1.PathSummary{
		Basis:                    apiv1.PathSummaryBasis(wire.Basis),
		Storages:                 wire.Storages,
		PathCount:                value.PathCount,
		FileCount:                value.FileCount,
		SizeBytes:                value.SizeBytes,
		AllocatedBytes:           value.AllocatedBytes,
		UnsizedFiles:             value.UnsizedFiles,
		UnmeasuredEntries:        value.UnmeasuredEntries,
		SizeUnknownCount:         value.SizeUnknownCount,
		AllocationUnknownCount:   value.AllocationUnknownCount,
		EstimatedStorageCost:     value.EstimatedStorageCost,
		CostUnknownCount:         value.CostUnknownCount,
		LastModifiedAt:           value.LastModifiedAt,
		UnobservedCount:          value.UnobservedCount,
		WithoutStoredTotalsCount: value.WithoutStoredTotalsCount,
		TotalsInAncestorCount:    value.TotalsInAncestorCount,
		TruncatedCount:           value.TruncatedCount,
		OldestObservedAt:         value.OldestObservedAt,
		NewestObservedAt:         value.NewestObservedAt,
		Attributes:               value.Attributes,
	}, nil
}

// groupMembers is the members in the group of key, "" for the summary: a
// member that counts only in the group of an unfiltered key is left out
// of every other, and each member has the own totals of its group's set
// (explore.MembersOf).
func groupMembers(result storage.PathQueryResult, key string) []storage.GroupMember {
	if len(result.GroupUnfilteredKeys) == 0 {
		// One set: every member, and every path inside one, counts in
		// every group.
		return result.GroupMembers
	}
	members := make([]storage.GroupMember, 0, len(result.GroupMembers))
	for index, member := range result.GroupMembers {
		if only, isOnly := result.GroupOnly[index]; !isOnly || only == key {
			members = append(members, member)
		}
	}
	return explore.MembersOf(result, key, members)
}

// groupColumns groups the members of each value of a group, whose key is
// at row, again by the key of group_columns.
func (query pathQuery) groupColumns(answer *apiv1.PathGroup, group explore.PathGroup, members []storage.GroupMember, prices explore.GroupPrices, row int, inventories map[extid.StorageID]storage.GroupInventory) error {
	column := slices.Index(query.request.GroupKeys, query.columnKey)
	byValue := map[string][]storage.GroupMember{}
	var none []storage.GroupMember
	for _, member := range members {
		if value := member.Values[row]; value != nil {
			byValue[*value] = append(byValue[*value], member)
		} else {
			none = append(none, member)
		}
	}

	for index, value := range group.Values {
		cells := none
		if value.Value != nil {
			cells = byValue[*value.Value]
		}
		columns, err := explore.GroupPaths(cells, prices, column, query.groupSort, min(query.groupLimit, maxColumnValues))
		if err != nil {
			return err
		}
		wire := groupFromDomain(columns, inventories, query.request.GroupAttributes)
		answer.Values[index].Columns = &wire
	}

	return nil
}
