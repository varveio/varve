// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// QueryPaths filters effective tags, counts, seeks, pages, and enriches one
// storage query from a single SQLite read snapshot.
func (store *Store) QueryPaths(ctx context.Context, request storage.PathQuery) (storage.PathQueryResult, error) {
	empty := storage.PathQueryResult{Records: []storage.PathRecord{}, Tags: map[string][]storage.TagRecord{}}
	// A machine scope is checked before any shortcut, so an unknown machine
	// is reported whatever else the filter says.
	if request.Filter.MatchNoStorage && request.Filter.Machine == nil {
		return empty, nil
	}

	// ReadOnly prevents the driver's immediate-lock option from turning this
	// snapshot query into a write transaction that blocks concurrent writers.
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.PathQueryResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	// Text terms cannot match past an embedded NUL, so they share search's guard.
	if len(request.Filter.Terms) > 0 {
		if err := guardSearchableText(ctx, sqlcgen.New(tx)); err != nil {
			return storage.PathQueryResult{}, err
		}
	}

	resources, err := selectedStorages(ctx, tx, request.Filter)
	if err != nil {
		return storage.PathQueryResult{}, err
	}
	if request.Filter.MatchNoStorage {
		return empty, nil
	}

	result := storage.PathQueryResult{
		Records: []storage.PathRecord{},
		Tags:    map[string][]storage.TagRecord{},
	}
	grouped := len(request.GroupKeys) > 0 || request.Summary
	var groupMatched []pathPair
	if grouped {
		err = selectGroupMembers(ctx, tx, resources, request, store.listingHome, &result)
		if err != nil {
			return storage.PathQueryResult{}, err
		}
		groupMatched = groupMatches(resources, result)
	}

	var page pathSelection
	if !request.SkipItems {
		// The group members are every row the query matches, in path
		// order, so a page in that order is read from them rather than
		// matched again.
		if grouped && matchesInGo(request) && !keyedSort(request.SortField) {
			page = pageOfMatches(resources, groupMatched, request)
		} else {
			page, err = selectPage(ctx, tx, resources, request, grouped)
		}
		if err != nil {
			return storage.PathQueryResult{}, err
		}

		pageRecords, err := refetchPathRecords(ctx, tx, page.Pairs)
		if err != nil {
			return storage.PathQueryResult{}, err
		}
		result.Records = make([]storage.PathRecord, len(pageRecords))
		result.Total = page.Total
		result.HasMore = page.HasMore
		result.LastKey = page.LastKey
		if page.HasMore && len(pageRecords) > 0 {
			result.LastRegistration = pageRecords[len(pageRecords)-1].Key
		}
		result.StorageSlugs = make(map[string]*string)
		for index, pageRecord := range pageRecords {
			result.Records[index] = pageRecord.Record
			result.StorageSlugs[pageRecord.Record.StorageID.String()] = pageRecord.StorageSlug
		}
		if request.IncludeTags {
			result.Tags, err = pageAncestorTags(ctx, tx, pageRecords)
			if err != nil {
				return storage.PathQueryResult{}, err
			}
		}
	}

	if request.ListAttributeKeys {
		// The matching rows are read once: they are the group members, or
		// the rows the page's scan kept, or else they are read here.
		matched := page.Matched
		switch {
		case grouped:
			matched = groupMatched
		case matched == nil:
			matched = []pathPair{}
			err := forEachMatch(ctx, tx, resources, request, nil, func(resource selectedStorage, path string, _ *storageTags) error {
				matched = append(matched, pathPair{StoragePK: resource.StoragePK, Path: path})
				return nil
			})
			if err != nil {
				return storage.PathQueryResult{}, err
			}
			if request.SkipItems {
				result.Total = int64(len(matched))
			}
		}
		if err := countAttributeKeys(ctx, tx, matched, &result); err != nil {
			return storage.PathQueryResult{}, err
		}
	}

	// A grouped query counted the automatic registrations it left out as
	// it read its members (drainGroupMembers).
	if request.Filter.LeaveOutAutomatic && !grouped {
		result.OmittedAutomatic, err = countOmittedAutomatic(ctx, tx, resources, request)
		if err != nil {
			return storage.PathQueryResult{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return storage.PathQueryResult{}, classify(err)
	}

	return result, nil
}

// countOmittedAutomatic counts the automatic registrations the request's
// filter would match if it did not leave them out.
func countOmittedAutomatic(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (int64, error) {
	// A filter that asks for manual registrations alone leaves none out.
	if needsOwnMetadata(request.Filter) || request.Filter.Automatic != nil && !*request.Filter.Automatic {
		return 0, nil
	}
	// Only a Bucket has automatic registrations (PublishFigures).
	buckets := slices.DeleteFunc(slices.Clone(resources), func(resource selectedStorage) bool { return resource.ID.Type != extid.Bucket })
	if len(buckets) == 0 {
		return 0, nil
	}
	automatic := true
	request.Filter.LeaveOutAutomatic = false
	request.Filter.Automatic = &automatic
	var count int64
	err := forEachMatch(ctx, tx, buckets, request, nil, func(selectedStorage, string, *storageTags) error {
		count++
		return nil
	})
	return count, err
}

// needsOwnMetadata reports whether every row the filter matches carries a
// tag or an attribute set on the path itself, under a key outside
// storage.ReservedKeyPrefix. No automatic registration carries one:
// writing one makes the registration manual (the promotion triggers of
// migration 00004). Such a filter matches no automatic registration, so
// countOmittedAutomatic need not read the storage a second time.
func needsOwnMetadata(filter storage.PathFilter) bool {
	for key := range filter.DirectTags {
		if !strings.HasPrefix(key, storage.ReservedKeyPrefix) {
			return true
		}
	}
	if filter.Condition == nil {
		return false
	}
	terms, _ := filter.Condition.AttributeConjuncts()
	for _, term := range terms {
		if !strings.HasPrefix(term.Key, storage.ReservedKeyPrefix) {
			return true
		}
	}

	return false
}

// selectedStorage is one storage resource a query reads. Scope, when set,
// is the subtrees of its rows a machine scope covers and replaces the
// filter's path for this resource. Own are the folders whose subtrees the
// query leaves out as Varve's own paths.
type selectedStorage struct {
	StoragePK int64
	ID        extid.StorageID
	Scope     []storagepath.Subtree
	Own       []string
	// spans, when set, are the runs of the path order whose rows meet
	// the request's effective and missing tags, written as a condition.
	spans []tagInterval
	// tags are the tags read for the request's keys, when read before.
	tags *storageTags
}

// scopePath is the one subtree this resource's rows are filtered to, nil for
// all of them. A machine scope of several subtrees, or with exclusions,
// gives nil: the rows are then filtered by appendScopeConditions, and only
// reading tags uses this.
func (resource selectedStorage) scopePath(filter storage.PathFilter) *string {
	if ancestor := filter.Ancestor; ancestor != nil {
		// A Bucket's leading characters are a subtree for reading tags only
		// when they end at a delimiter; an empty Bucket ancestor scopes all
		// rows (nil).
		if *ancestor == "" && resource.ID.Type == extid.Bucket || storagepath.IsBucketObject(resource.ID.Type, *ancestor) {
			return nil
		}
		return ancestor
	}
	if resource.Scope == nil {
		return filter.Path
	}
	if len(resource.Scope) == 1 && len(resource.Scope[0].Excluding) == 0 {
		return &resource.Scope[0].Path
	}

	return nil
}

func selectedStorages(ctx context.Context, tx *sql.Tx, filter storage.PathFilter) (_ []selectedStorage, err error) {
	var result []selectedStorage
	if filter.Machine != nil {
		result, err = machineScopeStorages(ctx, tx, *filter.Machine)
	} else {
		result, err = requestedStorages(ctx, tx, filter.StorageIDs)
	}
	if err != nil {
		return nil, err
	}
	if filter.Ancestor != nil {
		kept := result[:0]
		for _, resource := range result {
			if storagepath.Valid(resource.ID, *filter.Ancestor) {
				kept = append(kept, resource)
			}
		}
		result = kept
	}
	if filter.LeaveOutOwn {
		result, err = leaveOutOwn(ctx, sqlcgen.New(tx), result)
		if err != nil {
			return nil, err
		}
	}

	sort.Slice(result, func(left, right int) bool {
		comparison := compareStorageID(result[left].ID, result[right].ID)
		if filter.Descending {
			return comparison > 0
		}
		return comparison < 0
	})

	return result, nil
}

// requestedStorages lists every Filesystem and Bucket, or only those
// requested when any are.
func requestedStorages(ctx context.Context, tx *sql.Tx, ids []extid.StorageID) (_ []selectedStorage, err error) {
	requested := map[extid.StorageID]struct{}{}
	for _, id := range ids {
		requested[id] = struct{}{}
	}

	rows, err := sqlcgen.New(tx).ListStorageResources(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := []selectedStorage{}
	for _, row := range rows {
		resource := selectedStorage{StoragePK: row.StoragePk}
		resource.ID, err = storage.StorageIDOfKind(row.ResourceKind, row.StorageID)
		if err != nil {
			return nil, err
		}
		if len(requested) > 0 {
			if _, selected := requested[resource.ID]; !selected {
				continue
			}
		}
		result = append(result, resource)
	}

	return result, nil
}

// machineScopeStorages expands a machine scope in the query's snapshot to
// the machine's Filesystems it covers, each with the subtree it covers.
func machineScopeStorages(ctx context.Context, tx *sql.Tx, scope storage.MachineScope) ([]selectedStorage, error) {
	queries := sqlcgen.New(tx)
	if _, err := machineByID(ctx, queries, scope.ID.Payload[:]); err != nil {
		return nil, err
	}

	rows, err := queries.ListMachineScopeFilesystems(ctx, scope.ID.Payload[:])
	if err != nil {
		return nil, classify(err)
	}

	own, err := isRecordMachine(ctx, queries, scope.ID.Payload)
	if err != nil {
		return nil, err
	}

	filesystems := make([]storagepath.MachineFilesystem, len(rows))
	for index, row := range rows {
		group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
		if err != nil {
			return nil, err
		}
		filesystems[index] = storage.MachineFilesystemFromLocator(row.CurrentLocator, own, group)
	}

	result := []selectedStorage{}
	for index, subtrees := range storagepath.NewMachine(filesystems).Scope(scope.Path) {
		id, err := storage.StorageIDOfKind("filesystem", rows[index].StorageID)
		if err != nil {
			return nil, err
		}
		result = append(result, selectedStorage{StoragePK: rows[index].StoragePk, ID: id, Scope: subtrees})
	}

	return result, nil
}

type pathPair struct {
	StoragePK int64
	Path      string
}

type pathSelection struct {
	Pairs   []pathPair
	Total   int64
	HasMore bool
	LastKey storage.PathQuerySortKey
	// Matched is every row the query matches, non-nil when the page was
	// asked to keep them for the attribute keys.
	Matched []pathPair
}

// keyedSort reports whether a sort orders by a key, not by path.
func keyedSort(field storage.PathQuerySortField) bool {
	return isValueSort(field) || field == storage.PathQuerySortTag
}

// pageOfMatches pages the rows a query matches, given storage by storage
// in path order, as a page in path order reads them.
func pageOfMatches(resources []selectedStorage, matched []pathPair, request storage.PathQuery) pathSelection {
	byPK := make(map[int64]selectedStorage, len(resources))
	for _, resource := range resources {
		byPK[resource.StoragePK] = resource
	}
	request.ListAttributeKeys = false
	scan := filteredPathScan{Request: request}
	for start := 0; start < len(matched); {
		end := start + 1
		for end < len(matched) && matched[end].StoragePK == matched[start].StoragePK {
			end++
		}
		rows := matched[start:end]
		for index := range rows {
			if request.Filter.Descending {
				index = len(rows) - 1 - index
			}
			scan.consider(byPK[rows[index].StoragePK], rows[index].Path)
		}
		start = end
	}

	return scan.Selection
}

// selectPage pages the rows the query matches. When the query lists
// attribute keys and has no group members to count them from, a page
// that reads every match in Go keeps them in Matched.
func selectPage(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, grouped bool) (pathSelection, error) {
	request.ListAttributeKeys = request.ListAttributeKeys && !grouped
	var extraKeys []string
	if request.SortField == storage.PathQuerySortTag {
		extraKeys = append(extraKeys, request.SortKey)
	}
	resources, request, err := tagsInSQL(ctx, tx, resources, request, extraKeys...)
	if err != nil {
		return pathSelection{}, err
	}

	switch {
	case request.SortField == storage.PathQuerySortTag:
		return selectPathsByTagSort(ctx, tx, resources, request)
	case isValueSort(request.SortField):
		return selectPathsBySortKey(ctx, tx, resources, request)
	case !matchesInGo(request) && !request.ListAttributeKeys:
		return selectSQLMatchedPaths(ctx, tx, resources, request)
	default:
		return selectFilteredPaths(ctx, tx, resources, request)
	}
}

const sizeSortExpression = `CASE
    WHEN kind IN ('directory', 'prefix', 'object_and_prefix') THEN coalesce(subtree_allocated_bytes, subtree_size_bytes)
    WHEN kind IN ('file', 'object') THEN coalesce(entry_allocated_bytes, entry_size_bytes)
  END`

// selectSQLMatchedPaths pages the rows a query matches when SQL checks
// every condition, so it counts them and seeks the page in SQL.
func selectSQLMatchedPaths(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery) (pathSelection, error) {
	var result pathSelection
	for _, resource := range resources {
		count, err := countCandidatePaths(ctx, tx, resource, request.Filter)
		if err != nil {
			return pathSelection{}, err
		}
		result.Total += count
	}

	for _, resource := range resources {
		relation := resourceCursorRelation(resource, request.AfterStorage)
		beforeCursor := request.AfterStorage != nil && (!request.Filter.Descending && relation < 0 || request.Filter.Descending && relation > 0)
		if beforeCursor || result.HasMore {
			continue
		}

		remaining := request.Limit - len(result.Pairs)
		queryLimit := remaining + 1
		if queryLimit < 1 {
			queryLimit = 1
		}
		paths, err := candidatePagePaths(ctx, tx, resource, request, relation == 0, queryLimit)
		if err != nil {
			return pathSelection{}, err
		}
		if len(paths) > remaining {
			paths = paths[:remaining]
			result.HasMore = true
		}
		for _, path := range paths {
			result.Pairs = append(result.Pairs, pathPair{StoragePK: resource.StoragePK, Path: path})
		}
	}

	return result, nil
}

func countCandidatePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter) (int64, error) {
	// sqlc cannot express the dynamically composed candidate filter clauses.
	var statement strings.Builder
	statement.WriteString("SELECT count(*) FROM paths WHERE storage_pk = ?")
	arguments := []any{resource.StoragePK}
	appendCandidateConditions(&statement, &arguments, resource, filter)

	var count int64
	if err := tx.QueryRowContext(ctx, statement.String(), arguments...).Scan(&count); err != nil {
		return 0, classify(err)
	}

	return count, nil
}

func candidatePagePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, request storage.PathQuery, sameStorageAsCursor bool, limit int) (_ []string, err error) {
	// sqlc cannot express the dynamically composed filter, sort, and cursor clauses.
	var statement strings.Builder
	statement.WriteString("SELECT path FROM paths WHERE storage_pk = ?")
	arguments := []any{resource.StoragePK}
	appendCandidateConditions(&statement, &arguments, resource, request.Filter)
	if sameStorageAsCursor {
		operator := ">"
		if request.Filter.Descending {
			operator = "<"
		}
		statement.WriteString(" AND path COLLATE BINARY " + operator + " ?")
		arguments = append(arguments, request.AfterPath)
	}
	appendPathOrder(&statement, request.Filter.Descending)
	statement.WriteString(" LIMIT ?")
	arguments = append(arguments, limit)

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, classify(err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return paths, nil
}

func resourceCursorRelation(resource selectedStorage, after *extid.StorageID) int {
	if after == nil {
		return 1
	}

	return compareStorageID(resource.ID, *after)
}

var observedStateConditions = map[storage.ObservedState]string{
	storage.ObservedNever:     "paths.kind IS NULL",
	storage.ObservedAbsent:    "paths.kind = 'absent'",
	storage.ObservedTruncated: "paths.coverage = 'truncated'",
	storage.ObservedFull:      "(paths.kind <> 'absent' AND paths.coverage = 'full')",
}
