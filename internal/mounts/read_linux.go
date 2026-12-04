// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package mounts

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

// Supported reports whether Read can read this platform's mount table.
const Supported = true

// mountinfoPath is the mount table of the reading process's mount namespace.
const mountinfoPath = "/proc/self/mountinfo"

// Read reads this machine's mount table once and returns its proposal. It
// stats and statfs's only the mount points Propose inspects, and never opens
// or lists a directory.
func Read(ctx context.Context) ([]Entry, error) {
	data, err := os.ReadFile(mountinfoPath)
	if err != nil {
		return nil, err
	}
	table, err := ParseMountinfo(string(data))
	if err != nil {
		return nil, err
	}

	entries := Propose(table, func(path string) (Point, error) {
		if err := ctx.Err(); err != nil {
			return Point{}, err
		}

		return inspectPoint(path)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return entries, nil
}

// inspectPoint reports a mount point's device number without following a
// final symlink, and its space when it is a directory.
func inspectPoint(path string) (Point, error) {
	var status unix.Stat_t
	if err := unix.Lstat(path, &status); err != nil {
		return Point{}, err
	}
	point := Point{Device: uint64(status.Dev), Directory: status.Mode&unix.S_IFMT == unix.S_IFDIR}
	if !point.Directory {
		return point, nil
	}

	var space unix.Statfs_t
	if err := unix.Statfs(path, &space); err != nil {
		return Point{}, err
	}
	unit := uint64(space.Frsize)
	if unit == 0 {
		unit = uint64(space.Bsize)
	}
	point.Capacity = Capacity{
		TotalBytes:     space.Blocks * unit,
		FreeBytes:      space.Bfree * unit,
		AvailableBytes: space.Bavail * unit,
	}

	return point, nil
}

// VisibleTops reads this machine's mount table once and returns the mount
// points a path lookup reaches, with their kinds. It opens no directory.
func VisibleTops(context.Context) ([]Top, error) {
	data, err := os.ReadFile(mountinfoPath)
	if err != nil {
		return nil, err
	}
	table, err := ParseMountinfo(string(data))
	if err != nil {
		return nil, err
	}

	return visibleTops(table), nil
}
