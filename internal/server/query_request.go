// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// The bounds the contract puts on a query and a page.
const (
	defaultLimit  = 100
	maxLimit      = 1000
	maxGroupKeys  = 16
	maxTerms      = 32
	maxTermLength = 256

	maxProjectedKeys   = 64
	maxGroupAttributes = 4

	// maxColumnValues bounds the values of each value's columns, which
	// group_limit bounds too.
	maxColumnValues = 50
)

// pathQuery is a queryPaths request as the record reads it, with what the
// answer needs besides.
type pathQuery struct {
	request     storage.PathQuery
	items       bool
	groupKeys   []string
	groupSort   explore.GroupSort
	groupLimit  int
	fingerprint string
	// itemAttributes, when not nil, are the only attributes an item returns.
	itemAttributes map[string]bool
	// columnKey is the key each value of the other groups is grouped by
	// again, "" for none.
	columnKey string
	// now is the instant the filter's query reads as now, which every page
	// of one request reads the same; readsNow is set when it reads it.
	now      time.Time
	readsNow bool
	// anchor is the cursor's anchor, nil when it carries its path.
	anchor *pathAnchor
	// anchors seals the anchor of a cursor of a page that ends at a long
	// path.
	anchors anchorSealer
}

// pathQueryFromWire checks every member of a queryPaths body against the
// contract and returns it as the record reads it. now is what the filter's
// query reads as now, unless the cursor carries the instant its first page
// read. It is cut to the microsecond, as the record's times are: a path
// registered at that instant is not before it. anchors seals the anchors of
// its cursors.
func pathQueryFromWire(body apiv1.PathQuery, now time.Time, anchors anchorSealer) (pathQuery, error) {
	// The cursor is refused after the rest of the body, whose own
	// refusals come first.
	cursor, now, cursorErr := decodePathCursor(body.Cursor, storage.Instant(now))
	query := pathQuery{request: storage.PathQuery{IncludeTags: true}, now: now, anchors: anchors}
	query.request.Filter.LeaveOutOwn = true
	query.request.Filter.LeaveOutAutomatic = true
	var filter pathFilter
	if body.Filter != nil {
		var err error
		filter, err = filterFromWire(*body.Filter, query.now)
		if err != nil {
			return pathQuery{}, err
		}
		query.request.Filter = filter.filter
		query.request.Tags = filter.effectiveTags
		query.readsNow = filter.readsNow
	}
	if err := query.readInclude(body); err != nil {
		return pathQuery{}, err
	}
	if err := query.readPage(body); err != nil {
		return pathQuery{}, err
	}
	if err := query.readGroups(body); err != nil {
		return pathQuery{}, err
	}
	if err := query.readFacets(body); err != nil {
		return pathQuery{}, err
	}
	// A query that cannot hold matches no path, which the record need
	// not read, unless a key's group leaves out its own conditions: the
	// query's condition then says which paths none of the rest holds for.
	if filter.matchesNothing && len(query.request.GroupUnfilteredKeys) == 0 {
		query.request.Filter.MatchNoStorage = true
	}

	query.fingerprint = queryFingerprint(body.Filter, query)
	if cursorErr != nil {
		return pathQuery{}, cursorErr
	}
	if cursor != nil {
		if err := query.readCursor(*cursor); err != nil {
			return pathQuery{}, err
		}
	}

	return query, nil
}

func (query *pathQuery) readInclude(body apiv1.PathQuery) error {
	include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeItems}
	if body.Include != nil {
		include = *body.Include
	}
	if len(include) == 0 {
		return invalidQueryMember("include", "include names at least one part")
	}

	groups := false
	seen := map[apiv1.PathQueryInclude]bool{}
	for _, part := range include {
		if !part.Valid() || seen[part] {
			return invalidQueryMember("include", fmt.Sprintf(`"%s" is not a part, or is named twice`, part))
		}
		seen[part] = true
		query.items = query.items || part == apiv1.PathQueryIncludeItems
		groups = groups || part == apiv1.PathQueryIncludeGroups
	}
	query.request.SkipItems = !query.items
	query.request.ListAttributeKeys = seen[apiv1.PathQueryIncludeAttributeKeys]
	query.request.IncludeFacets = seen[apiv1.PathQueryIncludeFacets]
	query.request.Summary = seen[apiv1.PathQueryIncludeSummary]
	if groups != (body.GroupBy != nil) {
		return invalidQueryMember("group_by", "group_by and groups in include go together")
	}

	return nil
}

func (query *pathQuery) readFacets(body apiv1.PathQuery) error {
	limit, err := storage.ValidateFacetRequest(query.request.IncludeFacets, body.Facets, body.FacetLimit)
	if err != nil {
		return err
	}
	if query.request.IncludeFacets {
		query.request.Facets = slices.Clone(*body.Facets)
		query.request.FacetLimit = limit
	}

	return nil
}

func (query *pathQuery) readPage(body apiv1.PathQuery) error {
	query.request.SortField = storage.PathQuerySortPath
	if body.Sort != nil {
		field, key, err := sortFromWire("sort", *body.Sort)
		if err != nil {
			return err
		}
		query.request.SortField, query.request.SortKey = field, key
	}
	if body.Direction != nil {
		if !body.Direction.Valid() {
			return invalidQueryMember("direction", fmt.Sprintf(`"%s" is not a direction`, *body.Direction))
		}
		query.request.Filter.Descending = *body.Direction == apiv1.DirectionDesc
	}

	if body.ItemAttributes != nil {
		keys := *body.ItemAttributes
		if len(keys) > maxProjectedKeys {
			return invalidQueryMember("item_attributes", fmt.Sprintf("item_attributes names at most %d keys", maxProjectedKeys))
		}
		if err := checkReadKeys("item_attributes", keys); err != nil {
			return err
		}
		query.itemAttributes = make(map[string]bool, len(keys))
		for _, key := range keys {
			query.itemAttributes[key] = true
		}
	}

	limit, err := pageLimit("limit", body.Limit)
	query.request.Limit = limit
	return err
}

func (query *pathQuery) readGroups(body apiv1.PathQuery) error {
	query.groupSort = explore.GroupSortShownBytes
	if body.GroupSort != nil {
		sort, known := groupSorts[*body.GroupSort]
		if !known {
			return invalidQueryMember("group_sort", fmt.Sprintf(`"%s" is not a group sort`, *body.GroupSort))
		}
		query.groupSort = sort
	}
	limit, err := pageLimit("group_limit", body.GroupLimit)
	if err != nil {
		return err
	}
	query.groupLimit = limit
	if body.GroupBy == nil {
		switch {
		case body.GroupAttributes != nil && !query.request.Summary:
			return invalidQueryMember("group_attributes", "group_attributes goes with group_by or summary")
		case body.GroupFigures != nil && !query.request.Summary:
			return invalidQueryMember("group_figures", "group_figures goes with group_by or summary")
		case body.GroupColumns != nil:
			return invalidQueryMember("group_columns", "group_columns goes with group_by")
		}
	}
	if err := query.readGroupFigures(body); err != nil {
		return err
	}
	if body.GroupBy == nil {
		return nil
	}

	keys := *body.GroupBy
	if len(keys) == 0 || len(keys) > maxGroupKeys {
		return invalidQueryMember("group_by", fmt.Sprintf("group_by names 1 to %d keys", maxGroupKeys))
	}
	if err := checkReadKeys("group_by", keys); err != nil {
		return err
	}
	query.groupKeys = keys
	query.request.GroupKeys = keys
	if body.GroupUnfilteredKeys != nil && *body.GroupUnfilteredKeys {
		query.request.GroupUnfilteredKeys = keys
	}

	return query.readGroupColumns(body.GroupColumns, keys)
}

// readGroupFigures reads which attributes and which figures each group
// adds up.
func (query *pathQuery) readGroupFigures(body apiv1.PathQuery) error {
	if body.GroupAttributes != nil {
		keys := *body.GroupAttributes
		if len(keys) == 0 || len(keys) > maxGroupAttributes {
			return invalidQueryMember("group_attributes", fmt.Sprintf("group_attributes names 1 to %d keys", maxGroupAttributes))
		}
		if err := checkReadKeys("group_attributes", keys); err != nil {
			return err
		}
		query.request.GroupAttributes = keys
	}
	if figures := body.GroupFigures; figures != nil {
		if !figures.Valid() {
			return invalidQueryMember("group_figures", fmt.Sprintf(`"%s" is not all or record`, *figures))
		}
		query.request.GroupRecordOnly = *figures == apiv1.PathQueryGroupFiguresRecord
	}

	return nil
}

// readGroupColumns reads the key each value of the other group is grouped
// by again, given the keys of group_by.
func (query *pathQuery) readGroupColumns(column *string, keys []string) error {
	if column == nil {
		return nil
	}
	if err := storage.CheckReadKey(*column); err != nil {
		return err
	}
	// The key of the rows is the one other key; the key of the columns
	// may be named too, for the totals of the columns. A hidden key of
	// the columns is never unfiltered, so it reads no other paths.
	others := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return key == *column })
	if len(others) != 1 {
		return invalidQueryMember("group_columns", "group_columns goes with group_by naming one other key, and that key itself at most")
	}
	query.columnKey = *column
	if !slices.Contains(keys, *column) {
		query.request.GroupKeys = append(slices.Clip(keys), *column)
	}

	return nil
}

// pathFilter is a filter as the record reads it: effectiveTags apart,
// since the record applies them after the rest. readsNow is set when its
// query reads the time now, and matchesNothing when its conditions cannot
// all hold.
type pathFilter struct {
	filter         storage.PathFilter
	effectiveTags  map[string][]string
	readsNow       bool
	matchesNothing bool
}

func filterFromWire(wire apiv1.PathFilter, now time.Time) (pathFilter, error) {
	var result pathFilter
	if err := result.readPlace(wire); err != nil {
		return pathFilter{}, err
	}
	if err := result.readQuery(wire, now); err != nil {
		return pathFilter{}, err
	}

	return result, nil
}

// readPlace reads which storages and which paths in them match, and
// whether Varve's own paths and the automatic registrations are left
// out: they are, unless the filter names storages or a machine's path,
// or asks for them (include_varve, and a query that reads automatic,
// readQuery).
func (result *pathFilter) readPlace(wire apiv1.PathFilter) error {
	if wire.StorageIds != nil {
		ids, err := storageIDs(*wire.StorageIds)
		if err != nil {
			return err
		}
		result.filter.StorageIDs = ids
	}
	if wire.UnderPath != nil {
		ancestor := *wire.UnderPath
		if len(result.filter.StorageIDs) > 1 {
			return invalidQueryMember("filter.under_path", "under_path needs at most one entry in storage_ids")
		}
		if len(result.filter.StorageIDs) == 1 && !storagepath.Valid(result.filter.StorageIDs[0], ancestor) {
			return invalidPath(ancestor)
		}
		result.filter.Ancestor = &ancestor
	}
	if wire.StrictlyUnder != nil && *wire.StrictlyUnder {
		if wire.UnderPath == nil {
			return invalidQueryMember("filter.strictly_under", "strictly_under needs under_path")
		}
		result.filter.StrictlyUnder = true
	}
	if wire.Machine != nil {
		if wire.StorageIds != nil || wire.UnderPath != nil {
			return invalidQueryMember("filter.machine", "machine cannot be combined with storage_ids or under_path")
		}
		scope, err := machineScope(*wire.Machine)
		if err != nil {
			return err
		}
		result.filter.Machine = &scope
	}

	namesPlace := wire.StorageIds != nil || (wire.Machine != nil && wire.Machine.Path != nil)
	result.filter.LeaveOutOwn = !namesPlace && (wire.IncludeVarve == nil || !*wire.IncludeVarve)
	result.filter.LeaveOutAutomatic = wire.IncludeAutomatic == nil || !*wire.IncludeAutomatic
	return nil
}

func storageIDs(raw []apiv1.StorageID) ([]extid.StorageID, error) {
	if len(raw) == 0 {
		return nil, invalidQueryMember("filter.storage_ids", "storage_ids names at least one storage")
	}

	ids := make([]extid.StorageID, 0, len(raw))
	seen := map[extid.StorageID]bool{}
	for _, value := range raw {
		id, err := extid.ParseStorageID(value)
		if err != nil {
			return nil, invalidQueryMember("filter.storage_ids", fmt.Sprintf(`"%s" is not a Filesystem or Bucket ID`, value))
		}
		if seen[id] {
			return nil, invalidQueryMember("filter.storage_ids", fmt.Sprintf(`"%s" is named twice`, value))
		}
		seen[id] = true
		ids = append(ids, id)
	}

	return ids, nil
}

func machineScope(wire apiv1.MachineScope) (storage.MachineScope, error) {
	id, err := extid.ParseMachineID(wire.ID)
	if err != nil {
		return storage.MachineScope{}, invalidQueryMember("filter.machine.id", fmt.Sprintf(`"%s" is not a machine ID`, wire.ID))
	}

	scope := storage.MachineScope{ID: id, Path: "/"}
	if wire.Path != nil {
		scope.Path = *wire.Path
	}
	if !storagepath.ValidMachinePath(scope.Path) {
		return storage.MachineScope{}, invalidPath(scope.Path)
	}

	return scope, nil
}

// checkReadKeys checks keys a request reads by: each in the key grammar,
// none named twice.
func checkReadKeys(member string, keys []string) error {
	seen := map[string]bool{}
	for _, key := range keys {
		if err := storage.CheckReadKey(key); err != nil {
			return err
		}
		if seen[key] {
			return invalidQueryMember(member, fmt.Sprintf(`"%s" is named twice`, key))
		}
		seen[key] = true
	}

	return nil
}

// pageLimit is a limit as given, or the default, within the contract's
// bounds.
func pageLimit(member string, limit *int) (int, error) {
	if limit == nil {
		return defaultLimit, nil
	}
	if *limit < 1 || *limit > maxLimit {
		return 0, invalidQueryMember(member, fmt.Sprintf("%s is 1 to %d", member, maxLimit))
	}

	return *limit, nil
}

// invalidQueryMember is INVALID_REQUEST for the one query member at fault,
// named in details.field. Unlike invalidMember, message is the whole message.
func invalidQueryMember(member, message string) error {
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": member})
}

// queryFingerprint names what a cursor of this query is valid with: the
// whole request as checked but the cursor, its defaults filled in, so a
// page continues only the request that issued the page before. group_by,
// group_attributes and item_attributes name keys, whose order does not
// count.
func queryFingerprint(wire *apiv1.PathFilter, query pathQuery) string {
	var filter apiv1.PathFilter
	if wire != nil {
		filter = *wire
	}
	if filter.IncludeVarve == nil {
		filter.IncludeVarve = new(bool)
	}
	if filter.IncludeAutomatic == nil {
		filter.IncludeAutomatic = new(bool)
	}
	if filter.StrictlyUnder == nil {
		filter.StrictlyUnder = new(bool)
	}

	groupKeys := slices.Sorted(slices.Values(query.groupKeys))
	groupAttributes := slices.Sorted(slices.Values(query.request.GroupAttributes))
	// Absent, every attribute of an item; empty, none.
	var itemAttributes *[]string
	if query.itemAttributes != nil {
		itemAttributes = new(slices.Sorted(maps.Keys(query.itemAttributes)))
	}
	data, _ := json.Marshal(struct {
		Filter              apiv1.PathFilter           `json:"filter"`
		Sort                storage.PathQuerySortField `json:"sort"`
		SortKey             string                     `json:"sort_key,omitempty"`
		Descending          bool                       `json:"descending"`
		Limit               int                        `json:"limit"`
		Items               bool                       `json:"items"`
		ItemAttributes      *[]string                  `json:"item_attributes,omitempty"`
		Summary             bool                       `json:"summary,omitempty"`
		AttributeKeys       bool                       `json:"attribute_keys,omitempty"`
		IncludeFacets       bool                       `json:"include_facets,omitempty"`
		Facets              []string                   `json:"facets,omitempty"`
		FacetLimit          int                        `json:"facet_limit,omitempty"`
		GroupBy             []string                   `json:"group_by"`
		GroupSort           explore.GroupSort          `json:"group_sort"`
		GroupLimit          int                        `json:"group_limit"`
		GroupUnfilteredKeys bool                       `json:"group_unfiltered_keys,omitempty"`
		GroupAttributes     []string                   `json:"group_attributes,omitempty"`
		GroupRecordOnly     bool                       `json:"group_record_only,omitempty"`
		GroupColumns        string                     `json:"group_columns,omitempty"`
	}{filter, query.request.SortField, query.request.SortKey, query.request.Filter.Descending, query.request.Limit, query.items, itemAttributes, query.request.Summary, query.request.ListAttributeKeys,
		query.request.IncludeFacets, query.request.Facets, query.request.FacetLimit,
		groupKeys, query.groupSort, query.groupLimit, query.request.GroupUnfilteredKeys != nil, groupAttributes, query.request.GroupRecordOnly, query.columnKey})
	sum := sha256.Sum256(data)

	return base64.RawURLEncoding.EncodeToString(sum[:])
}
