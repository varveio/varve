// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// PathSort identifies the ordering field of a registered-path listing.
type PathSort string

// Registered-path sort fields.
const (
	PathSortPath           PathSort = "path"
	PathSortRegisteredAt   PathSort = "registered_at"
	PathSortObservedAt     PathSort = "observed_at"
	PathSortSizeBytes      PathSort = "size_bytes"
	PathSortFileCount      PathSort = "file_count"
	PathSortLastModifiedAt PathSort = "last_modified_at"
	PathSortAllocatedBytes PathSort = "allocated_bytes"
	PathSortShownBytes     PathSort = "shown_bytes"
	PathSortKind           PathSort = "kind"
	PathSortTags           PathSort = "tags"
)

// PathList is a page of the registered paths of one storage at or under
// Ancestor. Nearest selects the first registered path on each branch,
// after the automatic registrations are left out, unless
// IncludeAutomatic lists them.
type PathList struct {
	Storage          extid.StorageID
	Ancestor         string
	Nearest          bool
	IncludeAutomatic bool
	Sort             PathSort
	Descending       bool
	After            *PathPosition
	Limit            int
}

// PathPosition is a place in the requested order.
type PathPosition struct {
	Path   string        `json:"p"`
	Number *int64        `json:"n,omitempty"`
	Time   *time.Time    `json:"t,omitempty"`
	Tags   []TagSortPair `json:"g,omitempty"`
}

// IsInstant reports whether the sort's value is a time.
func (sort PathSort) IsInstant() bool {
	return sort == PathSortRegisteredAt || sort == PathSortObservedAt || sort == PathSortLastModifiedAt
}

// ValidPosition reports whether a cursor carries the requested sort's value type.
func (list PathList) ValidPosition(key PathPosition) bool {
	switch {
	case list.Sort == "" || list.Sort == PathSortPath:
		return key.Number == nil && key.Time == nil && len(key.Tags) == 0
	case list.Sort.IsInstant():
		return key.Number == nil && len(key.Tags) == 0
	case list.Sort == PathSortTags:
		return key.Number == nil && key.Time == nil
	default:
		return key.Time == nil && len(key.Tags) == 0
	}
}

// ComparePositions compares positions in the requested order, with no value
// last and equal values in ascending path order.
func (list PathList) ComparePositions(left, right PathPosition) int {
	pathOrder := cmp.Compare(left.Path, right.Path)
	if list.Sort == "" || list.Sort == PathSortPath {
		return directed(pathOrder, list.Descending)
	}

	var order int
	leftHas := left.Number != nil || left.Time != nil || len(left.Tags) != 0
	rightHas := right.Number != nil || right.Time != nil || len(right.Tags) != 0
	switch {
	case leftHas && !rightHas:
		return -1
	case !leftHas && rightHas:
		return 1
	case left.Number != nil && right.Number != nil:
		order = cmp.Compare(*left.Number, *right.Number)
	case left.Time != nil && right.Time != nil:
		order = left.Time.Compare(*right.Time)
	case len(left.Tags) != 0 && len(right.Tags) != 0:
		order = CompareTagSortPairs(left.Tags, right.Tags)
	}
	if order != 0 {
		return directed(order, list.Descending)
	}
	return pathOrder
}

func directed(order int, descending bool) int {
	if descending {
		return -order
	}

	return order
}

// PathListPage is one page of a PathList read in one snapshot. Tags are
// those set on the page's paths and on the paths above them. Total counts
// the paths of every page together.
type PathListPage struct {
	Records []PathRecord
	Tags    []TagRecord
	Total   int64
	HasMore bool
	Last    PathPosition
	// LastRegistration is the key of Last's registration, required
	// whenever HasMore is set, as PathQueryResult.LastRegistration is.
	LastRegistration RegistrationKey
}

// AtOrUnder reports whether path is at or under ancestor, by whole
// components: atlas never selects atlas-old, and in a Bucket run selects
// run and run/42 and never runs/42. A Bucket ancestor that ends in / is
// whole already, so runs/ selects runs/42. Every path is at or under the
// root, "".
func AtOrUnder(id extid.StorageID, ancestor, path string) bool {
	if ancestor == "" || path == ancestor {
		return true
	}
	if storagepath.IsBucketPrefix(id.Type, ancestor) {
		return strings.HasPrefix(path, ancestor)
	}

	return strings.HasPrefix(path, ancestor+"/")
}

// SubtreesHold reports whether path, of storage id, is in one of subtrees,
// the parts of it that a machine scope covers.
func SubtreesHold(id extid.StorageID, subtrees []storagepath.Subtree, path string) bool {
	return slices.ContainsFunc(subtrees, func(subtree storagepath.Subtree) bool {
		return AtOrUnder(id, subtree.Path, path) &&
			!slices.ContainsFunc(subtree.Excluding, func(excluded string) bool { return AtOrUnder(id, excluded, path) })
	})
}

// Selected applies nearest to the scoped paths in ascending byte order.
func (list PathList) Selected(paths []string) []string {
	if list.Nearest {
		return list.nearest(paths)
	}
	return paths
}

// Page seeks past the cursor in the selected population's requested order.
func (list PathList) Page(selected []PathPosition) ([]PathPosition, int64, bool) {
	start := 0
	if list.After != nil {
		start = sort.Search(len(selected), func(index int) bool {
			return list.ComparePositions(selected[index], *list.After) > 0
		})
	}
	end := min(start+list.Limit, len(selected))
	return selected[start:end], int64(len(selected)), end < len(selected)
}

// nearest leaves out the ancestor, then every path that has another of
// the remaining paths above it. A path above another sorts before it in
// byte order, so one pass in that order has seen every path above the
// one it reads.
func (list PathList) nearest(paths []string) []string {
	remaining := map[string]bool{}
	kept := []string{}
	for _, path := range paths {
		if path == list.Ancestor {
			continue
		}
		remaining[path] = true
		if !list.hasRemainingAbove(path, remaining) {
			kept = append(kept, path)
		}
	}

	return kept
}

func (list PathList) hasRemainingAbove(path string, remaining map[string]bool) bool {
	for _, above := range PathAndAbove(list.Storage, path)[1:] {
		if remaining[above] {
			return true
		}
	}

	return false
}
