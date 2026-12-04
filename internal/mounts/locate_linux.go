// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package mounts

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// Locate returns where opened, the directory at the absolute path
// directory with no symlink in it, is: the mount a path lookup of directory
// reaches in the process's mount table, and its path within that mount.
// The mount is confirmed on the opened directory, by the mount ID it
// reports, or, on a kernel that reports none, by its device against the
// mount table's; a mismatch is ErrUnverified.
func Locate(ctx context.Context, opened *os.File, directory string) (Location, error) {
	data, err := os.ReadFile(mountinfoPath)
	if err != nil {
		return Location{}, err
	}
	table, err := ParseMountinfo(string(data))
	if err != nil {
		return Location{}, err
	}
	if err := ctx.Err(); err != nil {
		return Location{}, err
	}

	mount, relative, ok := locateIn(table, directory)
	if !ok {
		return Location{}, ErrUnverified
	}
	if err := confirmMount(opened, mount); err != nil {
		return Location{}, err
	}

	return Location{Point: mount.Point, Path: relative, Mount: strconv.Itoa(mount.ID)}, nil
}

// confirmMount checks that the opened directory is on mount.
func confirmMount(opened *os.File, mount Mount) error {
	var status unix.Statx_t
	if err := unix.Statx(int(opened.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &status); err != nil {
		return fmt.Errorf("inspect folder: %w", err)
	}
	if status.Mask&unix.STATX_MNT_ID != 0 {
		if status.Mnt_id != uint64(mount.ID) {
			return ErrUnverified
		}
		return nil
	}

	if mount.Device != fmt.Sprintf("%d:%d", status.Dev_major, status.Dev_minor) {
		return ErrUnverified
	}
	return nil
}
