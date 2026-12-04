// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

// Supported reports whether Read can read this platform's mount table.
const Supported = true

// Read reports the mounted volumes and mapped drives without opening or
// walking any directory. It queries capacity only for local volumes.
func Read(ctx context.Context) ([]Entry, error) {
	table, err := readWindowsMounts(ctx)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(table))
	representatives := windowsMountRepresentatives(table)
	points := make(map[string]int, len(table))
	for _, mount := range table {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		entry := Entry{
			Mount:      Mount{Point: mount.point, Source: mount.volume, Root: "/"},
			Kind:       mount.kind,
			Suggestion: Unticked,
		}
		if representatives[mount.volume] != mount.point {
			entry.System = true
		} else {
			describeWindowsMount(&entry)
		}

		for parent := filepath.Dir(entry.Point); parent != entry.Point; parent = filepath.Dir(parent) {
			if index, ok := points[strings.ToLower(parent)]; ok {
				ancestor := &entries[index]
				entry.Under = ancestor.Point
				if entry.Source == ancestor.Source {
					entry.CountedIn = ancestor.Point
				} else {
					ancestor.MountsLeftOut++
				}
				break
			}
			if filepath.Dir(parent) == parent {
				break
			}
		}
		points[strings.ToLower(entry.Point)] = len(entries)
		entries = append(entries, entry)
	}

	return entries, nil
}

// VisibleTops reports native mount paths and their kinds without asking for
// labels, capacity or directory contents.
func VisibleTops(ctx context.Context) ([]Top, error) {
	table, err := readWindowsMounts(ctx)
	if err != nil {
		return nil, err
	}

	tops := make([]Top, 0, len(table))
	for _, mount := range table {
		tops = append(tops, Top{Point: mount.point, Kind: mount.kind})
	}
	return tops, nil
}

func readWindowsMounts(ctx context.Context) ([]windowsMount, error) {
	table, err := windowsVolumeMounts(ctx)
	if err != nil {
		return nil, err
	}
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("read logical drives: %w", err)
	}

	// The volume manager's paths already include local drive letters.
	// This pass adds mapped drives, without treating SUBST aliases as volumes.
	for index := range 26 {
		if drives&(1<<index) == 0 {
			continue
		}
		root := []uint16{uint16('A' + index), ':', '\\', 0}
		if windows.GetDriveType(&root[0]) == windows.DRIVE_REMOTE {
			point := windows.UTF16ToString(root)
			table = append(table, windowsMount{point: point, volume: point, kind: KindNetwork})
		}
	}
	slices.SortFunc(table, func(a, b windowsMount) int {
		return comparePaths(filepath.ToSlash(strings.ToLower(a.point)), filepath.ToSlash(strings.ToLower(b.point)))
	})
	return table, ctx.Err()
}

func windowsVolumeMounts(ctx context.Context) ([]windowsMount, error) {
	var name [windows.MAX_PATH]uint16
	find, err := windows.FindFirstVolume(&name[0], uint32(len(name)))
	if err != nil {
		return nil, fmt.Errorf("begin volume enumeration: %w", err)
	}
	defer windows.FindVolumeClose(find)

	var table []windowsMount
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		paths, err := windowsVolumePaths(&name[0])
		if err != nil {
			return nil, fmt.Errorf("read mount points for %s: %w", windows.UTF16ToString(name[:]), err)
		}
		kind := KindLocal
		if windows.GetDriveType(&name[0]) == windows.DRIVE_RAMDISK {
			kind = KindMemory
		}
		volume := windows.UTF16ToString(name[:])
		for _, path := range paths {
			table = append(table, windowsMount{point: filepath.Clean(path), volume: volume, kind: kind})
		}

		err = windows.FindNextVolume(find, &name[0], uint32(len(name)))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return table, nil
		}
		if err != nil {
			return nil, fmt.Errorf("continue volume enumeration: %w", err)
		}
	}
}

func windowsVolumePaths(volume *uint16) ([]string, error) {
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		var needed uint32
		err := windows.GetVolumePathNamesForVolumeName(volume, &buffer[0], uint32(len(buffer)), &needed)
		if errors.Is(err, windows.ERROR_MORE_DATA) && needed > uint32(len(buffer)) {
			buffer = make([]uint16, needed)
			continue
		}
		if err != nil {
			return nil, err
		}

		var paths []string
		for end := slices.Index(buffer, 0); end > 0; end = slices.Index(buffer, 0) {
			paths = append(paths, windows.UTF16ToString(buffer[:end]))
			buffer = buffer[end+1:]
		}
		return paths, nil
	}
}

func describeWindowsMount(entry *Entry) {
	if entry.Kind == KindNetwork {
		entry.MarkerSuggestion = markerSuggestion(*entry, false)
		return
	}
	if entry.Kind != KindLocal {
		return
	}

	// Use the GUID path so a letter reassigned during the report cannot
	// supply metadata for the volume that previously occupied it.
	root, err := windows.UTF16PtrFromString(entry.Source)
	if err != nil {
		return
	}

	driveType := windows.GetDriveType(root)
	entry.Suggestion = windowsSetupSuggestion(driveType)

	var name, fsType [windows.MAX_PATH]uint16
	var flags uint32
	if err := windows.GetVolumeInformation(root, &name[0], uint32(len(name)), nil, nil, &flags, &fsType[0], uint32(len(fsType))); err != nil {
		// Keep the mount visible even if the medium cannot be read.
		return
	}

	entry.Name = windows.UTF16ToString(name[:])
	entry.Type = windows.UTF16ToString(fsType[:])
	entry.ReadOnly = flags&windows.FILE_READ_ONLY_VOLUME != 0
	entry.MarkerSuggestion = markerSuggestion(*entry, driveType == windows.DRIVE_REMOVABLE)

	var capacity Capacity
	err = windows.GetDiskFreeSpaceEx(root, &capacity.AvailableBytes, &capacity.TotalBytes, &capacity.FreeBytes)
	if err == nil && capacity.TotalBytes != 0 {
		entry.Capacity = &capacity
	}
}
