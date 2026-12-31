// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"time"
)

// largestShare is, as a divisor, the least share of the scope a file must
// hold to be one of Heaviest.Files: 0.5 %.
const largestShare = 200

// LargestFloor is the smallest positive size that reaches 1/200 of total.
func LargestFloor(total int64) int64 {
	floor := total / largestShare
	if total%largestShare != 0 {
		floor++
	}

	return max(floor, 1)
}

// Heaviest is what Request.Largest adds to a Result, beside the tree of
// every folder under the scope in Result.Children, each with its Entries.
// Entries is how many entries are directly in the scope: its folders, and
// the files and other entries whose parent it is. Newest is the newest
// modification time of the files under the scope, nil as Folder.Newest is.
//
// Files holds every file under the scope that holds 1/200 of the scope's
// Scoped bytes or more, and may hold smaller ones: the largest first, then
// by key. Bytes are those Request.Ranking weighs (Ranking.Bytes): under
// RankByAllocation a file's known space on disk, and a file whose space on
// disk is unknown is none of Files. The scope counts each file once, so at
// most 200 files hold that much. A hard-linked file is one row, under the
// name the total counts it under (linkedFiles). Each row's Classes is its
// object's storage class, as a group's, so it is priced as a folder is.
type Heaviest struct {
	Entries int64
	Newest  *time.Time
	Files   []HeavyFile
}

// HeavyFile is one name of a file in Heaviest.Files, with its own space on
// disk in File.Allocation. Measure is the file alone: a length the listing
// does not record is in Measure.Unsized, and File.Size is then 0.
type HeavyFile struct {
	File
	Measure Measure
	Classes []ClassGroup

	// ObservedAt is the finish of the read that listed this name.
	ObservedAt *time.Time
}

// heaviestCounts is one tally's share of Heaviest.
type heaviestCounts struct {
	entries int64
	newest  newestTime
	files   heavyFiles
}

func (counts *heaviestCounts) merge(other *heaviestCounts) {
	counts.entries += other.entries
	counts.newest.merge(other.newest)
	counts.files.merge(other.files)
}

func (counts *heaviestCounts) result(children int) *Heaviest {
	heaviest := &Heaviest{
		Entries: counts.entries + int64(children),
		Newest:  counts.newest.time(),
		Files:   make([]HeavyFile, 0, len(counts.files.kept)),
	}
	counts.files.trim()
	for _, kept := range counts.files.kept {
		heaviest.Files = append(heaviest.Files, kept.file())
	}

	return heaviest
}

// newestTime is the newest modification time of the names it counts, in
// Unix microseconds when dated; undated counts the names without one,
// which make it unknown, as a refresh's aggregate time.
type newestTime struct {
	newest  int64
	dated   bool
	undated int64
}

func (newest *newestTime) add(item object) {
	if !item.dated {
		newest.undated++
		return
	}
	if !newest.dated || item.modified > newest.newest {
		newest.newest = item.modified
		newest.dated = true
	}
}

func (newest *newestTime) merge(other newestTime) {
	newest.undated += other.undated
	if other.dated && (!newest.dated || other.newest > newest.newest) {
		newest.newest = other.newest
		newest.dated = true
	}
}

func (newest newestTime) time() *time.Time {
	if !newest.dated || newest.undated > 0 {
		return nil
	}
	at := time.UnixMicro(newest.newest).UTC()

	return &at
}

// heavyFile is one file kept as a candidate for Heaviest.Files.
type heavyFile struct {
	key        string
	size       int64
	rank       int64
	modified   int64
	dated      bool
	class      string
	minimum    int64
	allocation Allocation
}

func (kept heavyFile) file() HeavyFile {
	var class classMeasure
	class.add(kept.size, kept.minimum)
	measure := class.Measure
	measure.Allocation = kept.allocation

	file := HeavyFile{
		File:    File{Key: kept.key, Size: measure.Bytes, Allocation: kept.allocation},
		Measure: measure,
		Classes: []ClassGroup{{
			Group:     Group{Label: kept.class, Measure: class.Measure},
			Billable:  class.billable,
			AtMinimum: class.atMinimum,
		}},
	}
	if kept.dated {
		modified := time.UnixMicro(kept.modified).UTC()
		file.Modified = &modified
	}

	return file
}

func compareHeavy(left, right heavyFile) int {
	return cmp.Or(cmp.Compare(right.rank, left.rank), strings.Compare(left.key, right.key))
}

// heavyFiles keeps the files that can hold 1/200 of the scope, without
// knowing the scope's bytes until the scan ends. Of 201 files of at least
// one size, none can hold 1/200 of a scope that counts each of them once,
// so a size the 201st file reaches holds too little, and so does every
// smaller one. least is the size a file must reach to be kept. kept grows
// unsorted up to trimAt files and is then sorted by compareHeavy and
// trimmed to at most 200. A size is the figure ranking weighs
// (Ranking.Bytes).
type heavyFiles struct {
	kept    []heavyFile
	least   int64
	ranking Ranking
}

// trimAt is how many files heavyFiles holds before it trims them.
const trimAt = 4 * largestShare

// add keeps a file, whose storage class is class, once: the tally hands
// it a hard-linked file under one name. A Bucket's object whose key ends
// in "/" is its prefix's (Folder.Exact) and is not kept.
func (files *heavyFiles) add(item object, class string, minimum int64) {
	rank := files.ranking.Bytes(Measure{Bytes: item.size, Allocation: item.identity.allocation})
	if rank <= 0 || rank < files.least || bytes.HasSuffix(item.key, []byte("/")) {
		return
	}

	files.kept = append(files.kept, heavyFile{
		key:        string(item.key),
		size:       item.size,
		rank:       rank,
		modified:   item.modified,
		dated:      item.dated,
		class:      class,
		minimum:    minimum,
		allocation: item.identity.allocation,
	})
	if len(files.kept) >= trimAt {
		files.trim()
	}
}

func (files *heavyFiles) merge(other heavyFiles) {
	files.kept = append(files.kept, other.kept...)
	files.least = max(files.least, other.least)
	files.trim()
}

// trim sorts the files kept and drops the 201st and every file after it:
// none of a size that file reaches holds the share, so least rises above
// it.
func (files *heavyFiles) trim() {
	slices.SortFunc(files.kept, compareHeavy)

	for index, kept := range files.kept {
		if kept.rank < files.least {
			files.kept = files.kept[:index]
			return
		}
		if index < largestShare {
			continue
		}

		files.kept = files.kept[:index]
		files.least = kept.rank + 1
		return
	}
}

// countEntries adds to each folder's Entries, which counts its leaves, the
// folders directly in it.
func countEntries(folders []Folder) {
	for index := range folders {
		folder := &folders[index]
		folder.Entries += int64(len(folder.Children))
		countEntries(folder.Children)
	}
}
