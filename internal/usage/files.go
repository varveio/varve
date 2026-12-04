// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

const largestFiles = 10

// largestCounts keeps the largest files one worker has seen. Its slice stays
// sorted, and a file too small to place never has its key copied.
//
// DuckDB largest:
//
//	SELECT key AS label, size AS bytes
//	FROM objects
//	ORDER BY size DESC, key
//	LIMIT 10;
type largestCounts struct {
	files []File
	path  func(string) string
}

func (counts *largestCounts) add(item object) {
	full := len(counts.files) == largestFiles
	if item.size == unknownLength || full && item.size < counts.files[largestFiles-1].Size {
		return
	}

	file := File{Key: string(item.key), Size: item.size, Allocation: item.identity.allocation}
	if item.dated {
		modified := time.UnixMicro(item.modified).UTC()
		file.Modified = &modified
	}
	counts.place(file)
}

func (counts *largestCounts) compare(left, right File) int {
	if order := cmp.Compare(right.Size, left.Size); order != 0 {
		return order
	}

	if counts.path != nil {
		return strings.Compare(counts.path(left.Key), counts.path(right.Key))
	}

	return strings.Compare(left.Key, right.Key)
}

func (counts *largestCounts) place(file File) {
	if len(counts.files) == largestFiles && counts.compare(file, counts.files[largestFiles-1]) >= 0 {
		return
	}

	index, _ := slices.BinarySearchFunc(counts.files, file, counts.compare)
	counts.files = slices.Insert(counts.files, index, file)
	counts.files = counts.files[:min(len(counts.files), largestFiles)]
}

func (counts *largestCounts) merge(other *largestCounts) {
	for _, file := range other.files {
		counts.place(file)
	}
}
