// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import "path"

// noParent is the parent key of a mount whose parent is not in the table:
// the root of the reading process's mount namespace.
const noParent = 0

// uncovered keeps the mounts a path lookup reaches, read from the mount tree
// rather than from row order, since a moved mount keeps its older row.
// Starting from the mounts whose parent is not in the table, a mount is
// reached when it is the last row among its parent's children at its mount
// point, no other child of that parent sits on an ancestor of its mount
// point, and its parent is reached and has nothing mounted over it at its
// own mount point; a mount with something mounted over it is replaced by the
// last such mount. The one exception is the namespace's root at /: the
// process's / still resolves to it, so a mount stacked at / over it is
// dropped instead. A table without a unique, non-zero ID for every mount is
// kept whole.
func uncovered(table []Mount) []Mount {
	children, ok := mountChildren(table)
	if !ok {
		return table
	}

	reached := make([]bool, len(table))
	reachRoots(table, children, reached)

	result := make([]Mount, 0, len(table))
	for index, mount := range table {
		if reached[index] {
			result = append(result, mount)
		}
	}

	return result
}

// mountChildren lists each mount's children by parent ID, in row order, and
// the namespace's roots under noParent. It fails when an ID is zero or
// repeated.
func mountChildren(table []Mount) (map[int][]int, bool) {
	ids := make(map[int]bool, len(table))
	for _, mount := range table {
		if mount.ID == noParent || ids[mount.ID] {
			return nil, false
		}
		ids[mount.ID] = true
	}

	children := make(map[int][]int, len(table))
	for index, mount := range table {
		parent := mount.ParentID
		if !ids[parent] || parent == mount.ID {
			parent = noParent
		}
		children[parent] = append(children[parent], index)
	}

	return children, true
}

// reachRoots marks the namespace's roots and what a lookup reaches below
// them. A root at / is reached whatever is stacked on it at /, and the
// stacked mounts are left out with everything on them.
func reachRoots(table []Mount, children map[int][]int, reached []bool) {
	for _, index := range holders(table, children[noParent]) {
		if table[index].Point != "/" {
			reach(table, children, []int{index}, reached)
			continue
		}

		var below []int
		for _, child := range children[table[index].ID] {
			if table[child].Point != "/" {
				below = append(below, child)
			}
		}
		reached[index] = true
		reach(table, children, below, reached)
	}
}

// reach marks the mounts a lookup reaches through siblings, the children of
// one reached mount, and below them.
func reach(table []Mount, children map[int][]int, siblings []int, reached []bool) {
	for _, index := range holders(table, siblings) {
		top := index
		for {
			over := holders(table, atPoint(table, children[table[top].ID], table[top].Point))
			if len(over) == 0 {
				break
			}
			top = over[0]
		}

		reached[top] = true
		reach(table, children, children[table[top].ID], reached)
	}
}

// holders keeps the siblings that hold their mount point: the last row at
// each point, unless another sibling sits on an ancestor of it.
func holders(table []Mount, siblings []int) []int {
	last := make(map[string]int, len(siblings))
	for _, index := range siblings {
		last[table[index].Point] = index
	}

	var result []int
	for _, index := range siblings {
		point := table[index].Point
		if last[point] == index && !belowAnother(last, point) {
			result = append(result, index)
		}
	}

	return result
}

// atPoint keeps the mounts of indexes whose mount point is point.
func atPoint(table []Mount, indexes []int, point string) []int {
	var result []int
	for _, index := range indexes {
		if table[index].Point == point {
			result = append(result, index)
		}
	}

	return result
}

// belowAnother reports whether a strict ancestor of point is in points.
func belowAnother(points map[string]int, point string) bool {
	for point != "/" && point != "." && point != "" {
		point = path.Dir(point)
		if _, ok := points[point]; ok {
			return true
		}
	}

	return false
}
