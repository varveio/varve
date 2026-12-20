// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import "slices"

// A sibling-widened literal can become a field only after recount. Combine
// disjoint tallies whose captures align, keeping complete paths in the wire
// predicate so the union cannot admit combinations absent from both rules.
// The files each route matched under a folder move with their route.
func mergeRecountTitles(models []*model, matched map[string]*routeMeasures) []*model {
	byTitle := map[string][]int{}
	for i, m := range models {
		if m.folder == nil {
			byTitle[m.row.Template] = append(byTitle[m.row.Template], i)
		}
	}
	to := make([]int, len(models))
	removed := make([]bool, len(models))
	changed := false
	for _, ids := range byTitle {
		if len(ids) < 2 {
			continue
		}
		slices.SortFunc(ids, func(i, j int) int {
			if preferModel(models[i], models[j], rankByCountThenBytes) {
				return -1
			}
			if preferModel(models[j], models[i], rankByCountThenBytes) {
				return 1
			}
			return 0
		})
		first := ids[0]
		primary := models[first]
		pred := primary.row.Rule
		for _, id := range ids[1:] {
			other := models[id]
			if !compatibleCaptures(primary, other) || len(pred.Alternatives)+len(other.row.Rule.Alternatives)+2 > FrozenRouteLimit {
				continue
			}
			pred.Alternatives = append(pred.Alternatives, other.path)
			pred.Alternatives = append(pred.Alternatives, other.row.Rule.Alternatives...)
			primary.group.merge(&other.group)
			removed[id] = true
			to[id] = first
			changed = true
		}
		primary.row = renderRow(primary.path, &primary.group)
		primary.row.Rule = pred
	}
	if !changed {
		return models
	}

	kept := models[:0]
	for i, m := range models {
		if !removed[i] {
			to[i] = len(kept)
			kept = append(kept, m)
		}
	}
	for i := range to {
		if removed[i] {
			to[i] = to[to[i]]
		}
	}
	for _, routes := range matched {
		routes.renumber(to)
	}
	return kept
}
