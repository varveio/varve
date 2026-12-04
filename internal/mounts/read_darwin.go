// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package mounts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Supported reports whether Read can read this platform's mount table.
const Supported = true

// Each pair fails to compile unless symlinkNames's record layout matches
// unix.Dirent: a constant uintptr cannot be negative.
const (
	_ = unsafe.Offsetof(unix.Dirent{}.Reclen) - direntReclen
	_ = direntReclen - unsafe.Offsetof(unix.Dirent{}.Reclen)
	_ = unsafe.Offsetof(unix.Dirent{}.Namlen) - direntNamlen
	_ = direntNamlen - unsafe.Offsetof(unix.Dirent{}.Namlen)
	_ = unsafe.Offsetof(unix.Dirent{}.Type) - direntType
	_ = direntType - unsafe.Offsetof(unix.Dirent{}.Type)
	_ = unsafe.Offsetof(unix.Dirent{}.Name) - direntName
	_ = direntName - unsafe.Offsetof(unix.Dirent{}.Name)
	_ = uint8(unix.DT_LNK - direntSymlink)
	_ = uint8(direntSymlink - unix.DT_LNK)
)

// firmlinksPath lists the folders of the sealed system that lead into the
// Data volume.
const firmlinksPath = "/usr/share/firmlinks"

// Read reads this machine's mount table once and returns its proposal. It
// lstats only the mount points of local volumes that were neither
// automounted nor FUSE, reads /usr/share/firmlinks and, when no volume is
// mounted at /Volumes and no network or FUSE volume inside it, the symlinks
// in /Volumes. It never opens or lists a directory inside a volume.
func Read(ctx context.Context) ([]Entry, error) {
	table, err := readVolumes()
	if err != nil {
		return nil, err
	}
	firmlinks, err := readFirmlinks()
	if err != nil {
		return nil, err
	}
	var links map[string]string
	if readsVolumesFolder(table) {
		links, err = readVolumeLinks()
		if err != nil {
			return nil, err
		}
	}

	entries := ProposeMacOS(table, firmlinks, links, func(path string) (Point, error) {
		if err := ctx.Err(); err != nil {
			return Point{}, err
		}

		return inspectMacOSPoint(path)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return entries, nil
}

// readVolumes reads the mount table without asking any filesystem to
// refresh its figures, so a dead network mount cannot hang it. The first
// call only counts the mounts; the room left over takes in a mount added
// between the two calls.
func readVolumes() ([]Volume, error) {
	count, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}

	raw := make([]unix.Statfs_t, count+8)
	count, err = unix.Getfsstat(raw, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}

	table := make([]Volume, 0, count)
	for _, item := range raw[:count] {
		table = append(table, volumeOf(item))
	}

	return table, nil
}

// volumeOf converts one getfsstat entry.
func volumeOf(item unix.Statfs_t) Volume {
	unit := uint64(item.Bsize)

	return Volume{
		Point:  unix.ByteSliceToString(item.Mntonname[:]),
		Source: unix.ByteSliceToString(item.Mntfromname[:]),
		Type:   unix.ByteSliceToString(item.Fstypename[:]),
		ID:     volumeID(item),
		Flags: VolumeFlags{
			Local:       item.Flags&unix.MNT_LOCAL != 0,
			Removable:   item.Flags&unix.MNT_REMOVABLE != 0,
			Root:        item.Flags&unix.MNT_ROOTFS != 0,
			DontBrowse:  item.Flags&unix.MNT_DONTBROWSE != 0,
			Automounted: item.Flags&unix.MNT_AUTOMOUNTED != 0,
			Data:        item.Flags_ext&unix.MNT_EXT_ROOT_DATA_VOL != 0,
			ReadOnly:    item.Flags&unix.MNT_RDONLY != 0,
		},
		Capacity: Capacity{
			TotalBytes:     item.Blocks * unit,
			FreeBytes:      item.Bfree * unit,
			AvailableBytes: item.Bavail * unit,
		},
	}
}

// readFirmlinks reads the firmlink paths; a Mac without the file has none.
func readFirmlinks() ([]string, error) {
	data, err := os.ReadFile(firmlinksPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return ParseFirmlinks(string(data)), nil
}

// readVolumeLinks maps each symlink in /Volumes to its target. It reads the
// folder's raw directory records, which carry each entry's type, and reads
// each symlink; it never stats an entry, which could enter a volume mounted
// there.
func readVolumeLinks() (map[string]string, error) {
	folder, err := unix.Open(volumesFolder, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(folder)

	links := make(map[string]string)
	buffer := make([]byte, 64<<10)
	for {
		count, err := unix.ReadDirent(folder, buffer)
		if err != nil {
			return nil, err
		}
		if count == 0 {
			return links, nil
		}

		for _, name := range symlinkNames(buffer[:count]) {
			target, err := os.Readlink(filepath.Join(volumesFolder, name))
			if err != nil {
				continue
			}
			links[name] = target
		}
	}
}

// inspectMacOSPoint reports a mount point's device number without following
// a final symlink. The table already carries its space.
func inspectMacOSPoint(path string) (Point, error) {
	var status unix.Stat_t
	if err := unix.Lstat(path, &status); err != nil {
		return Point{}, err
	}

	return Point{
		Device:    uint64(status.Dev),
		Directory: status.Mode&unix.S_IFMT == unix.S_IFDIR,
	}, nil
}

// VisibleTops reads this machine's mount table once and returns every
// volume's mount point with its kind. It opens no directory.
func VisibleTops(context.Context) ([]Top, error) {
	table, err := readVolumes()
	if err != nil {
		return nil, err
	}

	return macOSTops(table), nil
}
