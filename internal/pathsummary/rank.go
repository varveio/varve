// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"sort"
)

type rankOrder uint8

const (
	rankByCountThenBytes rankOrder = iota
	rankByBytes
	rankByName
)

func rankedBefore(a, b Measure, sa, sb string, by rankOrder) bool {
	switch by {
	case rankByCountThenBytes:
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		fallthrough
	case rankByBytes:
		if a.Sizeless() != b.Sizeless() {
			return !a.Sizeless()
		}
		if !a.Sizeless() && a.Size != b.Size {
			return a.Size > b.Size
		}
	case rankByName:
		// Order solely by name below.
	}
	return sa < sb
}

// The first slots favor files, then the last three weigh the shares
// of files and bytes together. Use the same policy for rows and groups.
const countFirst = TemplateMaxRows - 3

func preferShare(a, b Measure, sa, sb string, total Measure) bool {
	if total.Count > 0 && total.Size > 0 && !total.Partial() {
		left := float64(a.Count)/float64(total.Count) + float64(a.Size)/float64(total.Size)
		right := float64(b.Count)/float64(total.Count) + float64(b.Size)/float64(total.Size)
		if left != right {
			return left > right
		}
	}
	return rankedBefore(a, b, sa, sb, rankByCountThenBytes)
}

// Preserve discovery indexes for per-folder tallies.
func rankRows(models []*model, total Measure) []int {
	order := make([]int, len(models))
	for i := range models {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return preferModel(models[order[i]], models[order[j]], rankByCountThenBytes)
	})
	if len(order) > TemplateMaxRows {
		// Rows of one template and share keep the order of their paths.
		rest := order[countFirst:]
		sort.SliceStable(rest, func(i, j int) bool {
			a, b := models[rest[i]].row, models[rest[j]].row
			return preferShare(a.Measure, b.Measure, a.Template, b.Template, total)
		})
	}
	return order
}

// rankGroups orders suffix groups as rankRows orders rows, each by the
// sum of its rows' measures, and its first row's template breaks a tie.
// The rows within a group keep their order.
func rankGroups(groups [][]int, rows []Row, total Measure) {
	sums := make([]Measure, len(rows))
	for _, group := range groups {
		for _, j := range group {
			addM(&sums[group[0]], rows[j].Measure)
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i][0], groups[j][0]
		return rankedBefore(sums[a], sums[b], rows[a].Template, rows[b].Template, rankByCountThenBytes)
	})
	if len(groups) > TemplateMaxRows {
		rest := groups[countFirst:]
		sort.Slice(rest, func(i, j int) bool {
			a, b := rest[i][0], rest[j][0]
			return preferShare(sums[a], sums[b], rows[a].Template, rows[b].Template, total)
		})
	}
}

// Replace at most one redundant group per unseen large child. Exact per-rule
// tallies include groups whose leading segment varies across children.
func selectGroups(groups [][]int, rows []Row, indexes []int, branches map[string]*branchTally, total Measure) [][]int {
	if len(groups) <= TemplateMaxRows {
		return groups
	}
	if len(groups) < len(rows) {
		rankGroups(groups, rows, total)
	}
	if total.Partial() || total.Size <= 0 || len(branches) == 0 {
		return groups[:TemplateMaxRows]
	}
	selected := slices.Clone(groups[:TemplateMaxRows])
	type weight struct{ bytes, repeats int64 }
	weightOf := func(group []int) (w weight) {
		for _, j := range group {
			w.bytes += rows[j].Measure.Size
			w.repeats += repeats(rows[j])
		}
		return
	}
	inBranch := func(group []int, b *branchTally) (size int64) {
		for _, j := range group {
			size += b.matched.of(indexes[j]).Size
		}
		return
	}
	var large []*branchTally
	for _, b := range branches {
		if b.notable(total.Size) {
			large = append(large, b)
		}
	}
	covered := func(b *branchTally) int64 {
		var size int64
		for _, g := range selected {
			size += inBranch(g, b)
		}
		return size
	}
	var repeats int64
	for _, g := range selected {
		repeats += weightOf(g).repeats
	}
	for _, g := range groups[TemplateMaxRows:] {
		if !slices.ContainsFunc(large, func(b *branchTally) bool { return inBranch(g, b) > 0 && covered(b) == 0 }) {
			continue
		}
		w := weightOf(g)
		slot := -1
		var bestCost float64
		for j, old := range selected {
			v := weightOf(old)
			if v.bytes >= w.bytes || repeats-v.repeats+w.repeats < total.Count/2+total.Count%2 {
				continue
			}
			if slices.ContainsFunc(large, func(b *branchTally) bool {
				size := inBranch(old, b)
				return size > 0 && size == covered(b) && inBranch(g, b) == 0
			}) {
				continue
			}
			cost := float64(v.repeats)/float64(total.Count) + float64(v.bytes)/float64(total.Size)
			if slot < 0 || cost < bestCost {
				slot = j
				bestCost = cost
			}
		}
		if slot >= 0 {
			repeats += w.repeats - weightOf(selected[slot]).repeats
			selected[slot] = g
		}
	}
	return selected
}
