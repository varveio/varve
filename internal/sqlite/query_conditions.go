// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"encoding/json"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// appendScopeConditions keeps a Filesystem's rows inside the subtrees a
// machine scope covers. A whole Filesystem adds no condition.
func appendScopeConditions(statement *strings.Builder, arguments *[]any, subtrees []storagepath.Subtree) {
	if len(subtrees) == 1 && subtrees[0].Path == "" && len(subtrees[0].Excluding) == 0 {
		return
	}

	alternatives := make([]string, len(subtrees))
	for index, subtree := range subtrees {
		conditions := []string{}
		if subtree.Path != "" {
			conditions = append(conditions, filesystemSubtreeCondition)
			*arguments = append(*arguments, subtree.Path, subtree.Path, subtree.Path)
		}
		for _, excluded := range subtree.Excluding {
			conditions = append(conditions, "NOT "+filesystemSubtreeCondition)
			*arguments = append(*arguments, excluded, excluded, excluded)
		}
		if len(conditions) == 0 {
			conditions = append(conditions, "1")
		}
		alternatives[index] = "(" + strings.Join(conditions, " AND ") + ")"
	}
	statement.WriteString(" AND (" + strings.Join(alternatives, " OR ") + ")")
}

// filesystemSubtreeCondition holds a Filesystem path and every path below it,
// bound three times to the subtree's path.
const filesystemSubtreeCondition = "(path COLLATE BINARY = ? OR (path COLLATE BINARY >= ? || '/' AND path COLLATE BINARY < ? || '0'))"

// appendCandidateConditions writes every condition of filter for one
// storage resource, in a statement that reads that resource's rows alone.
func appendCandidateConditions(statement *strings.Builder, arguments *[]any, resource selectedStorage, filter storage.PathFilter) {
	filter, emptyTime := filter.NormalizeTimeBounds()
	if emptyTime {
		statement.WriteString(" AND 0")
		return
	}

	appendResourceConditions(statement, arguments, resource, filter)

	// The conditions from here to the terms read the row alone, and so
	// hold the same in every storage resource.
	if filter.RegisteredAt.GTE != nil {
		statement.WriteString(" AND registered_at >= ?")
		*arguments = append(*arguments, formatTime(*filter.RegisteredAt.GTE))
	}
	if filter.RegisteredAt.LT != nil {
		statement.WriteString(" AND registered_at < ?")
		*arguments = append(*arguments, formatTime(*filter.RegisteredAt.LT))
	}
	// A null size, refresh time, or modification time fails every comparison,
	// so such rows never match a bound; a range given with both ends open
	// still asks for the value.
	if filter.Size.GTE != nil {
		statement.WriteString(" AND " + sizeSortExpression + " >= ?")
		*arguments = append(*arguments, *filter.Size.GTE)
	}
	if filter.Size.LT != nil {
		statement.WriteString(" AND paths.coverage = 'full' AND " + sizeSortExpression + " < ?")
		*arguments = append(*arguments, *filter.Size.LT)
	}
	appendByteRange(statement, arguments, sizeBytesExpression, filter.SizeBytes)
	appendByteRange(statement, arguments, allocatedBytesExpression, filter.AllocatedBytes)
	appendByteRange(statement, arguments, shownBytesExpression, filter.ShownBytes)
	appendByteRange(statement, arguments, fileCountExpression, filter.FileCount)
	if filter.ObservedAt.Given {
		statement.WriteString(" AND observed_at IS NOT NULL")
	}
	if filter.ObservedAt.GTE != nil {
		statement.WriteString(" AND observed_at >= ?")
		*arguments = append(*arguments, formatTime(*filter.ObservedAt.GTE))
	}
	if filter.ObservedAt.LT != nil {
		statement.WriteString(" AND observed_at < ?")
		*arguments = append(*arguments, formatTime(*filter.ObservedAt.LT))
	}
	if filter.ModifiedAt.Given {
		statement.WriteString(" AND " + modifiedSortExpression + " IS NOT NULL")
	}
	if filter.ModifiedAt.GTE != nil {
		statement.WriteString(" AND " + modifiedSortExpression + " >= ?")
		*arguments = append(*arguments, formatTime(*filter.ModifiedAt.GTE))
	}
	if filter.ModifiedAt.LT != nil {
		statement.WriteString(" AND " + modifiedSortExpression + " < ?")
		*arguments = append(*arguments, formatTime(*filter.ModifiedAt.LT))
	}
	if len(filter.Observed) > 0 {
		appendObservedCondition(statement, filter.Observed)
	}
	if filter.Automatic != nil {
		statement.WriteString(" AND (registration_method <> 'manual') = ?")
		*arguments = append(*arguments, *filter.Automatic)
	}
	if len(filter.RegistrationMethods) > 0 {
		statement.WriteString(" AND registration_method IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(filter.RegistrationMethods)), ", ") + ")")
		for _, method := range filter.RegistrationMethods {
			*arguments = append(*arguments, string(method))
		}
	}
	// Unless asked, a build's registrations change no match (pathcond.RegistrationMethod).
	if filter.LeaveOutAutomatic {
		statement.WriteString(" AND registration_method = 'manual'")
	}

	for _, term := range filter.Terms {
		appendTermCondition(statement, arguments, resource.StoragePK, escapedLikePattern(term))
	}
	if len(filter.DirectTags) > 0 {
		appendDirectTagCondition(statement, arguments, resource.StoragePK, filter.DirectTags)
	}
	appendAttributeConjuncts(statement, arguments, resource.StoragePK, filter.Condition)
	if resource.spans != nil {
		appendTagSpans(statement, arguments, resource.StoragePK, resource.spans)
	}
}

// appendResourceConditions writes the conditions that belong to one
// storage resource: its own paths left out, the ancestor, and the scope.
func appendResourceConditions(statement *strings.Builder, arguments *[]any, resource selectedStorage, filter storage.PathFilter) {
	for _, own := range resource.Own {
		statement.WriteString(" AND NOT " + filesystemSubtreeCondition)
		*arguments = append(*arguments, own, own, own)
	}
	appendFilterAncestor(statement, arguments, resource.ID.Type, filter)
	if resource.Scope != nil {
		appendScopeConditions(statement, arguments, resource.Scope)
	} else if path := filter.Path; path != nil && *path != "" {
		if resource.ID.Type == extid.Filesystem {
			statement.WriteString(" AND " + filesystemSubtreeCondition)
			*arguments = append(*arguments, *path, *path, *path)
		} else if under := storage.PrefixUnder(resource.ID.Type, *path); under != nil {
			lower, upper := prefixRange(*under)
			statement.WriteString(" AND path COLLATE BINARY >= ? AND path COLLATE BINARY < ?")
			*arguments = append(*arguments, lower, upper)
		} else {
			statement.WriteString(" AND path COLLATE BINARY = ?")
			*arguments = append(*arguments, *path)
		}
	}
}

// appendObservedCondition admits rows in any requested refresh state. The
// schema makes the four states exclusive: an unobserved row has null kind and
// coverage, and an absent row always has full coverage.
func appendObservedCondition(statement *strings.Builder, states []storage.ObservedState) {
	conditions := make([]string, len(states))
	for index, state := range states {
		conditions[index] = observedStateConditions[state]
	}
	statement.WriteString(" AND (" + strings.Join(conditions, " OR ") + ")")
}

// appendDirectTagCondition matches, for every key of tags, one of its
// values on the exact path row of the storage. The paths that hold a
// wanted value of every key are one uncorrelated set, read from the keys'
// index once, however many keys there are.
func appendDirectTagCondition(statement *strings.Builder, arguments *[]any, storagePK int64, tags map[string][]string) {
	statement.WriteString(`
    AND paths.path IN (
      SELECT direct.path
      FROM json_each(?) AS wanted
      CROSS JOIN path_tags AS direct
      WHERE direct.key = wanted.key
        AND direct.storage_pk = ?
        AND (direct.key, direct.value) IN (
          SELECT tag.key, value.value
          FROM json_each(?) AS tag, json_each(tag.value) AS value
        )
      GROUP BY direct.path
      HAVING count(*) = ?
    )`)
	wanted := jsonArgument(tags)
	*arguments = append(*arguments, wanted, storagePK, wanted, len(tags))
}

// jsonArgument is value as one JSON text, bound once whatever its length
// and read back with json_each.
func jsonArgument(value any) string {
	data, _ := json.Marshal(value)

	return string(data)
}

// appendTermCondition matches one literal term against the path, direct
// description, direct tag values, and direct attribute keys or string
// values. The storage's tags and attributes are each one uncorrelated set
// of paths, read once rather than probed for every row.
func appendTermCondition(statement *strings.Builder, arguments *[]any, storagePK int64, pattern string) {
	statement.WriteString(`
    AND (
      paths.path LIKE ? ESCAPE char(92)
      OR paths.description LIKE ? ESCAPE char(92)
      OR paths.path IN (
        SELECT term_tags.path
        FROM path_tags AS term_tags
        WHERE term_tags.storage_pk = ?
          AND term_tags.value LIKE ? ESCAPE char(92)
      )
      OR paths.path IN (
        SELECT term_attributes.path
        FROM path_attributes AS term_attributes
        WHERE term_attributes.storage_pk = ?
          AND (
            term_attributes.key LIKE ? ESCAPE char(92)
            OR (
              json_valid(term_attributes.value_json) = 1
              AND json_type(term_attributes.value_json) = 'text'
              AND CAST(json_extract(term_attributes.value_json, '$') AS TEXT) LIKE ? ESCAPE char(92)
            )
          )
      )
    )`)
	*arguments = append(*arguments, pattern, pattern, storagePK, pattern, storagePK, pattern, pattern)
}

func appendPathOrder(statement *strings.Builder, descending bool) {
	statement.WriteString(" ORDER BY path COLLATE BINARY")
	if descending {
		statement.WriteString(" DESC")
	} else {
		statement.WriteString(" ASC")
	}
}
