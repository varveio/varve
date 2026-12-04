// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"slices"
)

const (
	// longestExtension is the longest run of letters and digits read as a type.
	longestExtension = 8
)

func isDigit(value byte) bool {
	return value >= '0' && value <= '9'
}

var compressionSuffixes = [][]byte{[]byte("gz"), []byte("zst"), []byte("bz2"), []byte("xz"), []byte("snappy")}

// lastExtension returns the text after the final dot of name and the dot's index,
// or -1 when that text is not a plausible extension.
func lastExtension(name []byte) ([]byte, int) {
	dot := bytes.LastIndexByte(name, '.')
	if dot < 0 {
		return nil, -1
	}

	extension := name[dot+1:]
	if len(extension) == 0 || len(extension) > longestExtension {
		return nil, -1
	}
	for _, value := range extension {
		if !isDigit(value) && !(value >= 'a' && value <= 'z') && !(value >= 'A' && value <= 'Z') {
			return nil, -1
		}
	}

	return extension, dot
}

// fileType returns the extension of a file name, looking through a compression
// suffix, so "a.tsv.zst" is tsv and "a.zst" is zst. Empty means no extension. The
// result aliases leaf and is not yet lowercased. It is inferred from the name, not
// verified against the content.
//
// DuckDB types:
//
//	SELECT
//	  lower(regexp_extract(leaf, '\.([A-Za-z0-9]{1,8})(\.(gz|zst|bz2|xz|snappy))?$', 1)) AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM objects
//	GROUP BY label;
func fileType(leaf []byte) []byte {
	extension, dot := lastExtension(leaf)
	if dot < 0 {
		return nil
	}

	if slices.ContainsFunc(compressionSuffixes, func(suffix []byte) bool { return bytes.Equal(suffix, extension) }) {
		if inner, innerDot := lastExtension(leaf[:dot]); innerDot >= 0 {
			return inner
		}
	}

	return extension
}

func appendLower(lowered, value []byte) []byte {
	for _, character := range value {
		if character >= 'A' && character <= 'Z' {
			character += 'a' - 'A'
		}
		lowered = append(lowered, character)
	}

	return lowered
}

const (
	// rollupGroupLimit bounds one worker's distinct types.
	rollupGroupLimit = 1 << 17

	rollupRows = 8
)

// rollupCounts accumulates a breakdown with too many groups to keep them all.
type rollupCounts struct {
	groups   map[string]*Measure
	overflow Measure
	capped   bool
}

func newRollupCounts() rollupCounts {
	return rollupCounts{groups: map[string]*Measure{}}
}

// add counts one file, whose share is its measure, under name.
func (counts *rollupCounts) add(name []byte, share Measure) {
	if measure := counts.groups[string(name)]; measure != nil {
		measure.merge(share)
		return
	}
	if len(counts.groups) >= rollupGroupLimit {
		counts.overflow.merge(share)
		counts.capped = true
		return
	}

	measure := share
	counts.groups[string(name)] = &measure
}

func (counts *rollupCounts) merge(other *rollupCounts) {
	mergeGroups(counts.groups, other.groups)
	counts.overflow.merge(other.overflow)
	counts.capped = counts.capped || other.capped
}

func (counts *rollupCounts) rollup() Rollup {
	groups := make([]Group, 0, len(counts.groups))
	for name, measure := range counts.groups {
		groups = append(groups, Group{Label: name, Measure: *measure})
	}
	slices.SortFunc(groups, func(left, right Group) int {
		return compareGroups(left, right, RankByBytes)
	})

	result := Rollup{Other: counts.overflow, Distinct: len(groups), Capped: counts.capped}
	result.Top = groups[:min(rollupRows, len(groups))]
	for _, group := range groups[len(result.Top):] {
		result.Other.merge(group.Measure)
	}

	return result
}
