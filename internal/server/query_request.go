// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// The bounds the contract puts on a query and a page.
const (
	defaultLimit   = 100
	maxLimit       = 1000
	maxGroupKeys   = 16
	maxTerms       = 32
	maxTermLength  = 256
	defaultSortKey = apiv1.PathSortPath
)

// pathQuery is a queryPaths request as the record reads it, with what the
// answer needs besides.
type pathQuery struct {
	request     storage.PathQuery
	items       bool
	terms       []string
	groupKeys   []string
	groupSort   storage.GroupSort
	groupLimit  int
	fingerprint string
}

// sortFields are the record's orderings of the contract's sorts.
var sortFields = map[apiv1.PathSort]storage.PathQuerySortField{
	apiv1.PathSortPath:           storage.PathQuerySortPath,
	apiv1.PathSortRegisteredAt:   storage.PathQuerySortRegisteredAt,
	apiv1.PathSortObservedAt:     storage.PathQuerySortObservedAt,
	apiv1.PathSortSizeBytes:      storage.PathQuerySortSizeBytes,
	apiv1.PathSortAllocatedBytes: storage.PathQuerySortAllocatedBytes,
	apiv1.PathSortShownBytes:     storage.PathQuerySortShownBytes,
	apiv1.PathSortFileCount:      storage.PathQuerySortFileCount,
	apiv1.PathSortLastModifiedAt: storage.PathQuerySortModifiedAt,
}

// observationStates are the record's refresh states of the contract's.
var observationStates = map[apiv1.PathFilterObservationStatus]storage.ObservedState{
	apiv1.PathFilterObservationStatusNever:     storage.ObservedNever,
	apiv1.PathFilterObservationStatusAbsent:    storage.ObservedAbsent,
	apiv1.PathFilterObservationStatusTruncated: storage.ObservedTruncated,
	apiv1.PathFilterObservationStatusFull:      storage.ObservedFull,
}

// pathQueryFromWire checks every member of a queryPaths body against the
// contract and returns it as the record reads it.
func pathQueryFromWire(body apiv1.PathQuery) (pathQuery, error) {
	query := pathQuery{request: storage.PathQuery{IncludeTags: true}}
	query.request.Filter.LeaveOutOwn = true
	if body.Filter != nil {
		filter, err := filterFromWire(*body.Filter)
		if err != nil {
			return pathQuery{}, err
		}
		query.request.Filter = filter.filter
		query.request.Tags = filter.effectiveTags
		query.terms = filter.filter.Terms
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

	query.fingerprint = queryFingerprint(body.Filter, query)
	if body.Cursor != nil {
		if err := query.readCursor(*body.Cursor); err != nil {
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
	if groups != (body.GroupBy != nil) {
		return invalidQueryMember("group_by", "group_by and groups in include go together")
	}

	return nil
}

func (query *pathQuery) readPage(body apiv1.PathQuery) error {
	sort := defaultSortKey
	if body.Sort != nil {
		sort = *body.Sort
	}
	field, known := sortFields[sort]
	if !known {
		return invalidQueryMember("sort", fmt.Sprintf(`"%s" is not a sort`, sort))
	}
	if body.Sort == nil && len(query.terms) > 0 {
		field = storage.PathQuerySortStorageSlug
	}
	query.request.SortField = field
	if body.Direction != nil {
		if !body.Direction.Valid() {
			return invalidQueryMember("direction", fmt.Sprintf(`"%s" is not a direction`, *body.Direction))
		}
		query.request.Filter.Descending = *body.Direction == apiv1.DirectionDesc
	}

	limit, err := pageLimit("limit", body.Limit)
	query.request.Limit = limit
	return err
}

func (query *pathQuery) readGroups(body apiv1.PathQuery) error {
	query.groupSort = storage.GroupSortShownBytes
	if body.GroupSort != nil {
		if !body.GroupSort.Valid() {
			return invalidQueryMember("group_sort", fmt.Sprintf(`"%s" is not a group sort`, *body.GroupSort))
		}
		query.groupSort = storage.GroupSort(*body.GroupSort)
	}
	limit, err := pageLimit("group_limit", body.GroupLimit)
	if err != nil {
		return err
	}
	query.groupLimit = limit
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
	query.request.GroupUnfilteredKeys = body.GroupUnfilteredKeys != nil && *body.GroupUnfilteredKeys

	return nil
}

// pathFilter is a filter as the record reads it: effectiveTags apart,
// since the record applies them after the rest.
type pathFilter struct {
	filter        storage.PathFilter
	effectiveTags map[string][]string
}

func filterFromWire(wire apiv1.PathFilter) (pathFilter, error) {
	var result pathFilter
	if err := result.readPlace(wire); err != nil {
		return pathFilter{}, err
	}
	if err := result.readText(wire); err != nil {
		return pathFilter{}, err
	}
	if err := result.readTags(wire); err != nil {
		return pathFilter{}, err
	}
	if err := result.readObservation(wire); err != nil {
		return pathFilter{}, err
	}

	result.filter.RegisteredAt = timeRange(wire.RegisteredAt)
	return result, nil
}

// readPlace reads which storages and which paths in them match, and
// whether Varve's own paths are left out: they are, unless the filter
// names storages or a machine's path, or asks for them.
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

// readText reads the search terms. A term is taken literally; one that
// holds U+0000 can be found in nothing the record holds, so it matches
// nothing rather than being cut short where the database reads it.
func (result *pathFilter) readText(wire apiv1.PathFilter) error {
	if wire.Terms == nil {
		return nil
	}

	terms := *wire.Terms
	if len(terms) == 0 || len(terms) > maxTerms {
		return invalidQueryMember("filter.terms", fmt.Sprintf("terms has 1 to %d terms", maxTerms))
	}
	for _, term := range terms {
		if term == "" || utf8.RuneCountInString(term) > maxTermLength || !utf8.ValidString(term) {
			return invalidQueryMember("filter.terms", fmt.Sprintf("a term is 1 to %d characters of UTF-8", maxTermLength))
		}
		if strings.ContainsRune(term, '\x00') {
			result.filter.MatchNoStorage = true
		}
	}
	result.filter.Terms = terms

	return nil
}

func (result *pathFilter) readTags(wire apiv1.PathFilter) error {
	if wire.EffectiveTags != nil {
		tags, err := tagFilter("filter.effective_tags", *wire.EffectiveTags)
		if err != nil {
			return err
		}
		result.effectiveTags = tags
	}
	if wire.Tags != nil {
		tags, err := tagFilter("filter.tags", *wire.Tags)
		if err != nil {
			return err
		}
		result.filter.DirectTags = tags
	}
	if wire.MissingTags != nil {
		keys := *wire.MissingTags
		if len(keys) == 0 {
			return invalidQueryMember("filter.missing_tags", "missing_tags names at least one key")
		}
		if err := checkReadKeys("filter.missing_tags", keys); err != nil {
			return err
		}
		result.filter.TagsMissing = keys
	}

	return nil
}

// tagFilter checks a tag filter: each key in the key grammar, with at
// least one value, each a tag value. Values are matched as written.
func tagFilter(member string, wire apiv1.TagFilter) (map[string][]string, error) {
	filter := make(map[string][]string, len(wire))
	for key, values := range wire {
		if err := storage.CheckReadKey(key); err != nil {
			return nil, err
		}
		if len(values) == 0 {
			return nil, invalidQueryMember(member, fmt.Sprintf(`"%s" lists no value`, key))
		}
		for _, value := range values {
			if value == "" || strings.ContainsRune(value, '\x00') {
				return nil, invalidQueryMember(member, fmt.Sprintf(`a value of "%s" is empty or holds U+0000`, key))
			}
		}
		filter[key] = values
	}

	return filter, nil
}

func (result *pathFilter) readObservation(wire apiv1.PathFilter) error {
	if wire.ObservationStatus != nil {
		statuses := *wire.ObservationStatus
		if len(statuses) == 0 {
			return invalidQueryMember("filter.observation_status", "observation_status names at least one status")
		}
		seen := map[apiv1.PathFilterObservationStatus]bool{}
		for _, status := range statuses {
			state, known := observationStates[status]
			if !known || seen[status] {
				return invalidQueryMember("filter.observation_status", fmt.Sprintf(`"%s" is not a status, or is named twice`, status))
			}
			seen[status] = true
			result.filter.Observed = append(result.filter.Observed, state)
		}
	}
	if size := wire.SizeBytes; size != nil {
		if (size.Gte != nil && *size.Gte < 0) || (size.Lt != nil && *size.Lt < 0) {
			return invalidQueryMember("filter.size_bytes", "a size is not negative")
		}
		result.filter.SizeBytes = storage.ByteRange{GTE: size.Gte, LT: size.Lt, Given: true}
	}
	if size := wire.AllocatedBytes; size != nil {
		if (size.Gte != nil && *size.Gte < 0) || (size.Lt != nil && *size.Lt < 0) {
			return invalidQueryMember("filter.allocated_bytes", "a size is not negative")
		}
		result.filter.AllocatedBytes = storage.ByteRange{GTE: size.Gte, LT: size.Lt, Given: true}
	}
	if size := wire.ShownBytes; size != nil {
		if (size.Gte != nil && *size.Gte < 0) || (size.Lt != nil && *size.Lt < 0) {
			return invalidQueryMember("filter.shown_bytes", "a size is not negative")
		}
		result.filter.ShownBytes = storage.ByteRange{GTE: size.Gte, LT: size.Lt, Given: true}
	}
	result.filter.ObservedAt = timeRange(wire.ObservedAt)
	result.filter.ModifiedAt = timeRange(wire.LastModifiedAt)

	return nil
}

func timeRange(wire *apiv1.TimeRange) storage.TimeRange {
	if wire == nil {
		return storage.TimeRange{}
	}

	instant := func(at *apiv1.Timestamp) *time.Time {
		if at == nil {
			return nil
		}
		value := at.Time
		return &value
	}
	return storage.TimeRange{GTE: instant(wire.Gte), LT: instant(wire.Lt), Given: true}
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
// page continues only the request that issued the page before. The groups
// are keyed by name, so the order of group_by does not count.
func queryFingerprint(wire *apiv1.PathFilter, query pathQuery) string {
	var filter apiv1.PathFilter
	if wire != nil {
		filter = *wire
	}
	if filter.IncludeVarve == nil {
		filter.IncludeVarve = new(bool)
	}

	groupKeys := slices.Sorted(slices.Values(query.groupKeys))
	data, _ := json.Marshal(struct {
		Filter              apiv1.PathFilter           `json:"filter"`
		Sort                storage.PathQuerySortField `json:"sort"`
		Descending          bool                       `json:"descending"`
		Limit               int                        `json:"limit"`
		Items               bool                       `json:"items"`
		GroupBy             []string                   `json:"group_by"`
		GroupSort           storage.GroupSort          `json:"group_sort"`
		GroupLimit          int                        `json:"group_limit"`
		GroupUnfilteredKeys bool                       `json:"group_unfiltered_keys,omitempty"`
	}{filter, query.request.SortField, query.request.Filter.Descending, query.request.Limit, query.items, groupKeys, query.groupSort, query.groupLimit, query.request.GroupUnfilteredKeys})
	sum := sha256.Sum256(data)

	return base64.RawURLEncoding.EncodeToString(sum[:])
}
