// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package mounts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// ThisBootDisk reads the boot disk of the machine this process runs on.
type ThisBootDisk struct{}

// DataVolume returns the running system's boot Data volume when / is the
// sealed system of its volume group, and none otherwise. It reads the mount
// table once.
func (ThisBootDisk) DataVolume(context.Context) (DataVolume, error) {
	table, err := readVolumes()
	if err != nil {
		return DataVolume{}, err
	}

	return bootDataVolume(table), nil
}

// Firmlinks reads /usr/share/firmlinks and returns the firmlinks verified
// against dataVolume, the Data volume DataVolume listed, which the volume
// opened at its mount point must still be. Every spelling is opened one
// component at a time without following a symlink.
func (ThisBootDisk) Firmlinks(ctx context.Context, dataVolume DataVolume) ([]Firmlink, error) {
	text, err := os.ReadFile(firmlinksPath)
	if err != nil {
		return nil, &FirmlinkError{Reason: "the firmlinks file could not be read", Err: err}
	}
	firmlinks, err := ParseFirmlinkFile(string(text))
	if err != nil {
		return nil, err
	}

	root, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &FirmlinkError{Reason: "/ could not be opened", Err: err}
	}
	defer unix.Close(root)
	data, err := openDataVolume(root, dataVolume)
	if err != nil {
		return nil, err
	}
	defer unix.Close(data)

	var interrupted error
	kept, err := VerifyFirmlinks(firmlinks, dataVolume.ID, func(firmlink Firmlink) (DirectoryLookup, DirectoryLookup) {
		if interrupted = ctx.Err(); interrupted != nil {
			return DirectoryLookup{Err: interrupted}, DirectoryLookup{Err: interrupted}
		}
		return lookupDirectory(root, strings.TrimPrefix(firmlink.Source, "/")), lookupDirectory(data, firmlink.Target)
	})
	if interrupted != nil {
		return nil, interrupted
	}

	return kept, err
}

// openDataVolume opens the Data volume's mount point from root and confirms
// that it is the top of the volume the mount table listed.
func openDataVolume(root int, dataVolume DataVolume) (int, error) {
	descriptor, err := openRelative(root, strings.TrimPrefix(dataVolume.Point, "/"))
	if err != nil {
		return -1, &FirmlinkError{Reason: fmt.Sprintf("the Data volume at %s could not be opened", dataVolume.Point), Err: err}
	}
	var volume unix.Statfs_t
	if err := unix.Fstatfs(descriptor, &volume); err != nil {
		unix.Close(descriptor)
		return -1, &FirmlinkError{Reason: "the Data volume could not be inspected", Err: err}
	}
	if err := confirmDataVolume(dataVolume, unix.ByteSliceToString(volume.Mntonname[:]), volumeID(volume)); err != nil {
		unix.Close(descriptor)
		return -1, err
	}

	return descriptor, nil
}

// lookupDirectory opens path below the directory open as base and reports
// what it found, closing what it opened.
func lookupDirectory(base int, path string) DirectoryLookup {
	descriptor, err := openRelative(base, path)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return DirectoryLookup{Absent: true}
	}
	if err != nil {
		return DirectoryLookup{Err: err}
	}
	defer unix.Close(descriptor)

	var identity unix.Stat_t
	if err := unix.Fstat(descriptor, &identity); err != nil {
		return DirectoryLookup{Err: err}
	}
	var volume unix.Statfs_t
	if err := unix.Fstatfs(descriptor, &volume); err != nil {
		return DirectoryLookup{Err: err}
	}

	return DirectoryLookup{Device: uint64(identity.Dev), Inode: identity.Ino, Volume: volumeID(volume)}
}

// openRelative opens path below base one component at a time, as a
// directory and without following a symlink; a symlink component is ELOOP.
func openRelative(base int, path string) (int, error) {
	current, err := unix.Openat(base, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, component := range strings.Split(path, "/") {
		if component == "" {
			continue
		}
		next, err := unix.Openat(current, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(current)
		if err != nil {
			return -1, err
		}
		current = next
	}

	return current, nil
}

// volumeID identifies a volume by its filesystem ID, as Locate does.
func volumeID(volume unix.Statfs_t) string {
	return fmt.Sprintf("%x:%x", uint32(volume.Fsid.Val[0]), uint32(volume.Fsid.Val[1]))
}
