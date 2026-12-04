// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"sort"
)

func rankedBefore(a, b Measure, sa, sb, rank string) bool {
	switch rank {
	case "blended":
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		fallthrough
	case "bytes":
		if a.Sizeless() != b.Sizeless() {
			return !a.Sizeless()
		}
		if !a.Sizeless() && a.Size != b.Size {
			return a.Size > b.Size
		}
	}
	return sa < sb
}

// Preserve discovery indexes for per-folder tallies.
func rankRows(models []*model, total Measure) []int {
	order := make([]int, len(models))
	for i := range models {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return preferModel(models[order[i]], models[order[j]], "blended")
	})
	if len(order) > TemplateMaxRows {
		rest := order[TemplateMaxRows-3:]
		sort.Slice(rest, func(i, j int) bool {
			a, b := models[rest[i]].row, models[rest[j]].row
			if total.Count > 0 && total.Size > 0 && !total.Partial() {
				left := float64(a.Measure.Count)/float64(total.Count) + float64(a.Measure.Size)/float64(total.Size)
				right := float64(b.Measure.Count)/float64(total.Count) + float64(b.Measure.Size)/float64(total.Size)
				if left != right {
					return left > right
				}
			}
			return rankedBefore(a.Measure, b.Measure, a.Template, b.Template, "blended")
		})
	}
	return order
}

// Replace at most one redundant group per unseen large child. Exact per-rule
// tallies include groups whose leading segment varies across children.
func selectGroups(groups [][]int, rows []Row, indexes []int, branches map[string]*branchTally, total Measure) [][]int {
	n := min(len(groups), TemplateMaxRows)
	selected := slices.Clone(groups[:n])
	if len(groups) == n || total.Partial() || total.Size <= 0 {
		return selected
	}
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
	for _, g := range groups[n:] {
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
