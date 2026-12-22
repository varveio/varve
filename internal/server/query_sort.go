// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// sortFromWire reads a sort, a field as a query names it, as the record's
// order and the key it orders by: an attribute's or a tag's key, "" otherwise. A
// field that orders nothing is INVALID_REQUEST with member as the field.
func sortFromWire(member, text string) (storage.PathQuerySortField, string, error) {
	sort, key, err := pathquery.ParseSort(text)
	var invalid *pathquery.Error
	if errors.As(err, &invalid) {
		return "", "", invalid.Refused(member, text)
	}

	return sort, key, err
}

// listSorts are the record's orders of listPaths, by its sort.
var listSorts = map[apiv1.PathListSort]storage.PathSort{
	apiv1.PathListSortPath:       storage.PathSortPath,
	apiv1.PathListSortKind:       storage.PathSortKind,
	apiv1.PathListSortTags:       storage.PathSortTags,
	apiv1.PathListSortRegistered: storage.PathSortRegisteredAt,
	apiv1.PathListSortRefreshed:  storage.PathSortObservedAt,
	apiv1.PathListSortSize:       storage.PathSortShownBytes,
	apiv1.PathListSortFileSize:   storage.PathSortSizeBytes,
	apiv1.PathListSortOnDisk:     storage.PathSortAllocatedBytes,
	apiv1.PathListSortFiles:      storage.PathSortFileCount,
	apiv1.PathListSortModified:   storage.PathSortLastModifiedAt,
}

// listSortFromWire reads listPaths' sort.
func listSortFromWire(sort apiv1.PathListSort) (storage.PathSort, error) {
	list, known := listSorts[sort]
	if !known {
		return "", invalidParameter("sort", "sort is not a field paths are ordered by")
	}

	return list, nil
}

// groupSorts are the record's orders of a group's values, by group_sort.
var groupSorts = map[apiv1.PathQueryGroupSort]explore.GroupSort{
	apiv1.PathQueryGroupSortSize:     explore.GroupSortShownBytes,
	apiv1.PathQueryGroupSortOnDisk:   explore.GroupSortAllocatedBytes,
	apiv1.PathQueryGroupSortFileSize: explore.GroupSortSizeBytes,
	apiv1.PathQueryGroupSortFiles:    explore.GroupSortFileCount,
	apiv1.PathQueryGroupSortPaths:    explore.GroupSortPathCount,
}
