// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// sizeBytesExpression is a row's sum of lengths: the entry's for a file or
// object, the subtree's for any other kind, null without one.
const sizeBytesExpression = `CASE
    WHEN kind IN ('file', 'object') THEN entry_size_bytes
    WHEN kind IN ('directory', 'prefix', 'object_and_prefix') THEN subtree_size_bytes
  END`

// allocatedBytesExpression is a row's space on disk: the entry's for a
// Filesystem's file, the subtree's for its folder, and null for a Bucket's
// object or key prefix, which takes none.
const allocatedBytesExpression = `CASE
    WHEN kind = 'file' THEN entry_allocated_bytes
    WHEN kind = 'directory' THEN subtree_allocated_bytes
  END`

// shownBytesExpression is the figure a row is shown by, which the wire's
// shown_bytes sorts and filters by: the space on disk of a Filesystem's
// file or folder, and the length of a Bucket's object or key prefix; null
// without one. The kind tells the storage's kind apart.
const shownBytesExpression = `CASE
    WHEN kind = 'file' THEN entry_allocated_bytes
    WHEN kind = 'directory' THEN subtree_allocated_bytes
    WHEN kind = 'object' THEN entry_size_bytes
    WHEN kind IN ('prefix', 'object_and_prefix') THEN subtree_size_bytes
  END`

// appendByteRange uses a fixed column expression and binds the range's bounds.
func appendByteRange(statement *strings.Builder, arguments *[]any, expression string, bounds storage.ByteRange) {
	if bounds.Given && bounds.GTE == nil && bounds.LT == nil {
		statement.WriteString(" AND " + expression + " IS NOT NULL")
	}
	if bounds.GTE != nil {
		statement.WriteString(" AND " + expression + " >= ?")
		*arguments = append(*arguments, *bounds.GTE)
	}
	if bounds.LT != nil {
		statement.WriteString(" AND " + expression + " < ?")
		*arguments = append(*arguments, *bounds.LT)
	}
}

// fileCountExpression is 1 for a file or object and the subtree's file
// count for any other kind, null without one.
const fileCountExpression = `CASE
    WHEN kind IN ('file', 'object') THEN 1
    WHEN kind IN ('directory', 'prefix', 'object_and_prefix') THEN subtree_file_count
  END`

// appendFilterAncestor keeps the rows at or under the filter's ancestor,
// or only those under it when the filter is strictly under it. A Bucket
// ancestor named without its trailing / names that prefix too, as it does
// at or under it, so strictly under it leaves out both.
func appendFilterAncestor(statement *strings.Builder, arguments *[]any, resourceType extid.Type, filter storage.PathFilter) {
	if filter.Ancestor == nil {
		return
	}
	ancestor := *filter.Ancestor
	appendAncestorCondition(statement, arguments, resourceType, ancestor)
	if !filter.StrictlyUnder {
		return
	}
	statement.WriteString(" AND path COLLATE BINARY <> ?")
	*arguments = append(*arguments, ancestor)
	if resourceType == extid.Bucket && ancestor != "" && !strings.HasSuffix(ancestor, "/") {
		statement.WriteString(" AND path COLLATE BINARY <> ?")
		*arguments = append(*arguments, ancestor+"/")
	}
}

// appendAncestorCondition keeps the rows at or under ancestor by whole
// components, as storage.AtOrUnder does, compared as bytes so that no
// character of the path is read as a pattern. A Bucket ancestor that ends
// in / keeps every key that begins with it.
func appendAncestorCondition(statement *strings.Builder, arguments *[]any, resourceType extid.Type, ancestor string) {
	if ancestor == "" {
		return
	}
	if resourceType == extid.Filesystem || !strings.HasSuffix(ancestor, "/") {
		statement.WriteString(" AND " + filesystemSubtreeCondition)
		*arguments = append(*arguments, ancestor, ancestor, ancestor)
		return
	}

	statement.WriteString(" AND path COLLATE BINARY >= ?")
	*arguments = append(*arguments, ancestor)
	if upper, bounded := keyPrefixUpper(ancestor); bounded {
		statement.WriteString(" AND path COLLATE BINARY < ?")
		*arguments = append(*arguments, upper)
	}
}

// keyPrefixUpper is the least string greater than every string that begins
// with prefix, comparing bytes; there is none when every byte is 0xff.
func keyPrefixUpper(prefix string) (string, bool) {
	upper := []byte(prefix)
	for len(upper) > 0 && upper[len(upper)-1] == 0xff {
		upper = upper[:len(upper)-1]
	}
	if len(upper) == 0 {
		return "", false
	}
	upper[len(upper)-1]++

	return string(upper), true
}

// ownFolders are, by storage, the folders that hold a row Varve tagged with
// storage.OwnContentsTag: Varve's home, whose subtree is its own paths. A
// home at the root of a Filesystem is "".
func ownFolders(ctx context.Context, queries *sqlcgen.Queries) (map[int64][]string, error) {
	rows, err := queries.ListOwnContentsRows(ctx, storage.OwnContentsTag)
	if err != nil {
		return nil, classify(err)
	}

	folders := map[int64][]string{}
	for _, row := range rows {
		if row.Path == "" {
			continue
		}
		home := ""
		if slash := strings.LastIndexByte(row.Path, '/'); slash >= 0 {
			home = row.Path[:slash]
		}
		folders[row.StoragePk] = append(folders[row.StoragePk], home)
	}

	return folders, nil
}

// leaveOutOwn gives each resource the folders a query leaves out as
// Varve's own, and drops a resource whose root is one.
func leaveOutOwn(ctx context.Context, queries *sqlcgen.Queries, resources []selectedStorage) ([]selectedStorage, error) {
	folders, err := ownFolders(ctx, queries)
	if err != nil {
		return nil, err
	}

	kept := make([]selectedStorage, 0, len(resources))
	for _, resource := range resources {
		own := folders[resource.StoragePK]
		if slices.Contains(own, "") {
			continue
		}
		resource.Own = own
		kept = append(kept, resource)
	}

	return kept, nil
}

// selectGroupMembers reads every row the query matches, with its effective
// value of each group key, and which of their storages have an inventory
// in use, with its handle read in listingHome.
func selectGroupMembers(ctx context.Context, tx *sql.Tx, resources []selectedStorage, request storage.PathQuery, listingHome string, result *storage.PathQueryResult) error {
	candidateFilter, groupTags := groupCandidateFilters(request)
	loadFilter := loadedTagKeys(request, request.GroupKeys...)

	if len(request.GroupUnfilteredKeys) > 0 {
		result.GroupOnly = make(map[int]string)
	}
	for _, resource := range resources {
		direct, err := loadFilterTags(ctx, tx, resource, loadFilter, resource.scopePath(request.Filter))
		if err != nil {
			return err
		}
		rows, err := queryGroupCandidates(ctx, tx, resource, candidateFilter)
		if err != nil {
			return err
		}
		first := len(result.GroupMembers)
		err = drainGroupMembers(rows, resource, groupTags, request.Filter.Condition, request.GroupKeys, direct, result)
		if err != nil {
			return err
		}
		if err := loadGroupAttributes(ctx, tx, resource, request.GroupAttributes, result.GroupMembers[first:]); err != nil {
			return err
		}
	}
	if request.GroupRecordOnly {
		return nil
	}

	inUse, err := inventoryInUse(ctx, sqlcgen.New(tx), resources, result.GroupMembers, listingHome)
	result.InventoryInUse = inUse
	return err
}

// loadGroupAttributes gives each of one resource's members its values of
// keys, in their order, when keys names any: one read of the members'
// own attributes.
func loadGroupAttributes(ctx context.Context, tx *sql.Tx, resource selectedStorage, keys []string, members []storage.GroupMember) error {
	if len(keys) == 0 || len(members) == 0 {
		return nil
	}

	paths := make([]string, len(members))
	byPath := make(map[string]int, len(members))
	for at := range members {
		members[at].Attributes = make([]any, len(keys))
		paths[at] = members[at].Path
		byPath[members[at].Path] = at
	}
	rows, err := sqlcgen.New(tx).ListAttributesOfKeys(ctx, sqlcgen.ListAttributesOfKeysParams{Paths: jsonArgument(paths), StoragePk: resource.StoragePK, Keys: keys})
	if err != nil {
		return classify(err)
	}
	for _, row := range rows {
		var value any
		if err := json.Unmarshal([]byte(row.ValueJson), &value); err != nil {
			return fmt.Errorf("decode attribute %q of %q: %w", row.Key, row.Path, err)
		}
		members[byPath[row.Path]].Attributes[slices.Index(keys, row.Key)] = value
	}

	return nil
}

type groupTagFilter struct {
	effective effectiveTagFilter
	direct    effectiveTagFilter
	// unfiltered are the keys a member may fail alone and still count in
	// that key's group.
	unfiltered []string
}

// groupCandidateFilters keeps conditions on grouped keys available for
// counting even when SQL would otherwise discard the candidate. Effective
// and missing tags are always matched in Go.
func groupCandidateFilters(request storage.PathQuery) (storage.PathFilter, groupTagFilter) {
	candidate := request.Filter
	candidate.TagsMissing = nil
	group := groupTagFilter{effective: newEffectiveTagFilter(request.Tags).withMissing(request.Filter.TagsMissing), unfiltered: request.GroupUnfilteredKeys}
	if len(request.GroupUnfilteredKeys) == 0 {
		return candidate, group
	}

	groupedDirect := make(map[string][]string)
	candidate.DirectTags = maps.Clone(candidate.DirectTags)
	for _, key := range request.GroupUnfilteredKeys {
		if values, found := candidate.DirectTags[key]; found {
			groupedDirect[key] = values
			delete(candidate.DirectTags, key)
		}
	}
	group.direct = newEffectiveTagFilter(groupedDirect)

	return candidate, group
}

// drainGroupMembers has no transaction handle by design: it must exhaust
// and close the candidate cursor before the caller issues another
// statement.
func drainGroupMembers(rows groupCandidateRows, resource selectedStorage, filter groupTagFilter, condition storage.PathCondition, keys []string, direct directTagIndex, result *storage.PathQueryResult) (err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	// Each row is scanned into the same values, read before the next row.
	var columnValues candidateValues
	scan := newGroupCandidateScan(candidateColumns{condition}.destinations(&columnValues)...)
	for rows.Next() {
		candidate, err := scan.next(rows, resource.ID.Type)
		if err != nil {
			return err
		}
		only := ""
		if result.GroupOnly == nil {
			if !filter.effective.matches(resource.ID.Type, candidate.Path, direct) {
				continue
			}
		} else {
			var allowed bool
			if only, allowed = filter.match(resource.ID.Type, candidate.Path, direct); !allowed {
				continue
			}
		}
		if condition != nil {
			row, err := conditionRow(condition, resource.ID.Type, candidate.Path, direct, &columnValues)
			if err != nil {
				return err
			}
			var allowed bool
			if only, allowed = filter.admits(condition, row, only); !allowed {
				continue
			}
		}
		if only != "" {
			result.GroupOnly[len(result.GroupMembers)] = only
		}

		values := make([]*string, len(keys))
		for index, key := range keys {
			if value, found := effectiveTagValue(resource.ID.Type, candidate.Path, direct, key); found {
				values[index] = &value
			}
		}
		result.GroupMembers = append(result.GroupMembers, storage.GroupMember{
			StorageID:    resource.ID,
			Path:         candidate.Path,
			RegisteredAt: candidate.RegisteredAt,
			Observation:  candidate.Observation,
			Values:       values,
		})
	}

	return classify(rows.Err())
}

// match admits a row to every group if its filters all match, or
// to just the group whose key owns every unsatisfied condition.
func (filter groupTagFilter) match(kind extid.Type, path string, direct directTagIndex) (string, bool) {
	var only string
	allowMismatch := func(key string) bool {
		if only != "" {
			return only == key
		}
		if !slices.Contains(filter.unfiltered, key) {
			return false
		}
		only = key
		return true
	}

	for _, condition := range filter.effective {
		if !condition.holds(kind, path, direct) && !allowMismatch(condition.Key) {
			return "", false
		}
	}
	for _, condition := range filter.direct {
		value, found := direct[path][condition.Key]
		_, accepted := condition.Accepted[value]
		if (!found || !accepted) && !allowMismatch(condition.Key) {
			return "", false
		}
	}

	return only, true
}

// admits reports whether a row that match admitted, to every group or
// to only's alone, meets condition, and the group it then counts in:
// every group when it meets it whole, and otherwise the group of the one
// unfiltered key whose own conditions are all it fails.
func (filter groupTagFilter) admits(condition storage.PathCondition, row storage.ConditionRow, only string) (string, bool) {
	switch {
	case only != "":
		return only, condition.MatchesWithout(row, only)
	case condition.Matches(row):
		return "", true
	}
	for _, key := range filter.unfiltered {
		if condition.MatchesWithout(row, key) {
			return key, true
		}
	}

	return "", false
}

// inventoryInUse captures each contributing selection and all its possible
// owners, including registrations excluded by the query filter, with each
// handle read in listingHome.
func inventoryInUse(ctx context.Context, queries *sqlcgen.Queries, resources []selectedStorage, members []storage.GroupMember, listingHome string) (map[extid.StorageID]storage.GroupInventory, error) {
	selected, err := queries.ListInventoryInUseStorages(ctx)
	if err != nil {
		return nil, classify(err)
	}
	resourceIDs := make(map[int64]extid.StorageID, len(resources))
	for _, resource := range resources {
		resourceIDs[resource.StoragePK] = resource.ID
	}
	matches := map[extid.StorageID][]string{}
	for _, member := range members {
		matches[member.StorageID] = append(matches[member.StorageID], member.Path)
	}

	inUse := map[extid.StorageID]storage.GroupInventory{}
	for _, rowInUse := range selected {
		id := resourceIDs[rowInUse.StoragePk]
		if len(matches[id]) == 0 {
			continue
		}
		row, err := queries.GetInventoryHandle(ctx, rowInUse.StoragePk)
		if errors.Is(err, sql.ErrNoRows) {
			inventoryID, err := optionalInventoryID(rowInUse.InventoryID)
			if err != nil {
				return nil, err
			}
			inUse[id] = storage.GroupInventory{Handle: storage.InventoryHandleRecord{InventoryID: inventoryID}}
			continue
		}
		if err != nil {
			return nil, classify(err)
		}
		handle, err := inventoryHandleRecord(ctx, queries, row, id, listingHome)
		if err != nil {
			return nil, err
		}
		binding, err := inventoryRefreshTarget(ctx, queries, id)
		if err != nil {
			return nil, classify(err)
		}
		paths, err := queries.ListStoragePaths(ctx, rowInUse.StoragePk)
		if err != nil {
			return nil, classify(err)
		}
		selection := storage.GroupInventory{Handle: handle, Binding: binding, Paths: paths, Matches: matches[id]}
		if id.Type == extid.Bucket {
			row, err := queries.GetBucketByID(ctx, id.Payload[:])
			if err != nil {
				return nil, bucketRecordError(err)
			}
			bucket, err := bucketRecord(bucketRow(row))
			if err != nil {
				return nil, err
			}
			selection.Bucket = &bucket
		}
		inUse[id] = selection
	}
	return inUse, nil
}
