// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"strings"
)

// A branch is notable from a twentieth of the scope's bytes.
const branchSlots = 20

// routeMeasures is, for one immediate folder, the files each route matched
// under it, by route; a route that matched none has no entry.
type routeMeasures []routeMeasure

type routeMeasure struct {
	route int
	m     Measure
}

func (r *routeMeasures) add(route int, m Measure) {
	for i := range *r {
		if (*r)[i].route == route {
			addM(&(*r)[i].m, m)
			return
		}
	}
	*r = append(*r, routeMeasure{route, m})
}

func (r routeMeasures) of(route int) Measure {
	for _, x := range r {
		if x.route == route {
			return x.m
		}
	}
	return Measure{}
}

// renumber moves each route's files to its route in to, adding up those
// of two routes that are now one.
func (r *routeMeasures) renumber(to []int) {
	old := *r
	*r = nil
	for _, x := range old {
		r.add(to[x.route], x.m)
	}
}

// BranchHint reports exact coverage of an immediate child by the displayed rows.
// UnexplainedBytes is the bytes of its files that the rows leave out, which on
// a Filesystem leaves out the folders' own blocks that Total holds.
type BranchHint struct {
	Name             string  `json:"name"`
	Total            Measure `json:"total"`
	UnexplainedBytes int64   `json:"unexplained_bytes"`
	// Covered adds up the branch's files that the shown rows hold.
	Covered   Measure `json:"covered"`
	ByteShare float64 `json:"covered_byte_share"`
}

// branchTally is one branch's measure, the usage tally's, the part of its
// size that is no file's (a Filesystem's own blocks of its folders and
// other entries), and its files by the row that holds them.
type branchTally struct {
	total    Measure
	nonFiles int64
	matched  routeMeasures
}

// At least five percent, using integer arithmetic at the boundary.
func (b *branchTally) notable(scopeBytes int64) bool {
	return scopeBytes > 0 && b.total.Size >= 1+(scopeBytes-1)/branchSlots
}

// branchHints names the branches whose files outside the shown rows hold a
// twentieth or more of total's size. On a Bucket a total with a file of
// unknown size gives none. On a Filesystem the share is of the space on disk
// that is recorded, and a branch is named only when all of its files have it.
func branchHints(total Measure, branches map[string]*branchTally, shown []int, onDisk bool) []BranchHint {
	if !onDisk && total.Partial() || total.Size == 0 {
		return nil
	}
	var hints []BranchHint
	for name, b := range branches {
		if b.total.Partial() {
			continue
		}
		var covered Measure
		for _, i := range shown {
			addM(&covered, b.matched.of(i))
		}
		gap := b.total.Size - b.nonFiles - covered.Size
		if gap < 1+(total.Size-1)/branchSlots {
			continue
		}
		hints = append(hints, BranchHint{name, b.total, gap, covered, float64(covered.Size) / float64(b.total.Size)})
	}
	slices.SortFunc(hints, func(a, b BranchHint) int {
		if a.UnexplainedBytes > b.UnexplainedBytes {
			return -1
		}
		if a.UnexplainedBytes < b.UnexplainedBytes {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return hints[:min(5, len(hints))]
}
