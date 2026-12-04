// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

// Top is a mount point a path lookup reaches, and what kind of mount it is.
type Top struct {
	Point string
	Kind  Kind
}

// visibleTops are the mount points of table a path lookup reaches, in
// table order, before any filtering or merging of the proposal.
func visibleTops(table []Mount) []Top {
	reached := uncovered(table)
	tops := make([]Top, 0, len(reached))
	for _, mount := range reached {
		tops = append(tops, Top{Point: mount.Point, Kind: kindOf(mount)})
	}

	return tops
}

// macOSTops are the volumes of a macOS mount table, each a top a path
// lookup reaches.
func macOSTops(table []Volume) []Top {
	tops := make([]Top, 0, len(table))
	for _, volume := range table {
		kind := KindLocal
		switch {
		case fuseMacOS(volume.Type):
			kind = KindFUSE
		case !volume.Flags.Local:
			kind = KindNetwork
		}
		tops = append(tops, Top{Point: volume.Point, Kind: kind})
	}

	return tops
}
