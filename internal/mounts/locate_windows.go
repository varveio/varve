// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package mounts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/winhandle"
)

// Locate returns the volume and path within it for an opened directory
// at directory, an absolute native path with no link in it. The volume may
// be a drive, a share, or a volume mounted in a folder. The path within
// the volume is read from the handle. The volume's top is that many
// components above directory.
// The top must be the root of the same volume, by its GUID name where it
// has one and by its serial number always, or the answer is ErrUnverified.
// Mount is the volume's GUID name, or for a share the volume's serial
// number.
func Locate(ctx context.Context, opened *os.File, directory string) (Location, error) {
	handle := windows.Handle(opened.Fd())
	volume, within, err := openedVolume(handle)
	if err != nil {
		return Location{}, err
	}

	var serial uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, &serial, nil, nil, nil, 0); err != nil {
		return Location{}, fmt.Errorf("inspect folder: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Location{}, err
	}

	point, ok := pointAbove(filepath.Clean(directory), len(within))
	if !ok {
		return Location{}, ErrUnverified
	}
	if err := confirmVolume(point, volume, serial); err != nil {
		return Location{}, err
	}

	mount := volume
	if mount == "" {
		mount = fmt.Sprintf("%08x", serial)
	}
	relative := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(filepath.Clean(directory), point)), "/")
	return Location{Point: point, Path: relative, Mount: mount}, nil
}

// openedVolume reads, from the opened handle, the GUID name of the volume it
// is on ("" on a share, which has none) and its components within that
// volume.
func openedVolume(handle windows.Handle) (string, []string, error) {
	final, err := winhandle.FinalPath(handle, winhandle.VolumeNameGUID, winhandle.KeepPrefix)
	if err == nil {
		volume, rest, ok := winhandle.SplitVolumeGUIDPath(final)
		if !ok {
			return "", nil, ErrUnverified
		}
		return volume, splitComponents(rest), nil
	}

	final, err = winhandle.FinalPath(handle, winhandle.VolumeNameDOS, winhandle.KeepPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("inspect folder: %w", err)
	}
	share, ok := strings.CutPrefix(final, `\\?\UNC\`)
	if !ok {
		return "", nil, ErrUnverified
	}
	parts := splitComponents(share)
	if len(parts) < 2 {
		return "", nil, ErrUnverified
	}
	return "", parts[2:], nil
}

// splitComponents splits a backslash-separated path within a volume into
// its components, none for the volume's root.
func splitComponents(path string) []string {
	path = strings.Trim(path, `\`)
	if path == "" {
		return nil
	}
	return strings.Split(path, `\`)
}

// pointAbove is the directory count components above directory, which
// must still be below its drive or share root or be that root.
func pointAbove(directory string, count int) (string, bool) {
	point := directory
	for range count {
		parent := filepath.Dir(point)
		if parent == point {
			return "", false
		}
		point = parent
	}
	return point, true
}

// confirmVolume checks that point is the root of the volume the opened
// directory is on: by the GUID name the system gives the volume mounted
// there, when the volume has one, and by its serial number.
func confirmVolume(point, volume string, serial uint32) error {
	root, err := windows.UTF16PtrFromString(strings.TrimSuffix(point, `\`) + `\`)
	if err != nil {
		return ErrUnverified
	}
	if volume != "" {
		name := make([]uint16, windows.MAX_PATH)
		if err := windows.GetVolumeNameForVolumeMountPoint(root, &name[0], uint32(len(name))); err != nil {
			return errors.Join(ErrUnverified, err)
		}
		if !strings.EqualFold(windows.UTF16ToString(name), volume) {
			return ErrUnverified
		}
	}

	var rootSerial uint32
	if err := windows.GetVolumeInformation(root, nil, 0, &rootSerial, nil, nil, nil, 0); err != nil {
		return errors.Join(ErrUnverified, err)
	}
	if rootSerial != serial {
		return ErrUnverified
	}
	return nil
}
