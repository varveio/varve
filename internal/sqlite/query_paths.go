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
	"github.com/varveio/varve/internal/usage"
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

// prefixRange is the range of the paths whose bytes begin with prefix,
// from lower up to before upper, which the index on a table's storage and
// path serves. The root's holds every path: a path is UTF-8, so it sorts
// before the byte 0xff.
func prefixRange(prefix string) (lower, upper string) {
	if upper, bounded := keyPrefixUpper(prefix); bounded {
		return prefix, upper
	}
	return prefix, "\xff"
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
	// The tags set on a path that the filter reads are read for the paths
	// inside a match too (insideRule).
	loadFilter := loadedTagKeys(request, slices.Concat(request.GroupKeys, slices.Collect(maps.Keys(request.Filter.DirectTags)))...)
	// Where the list leaves automatic registrations out, the figures take
	// each as a folder that is not registered: its objects count where the
	// manual registration above it counts them, inside a match
	// (insideRule.deferred), and nowhere where none above is in the
	// query's place, as before it was registered.
	unlist := candidateFilter.LeaveOutAutomatic
	candidateFilter.LeaveOutAutomatic = false

	if len(request.GroupUnfilteredKeys) > 0 {
		result.GroupOnly = make(map[int]string)
		result.GroupUnfilteredKeys = request.GroupUnfilteredKeys
	}
	rules := map[extid.StorageID]*insideRule{}
	for _, resource := range resources {
		tags, err := resource.readTags(ctx, tx, loadFilter, request.Filter)
		if err != nil {
			return err
		}
		rule := newInsideRule(resource, tags, groupTags, request)
		rule.unlisted = unlist
		rules[resource.ID] = rule
		if resource.ID.Type == extid.Bucket {
			if err := rule.readAutomatic(ctx, sqlcgen.New(tx)); err != nil {
				return err
			}
		}
		rows, err := queryGroupCandidates(ctx, tx, resource, candidateFilter, nil)
		if err != nil {
			return err
		}
		first := len(result.GroupMembers)
		err = drainGroupMembers(rows, resource, groupTags, rule.condition, request.GroupKeys, tags, rule, result)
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

	inUse, err := inventoryInUse(ctx, tx, resources, result, rules, listingHome)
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
func drainGroupMembers(rows groupCandidateRows, resource selectedStorage, filter groupTagFilter, condition storage.PathCondition, keys []string, tags *storageTags, rule *insideRule, result *storage.PathQueryResult) (err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()

	// Each row is scanned into the same values, read before the next row.
	var columnValues candidateValues
	scan := newGroupCandidateScan(candidateColumns{condition: condition}.destinations(&columnValues)...)
	for rows.Next() {
		candidate, err := scan.next(rows, resource.ID.Type)
		if err != nil {
			return err
		}
		only := ""
		var row storage.ConditionRow
		if result.GroupOnly == nil {
			if !filter.effective.matches(candidate.Path, tags) {
				continue
			}
		} else {
			var allowed bool
			if only, allowed = filter.match(candidate.Path, tags); !allowed {
				continue
			}
		}
		if condition != nil {
			row, err = conditionRow(condition, candidate.Path, tags, &columnValues)
			if err != nil {
				return err
			}
			var allowed bool
			if only, allowed = filter.admits(condition, row, only); !allowed {
				continue
			}
		}
		_, automatic := rule.automatic[candidate.Path]
		if automatic && rule.unlisted {
			// A match the list leaves out: counted here, so the query
			// need not match the storage again (countOmittedAutomatic).
			if only == "" {
				result.OmittedAutomatic++
			}
			continue
		}
		deferred := rule.deferred(candidate.Path, row, only)
		if only != "" {
			result.GroupOnly[len(result.GroupMembers)] = only
		}
		if !deferred {
			rule.members[candidate.Path] = insideMember{only: only, row: row}
		}

		values := make([]*string, len(keys))
		for index, key := range keys {
			if value, found := tags.value(candidate.Path, key); found {
				values[index] = &value
			}
		}
		result.GroupMembers = append(result.GroupMembers, storage.GroupMember{
			StorageID:    resource.ID,
			Path:         candidate.Path,
			RegisteredAt: candidate.RegisteredAt,
			Observation:  candidate.Observation,
			Values:       values,
			Deferred:     deferred,
			Automatic:    automatic,
		})
	}

	return classify(rows.Err())
}

// match admits a row to every group if its filters all match, or
// to just the group whose key owns every unsatisfied condition.
func (filter groupTagFilter) match(path string, tags *storageTags) (string, bool) {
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
		if !condition.holds(path, tags) && !allowMismatch(condition.Key) {
			return "", false
		}
	}
	for _, condition := range filter.direct {
		value, found := tags.direct[path][condition.Key]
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

// inventoryInUse reads, for each Bucket with a matching member and an
// inventory in use, its handle read in listingHome, its pricing settings,
// and the stored own totals of its matching members when they are
// counted for that inventory and the paths registered now
// (storedGroupOwn). A Filesystem has no stored own totals: for one with
// an inventory in use it reads what grouping needs to read that inventory
// (filesystemInUse), and the paths inside its matches.
func inventoryInUse(ctx context.Context, tx *sql.Tx, resources []selectedStorage, result *storage.PathQueryResult, rules map[extid.StorageID]*insideRule, listingHome string) (map[extid.StorageID]storage.GroupInventory, error) {
	queries := sqlcgen.New(tx)
	members, groupOnly := result.GroupMembers, result.GroupOnly
	selected, err := queries.ListInventoryInUseStorages(ctx)
	if err != nil {
		return nil, classify(err)
	}
	resourceIDs := make(map[int64]extid.StorageID, len(resources))
	for _, resource := range resources {
		resourceIDs[resource.StoragePK] = resource.ID
	}
	// The summary and every group count the members of one set: all but
	// those a key's unfiltered group alone holds (GroupOnly), and for each
	// unfiltered key, those too, whether a member is held by that group
	// alone or not, since a path inside one may be.
	matches := map[extid.StorageID][]string{}
	keyed := map[string]map[extid.StorageID][]string{}
	for _, key := range result.GroupUnfilteredKeys {
		keyed[key] = map[extid.StorageID][]string{}
	}
	for index, member := range members {
		if member.Deferred {
			continue
		}
		only, isOnly := groupOnly[index]
		if !isOnly {
			matches[member.StorageID] = append(matches[member.StorageID], member.Path)
		}
		for key, set := range keyed {
			if !isOnly || only == key {
				set[member.StorageID] = append(set[member.StorageID], member.Path)
			}
		}
	}
	for _, set := range keyed {
		for id := range set {
			if _, held := matches[id]; !held {
				matches[id] = nil
			}
		}
	}

	inUse := map[extid.StorageID]storage.GroupInventory{}
	for _, rowInUse := range selected {
		id := resourceIDs[rowInUse.StoragePk]
		if _, held := matches[id]; !held {
			continue
		}
		if id.Type == extid.Filesystem {
			selection, read, err := filesystemInUse(ctx, queries, rowInUse.StoragePk, id, listingHome)
			if err != nil {
				return nil, err
			}
			if read {
				sets := map[string][]string{"": matches[id]}
				for key, set := range keyed {
					sets[key] = set[id]
				}
				inside := insidePaths(extid.Filesystem, selection.Paths, sets, rules[id])
				selection.Matches = readPaths(sets, inside)
				if err := addInside(ctx, tx, result, id, inside, rules[id]); err != nil {
					return nil, err
				}
				inUse[id] = selection
			}
			continue
		}
		row, err := queries.GetBucketByID(ctx, id.Payload[:])
		if err != nil {
			return nil, bucketRecordError(err)
		}
		bucket, err := bucketRecord(bucketRow(row))
		if err != nil {
			return nil, err
		}
		selection := storage.GroupInventory{Bucket: &bucket}
		handleRow, err := queries.GetInventoryHandle(ctx, rowInUse.StoragePk)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if selection.Handle.InventoryID, err = optionalInventoryID(rowInUse.InventoryID); err != nil {
				return nil, err
			}
		case err != nil:
			return nil, classify(err)
		default:
			if selection.Handle, err = inventoryHandleRecord(ctx, queries, handleRow, id, listingHome); err != nil {
				return nil, err
			}
			sets := map[string][]string{"": matches[id]}
			for key, set := range keyed {
				sets[key] = set[id]
			}
			owns, inside, holders, err := storedGroupOwn(ctx, queries, rowInUse.StoragePk, selection.Handle, sets, rules[id])
			if err != nil {
				return nil, err
			}
			if owns != nil {
				if err := addInside(ctx, tx, result, id, inside, rules[id]); err != nil {
					return nil, err
				}
				selection.Own, selection.Holders = owns, holders
			}
		}
		inUse[id] = selection
	}
	return inUse, nil
}

// filesystemInUse is a Filesystem's inventory in use as grouping reads it
// (storage.Service.ReadGroupInventories): its handle read in listingHome,
// its binding and every path registered in the snapshot, each a possible
// owner of a file; read false for one with no handle to read.
func filesystemInUse(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, id extid.StorageID, listingHome string) (storage.GroupInventory, bool, error) {
	row, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.GroupInventory{}, false, nil
	}
	if err != nil {
		return storage.GroupInventory{}, false, classify(err)
	}
	handle, err := inventoryHandleRecord(ctx, queries, row, id, listingHome)
	if err != nil {
		return storage.GroupInventory{}, false, err
	}
	binding, err := inventoryRefreshTarget(ctx, queries, id)
	if err != nil {
		return storage.GroupInventory{}, false, classify(err)
	}
	paths, err := queries.ListStoragePaths(ctx, storagePK)
	if err != nil {
		return storage.GroupInventory{}, false, classify(err)
	}
	return storage.GroupInventory{Handle: handle, Binding: binding, Paths: paths}, true, nil
}

// readPaths are the paths of every set and every path inside one.
func readPaths(sets map[string][]string, inside map[string][]string) []string {
	var paths []string
	for _, set := range sets {
		paths = append(paths, set...)
	}
	paths = slices.AppendSeq(paths, maps.Keys(inside))
	slices.Sort(paths)
	return slices.Compact(paths)
}

// storedGroupOwn is the stored own totals, by path, of the members of
// every set of sets, by its key ("" the summary's), and of every
// registered path the filter does not match that is inside a member
// (insideRule), when the Bucket's figures are counted for its inventory
// in use and the paths registered now, and nil otherwise; and those
// inside paths, with the sets they are inside (insidePaths). A registered
// path whose registration could not count its own totals has none, and
// adds nothing (storage.GroupOwn.Uncounted): the nearest registered path
// above it that has them holds its objects, and holders gives it, by
// path. A path's own
// totals are the same in every set: a set counts each object inside its
// members once, and no other. A path with no object has own totals of
// 0, listed where a registered path below it has an object
// (storage.GroupOwn.Listed). An automatic registration's own totals
// are thus those of the member it is inside, as before it was made.
func storedGroupOwn(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, handle storage.InventoryHandleRecord, sets map[string][]string, rule *insideRule) (owned map[string]*storage.GroupOwn, inside map[string][]string, holders map[string]string, err error) {
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return nil, nil, nil, classify(err)
	}
	if !figuresComplete(stamp) {
		return nil, nil, nil, nil
	}
	lower, upper := prefixRange("")
	rows, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
	if err != nil {
		return nil, nil, nil, classify(err)
	}
	owns, err := ownFigures(ctx, queries, storagePK, "", rows)
	if err != nil {
		return nil, nil, nil, err
	}

	counted := slices.Sorted(maps.Keys(owns))
	inside = insidePaths(extid.Bucket, counted, sets, rule)
	paths := readPaths(sets, inside)
	figures := make(map[string]*storage.GroupOwn, len(paths))
	holders = map[string]string{}
	for _, path := range paths {
		own, ok := owns[path]
		if !ok {
			if holder, held := nearestOwn(owns, path); held {
				holders[path] = holder
			}
			continue
		}
		figures[path] = &storage.GroupOwn{
			SummaryMeasure: storage.SummaryMeasure{Files: own.Objects, SizeBytes: own.Bytes, UnsizedFiles: own.Unsized},
			Modified:       own.Newest,
			Truncated:      stamp.Coverage.String != string(storage.InventoryCoverageFull),
			Observed:       handle.ListingFinishedAt,
			Classes:        own.Classes,
			Listed:         own.Objects > 0 || objectBelow(counted, owns, path),
		}
	}
	return figures, inside, holders, nil
}

// nearestOwn is the nearest registered path above path of a Bucket that
// has own totals in owns.
func nearestOwn(owns map[string]usage.OwnFigures, path string) (string, bool) {
	above := storage.AncestorsFor(extid.Bucket, path)
	above.Next() // the path itself
	for ancestor, ok := above.Next(); ok; ancestor, ok = above.Next() {
		if _, counted := owns[ancestor]; counted {
			return ancestor, true
		}
	}
	return "", false
}

// objectBelow reports whether a registered path of a Bucket strictly
// under path, a folder or the root, owns an object: paths are those of
// owns in byte order, so those under path follow it.
func objectBelow(paths []string, owns map[string]usage.OwnFigures, path string) bool {
	if path != "" && !strings.HasSuffix(path, "/") {
		return false
	}
	at, _ := slices.BinarySearch(paths, path)
	for _, below := range paths[at:] {
		if !strings.HasPrefix(below, path) {
			return false
		}
		if below != path && owns[below].Objects > 0 {
			return true
		}
	}
	return false
}

// addInside adds to result, for one storage, a member for each path
// inside a match (insidePaths): it adds its own totals in the group of
// its own values of the keys, in the groups of the sets it is inside, is
// counted as no path, and carries no value of an attribute key. It has
// its registration time and its last refresh, so that it adds no figure
// where the inventory has none for it, as a member does not.
func addInside(ctx context.Context, tx *sql.Tx, result *storage.PathQueryResult, id extid.StorageID, inside map[string][]string, rule *insideRule) error {
	if len(inside) == 0 {
		return nil
	}
	read, err := insideRecords(ctx, tx, rule.resource, inside)
	if err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(inside)) {
		_, automatic := rule.automatic[path]
		member := storage.GroupMember{
			StorageID:    id,
			Path:         path,
			RegisteredAt: read[path].RegisteredAt,
			Observation:  read[path].Observation,
			Values:       rule.values(path),
			Unlisted:     true,
			Inside:       true,
			InsideOf:     inside[path],
			Automatic:    automatic,
			AsFolder:     automatic && rule.unlisted,
		}
		if len(rule.attributes) > 0 {
			member.Attributes = make([]any, len(rule.attributes))
		}
		result.GroupMembers = append(result.GroupMembers, member)
	}
	return nil
}

// insideRecords reads the registration time and last refresh of each
// path of inside, of one resource.
func insideRecords(ctx context.Context, tx *sql.Tx, resource selectedStorage, inside map[string][]string) (records map[string]groupCandidate, err error) {
	rows, err := queryGroupCandidates(ctx, tx, resource, storage.PathFilter{}, slices.Collect(maps.Keys(inside)))
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = classify(closeErr)
		}
	}()
	records = make(map[string]groupCandidate, len(inside))
	scan := newGroupCandidateScan()
	for rows.Next() {
		candidate, err := scan.next(rows, resource.ID.Type)
		if err != nil {
			return nil, err
		}
		records[candidate.Path] = candidate
	}
	return records, classify(rows.Err())
}
