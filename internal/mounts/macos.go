// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"encoding/binary"
	"fmt"
	"path"
	"strings"
)

// Volume is one entry of a macOS mount table, as getfsstat returns it.
type Volume struct {
	// Point is the absolute mount point.
	Point string

	// Source is the mounted source, such as /dev/disk3s5, and Type the
	// filesystem type.
	Source string
	Type   string

	// ID is the volume's filesystem ID, as Location.Mount spells it.
	ID string

	Flags VolumeFlags

	// Capacity is the space getfsstat reported with the table.
	Capacity Capacity
}

// VolumeFlags are the mount flags the macOS proposal reads.
type VolumeFlags struct {
	// Local is MNT_LOCAL: the volume is stored on this machine.
	Local bool

	// Removable is MNT_REMOVABLE: Darwin marks external and virtual disk
	// mounts but not media in a built-in reader.
	Removable bool

	// Root is MNT_ROOTFS: the volume is mounted at /.
	Root bool

	// DontBrowse is MNT_DONTBROWSE: Finder does not show the volume.
	DontBrowse bool

	// Automounted is MNT_AUTOMOUNTED: the automounter mounted the volume.
	Automounted bool

	// Data is MNT_EXT_ROOT_DATA_VOL: the volume is the boot disk's Data
	// volume.
	Data bool

	// ReadOnly is MNT_RDONLY: the volume is mounted read-only.
	ReadOnly bool
}

// volumesFolder is where macOS mounts the volumes Finder shows.
const volumesFolder = "/Volumes"

// ProposeMacOS classifies a macOS mount table. firmlinks are the paths of
// /usr/share/firmlinks, each of which leads into the Data volume, and
// volumeLinks maps each symlink in /Volumes to its target; it is read only
// when readsVolumesFolder allows. inspect is called only for local volumes
// that were not automounted and are not FUSE; its capacity is unused, since
// the table carries it.
//
// The boot volume and its Data volume are one entry at the Data volume's
// mount point, which leaves the sealed system out. A mount point inside the
// Data volume, by its own spelling or through a firmlink, is under that
// entry and sorts there.
func ProposeMacOS(table []Volume, firmlinks []string, volumeLinks map[string]string, inspect Inspector) []Entry {
	boot, rest := bootVolume(table)

	var candidates []candidate
	var points []visiblePoint
	if boot != nil {
		item, ok := bootCandidate(*boot, volumeLinks, inspect)
		if ok {
			candidates = append(candidates, item)
		}
	}
	for _, volume := range rest {
		tree := volume.Point
		if boot != nil {
			tree = dataSpelling(boot.Point, firmlinks, volume.Point)
		}

		item, ok := volumeCandidate(volume, inspect)
		point := visiblePoint{tree: tree}
		if ok && item.inspected {
			point.inspected = true
			point.device = item.point.Device
		}
		points = append(points, point)
		if !ok {
			continue
		}
		item.tree = tree
		candidates = append(candidates, item)
	}

	sortByTree(candidates)
	placeInTree(candidates, points)
	suggestMacOS(candidates)

	return entriesOf(candidates)
}

// bootVolume returns the Data volume and the table without it and the
// volume mounted at /. Without a Data volume it returns nil and the whole
// table, and / is an ordinary volume.
func bootVolume(table []Volume) (*Volume, []Volume) {
	data := -1
	for index, volume := range table {
		if volume.Flags.Data {
			data = index
			break
		}
	}
	if data < 0 {
		return nil, table
	}

	rest := make([]Volume, 0, len(table))
	for index, volume := range table {
		if index != data && !volume.Flags.Root {
			rest = append(rest, volume)
		}
	}

	return &table[data], rest
}

// bootCandidate makes the boot disk's entry from its Data volume, named
// after the symlink in /Volumes that leads to /.
func bootCandidate(data Volume, volumeLinks map[string]string, inspect Inspector) (candidate, bool) {
	item, ok := inspectedCandidate(data, inspect)
	if !ok {
		return candidate{}, false
	}

	for name, target := range volumeLinks {
		if target == "/" && (item.entry.Name == "" || name < item.entry.Name) {
			item.entry.Name = name
		}
	}
	item.entry.LeftOut = SealedSystem

	return item, true
}

// volumeCandidate drops a volume that is never listed and inspects a local
// one. It lists a FUSE volume, whatever its flags, and a network volume
// without inspecting them, and keeps a volume Finder does not show as an
// uninspected System entry.
func volumeCandidate(volume Volume, inspect Inspector) (candidate, bool) {
	if neverListedMacOS(volume) {
		return candidate{}, false
	}

	mount := Mount{Point: volume.Point, Type: volume.Type, Source: volume.Source, ReadOnly: volume.Flags.ReadOnly}
	kind := KindLocal
	switch {
	case fuseMacOS(volume.Type):
		kind = KindFUSE
	case !volume.Flags.Local:
		kind = KindNetwork
	}
	if kind != KindLocal || volume.Flags.DontBrowse {
		entry := Entry{Mount: mount, Kind: kind, System: volume.Flags.DontBrowse}
		return candidate{entry: entry, tree: volume.Point}, true
	}

	return inspectedCandidate(volume, inspect)
}

// fuseMacOS reports a FUSE filesystem type, such as macfuse or osxfuse,
// which may carry MNT_LOCAL while its server is remote.
func fuseMacOS(fstype string) bool {
	return fstype == "macfuse" || fstype == "osxfuse" || strings.HasPrefix(fstype, "fuse")
}

// readsVolumesFolder reports whether reading the names in /Volumes is safe:
// no volume is mounted at /Volumes itself. A volume mounted inside it is only
// a name in that folder: the names are read without a stat of any entry, and
// only a symlink there is read further.
func readsVolumesFolder(table []Volume) bool {
	for _, volume := range table {
		if volume.Point == volumesFolder {
			return false
		}
	}

	return true
}

// The layout of a Darwin directory record (struct dirent with 64-bit inode
// numbers) as ReadDirent fills a buffer with it, little-endian on every Mac.
// read_darwin.go checks these offsets against unix.Dirent when it compiles.
const (
	direntReclen  = 16
	direntNamlen  = 18
	direntType    = 20
	direntName    = 21
	direntSymlink = 10 // DT_LNK
)

// symlinkNames returns the names of the records in a buffer of Darwin
// directory records whose type is symlink. It reads only what each record
// carries: a record of any other type, or of unknown type, is skipped, so
// nothing need stat an entry to learn its type.
func symlinkNames(buffer []byte) []string {
	var names []string
	for len(buffer) > direntName {
		length := int(binary.LittleEndian.Uint16(buffer[direntReclen:]))
		if length <= direntName || length > len(buffer) {
			break
		}
		record := buffer[:length]
		buffer = buffer[length:]

		nameLength := int(binary.LittleEndian.Uint16(record[direntNamlen:]))
		if record[direntType] != direntSymlink || direntName+nameLength > length {
			continue
		}
		names = append(names, string(record[direntName:direntName+nameLength]))
	}

	return names
}

// inspectedCandidate lists a local volume whose mount point is a directory.
func inspectedCandidate(volume Volume, inspect Inspector) (candidate, bool) {
	point, err := inspect(volume.Point)
	if err != nil || !point.Directory {
		return candidate{}, false
	}
	point.Capacity = volume.Capacity

	mount := Mount{Point: volume.Point, Type: volume.Type, Source: volume.Source, ReadOnly: volume.Flags.ReadOnly}
	if within(volumesFolder, volume.Point) {
		mount.Name = path.Base(volume.Point)
	}

	suggestion := Unticked
	if !volume.Flags.Removable && diskOf(volume.Source) != volume.Source {
		suggestion = Ticked
	}

	return candidate{
		entry:     Entry{Mount: mount, Kind: KindLocal, Suggestion: suggestion},
		tree:      volume.Point,
		inspected: true,
		point:     point,
	}, true
}

// neverListedMacOS reports a volume that is not anyone's storage: the device
// and automount filesystems, an automounted volume, or one of zero size.
func neverListedMacOS(volume Volume) bool {
	return volume.Type == "devfs" ||
		volume.Type == "autofs" ||
		volume.Flags.Automounted ||
		volume.Capacity.TotalBytes == 0
}

// ParseFirmlinks reads the text of /usr/share/firmlinks: one firmlink per
// line, its path on the system volume, a tab, then its path inside the Data
// volume. It returns the system volume paths.
func ParseFirmlinks(data string) []string {
	var paths []string
	for _, line := range strings.Split(data, "\n") {
		firmlink, _, _ := strings.Cut(line, "\t")
		if strings.HasPrefix(firmlink, "/") {
			paths = append(paths, firmlink)
		}
	}

	return paths
}

// Firmlink is one line of /usr/share/firmlinks: a folder of the sealed
// system volume that leads into the Data volume.
type Firmlink struct {
	// Source is its absolute path on the system volume, such as /Users.
	Source string

	// Target is its path within the Data volume, such as Users.
	Target string
}

// ParseFirmlinkPairs reads the text of /usr/share/firmlinks into its
// firmlinks, each a system volume path and its path within the Data volume.
func ParseFirmlinkPairs(data string) []Firmlink {
	var firmlinks []Firmlink
	for _, line := range strings.Split(data, "\n") {
		source, target, found := strings.Cut(line, "\t")
		target = strings.Trim(target, "/")
		if found && strings.HasPrefix(source, "/") && target != "" {
			firmlinks = append(firmlinks, Firmlink{Source: source, Target: target})
		}
	}

	return firmlinks
}

// pathOnVolume is directory's path within the volume mounted at point: the
// rest of directory below point when point contains it, and otherwise,
// for directory beneath a firmlink, its path within the Data volume. It
// reports false when neither spells it; the caller verifies the spelling.
func pathOnVolume(point, directory string, firmlinks []Firmlink) (string, bool) {
	if inTree(point, directory) {
		return relativeWithin(point, directory), true
	}
	for _, firmlink := range firmlinks {
		if !inTree(firmlink.Source, directory) {
			continue
		}
		rest := relativeWithin(firmlink.Source, directory)
		if rest == "" {
			return firmlink.Target, true
		}

		return firmlink.Target + "/" + rest, true
	}

	return "", false
}

// locateOnVolume is the path within the volume mounted at point of the
// directory opened at directory. It is spelled from reportedPath, the path
// the system reports for the opened directory (F_GETPATH), never from
// directory as the caller typed it: on a case-insensitive volume a folder
// typed in another case is then found, and in the disk's spelling. The
// spelling counts only when sameDirectory confirms it names the opened
// directory; anything else is ErrUnverified.
func locateOnVolume(point, directory string, firmlinks []Firmlink, reportedPath func(directory string) (string, error), sameDirectory func(spelling string) bool) (string, error) {
	reported, err := reportedPath(directory)
	if err != nil {
		return "", fmt.Errorf("inspect folder: %w", err)
	}

	relative, ok := pathOnVolume(point, reported, firmlinks)
	if !ok || !sameDirectory(path.Join(point, relative)) {
		return "", ErrUnverified
	}

	return relative, nil
}

// dataSpelling spells a mount point inside the Data volume mounted at data:
// a point that begins with a firmlink is reached through it, and any other
// point is returned unchanged.
func dataSpelling(data string, firmlinks []string, point string) string {
	for _, firmlink := range firmlinks {
		if inTree(firmlink, point) {
			return data + point
		}
	}

	return point
}

// suggestMacOS ticks the boot Data entry and retains fixed-disk suggestions
// for local, non-System volumes that no other entry counts. It suggests a
// marker for every eligible local volume except the boot entry. Volumes in
// an APFS container share capacity, so it assigns capacity to one
// non-System entry per disk, preferring the boot entry and then the first
// in order.
func suggestMacOS(candidates []candidate) {
	for index := range candidates {
		entry := &candidates[index].entry
		switch {
		case entry.LeftOut == SealedSystem:
			entry.Suggestion = Ticked
		case entry.Suggestion != Ticked || entry.Kind != KindLocal || entry.System || entry.CountedIn != "":
			entry.Suggestion = Unticked
		}
		entry.MarkerSuggestion = markerSuggestion(*entry, entry.Kind == KindLocal && entry.Point != "/")
	}

	disks := make(map[string]bool, len(candidates))
	for _, boot := range []bool{true, false} {
		for index := range candidates {
			item := &candidates[index]
			if item.entry.Kind != KindLocal || item.entry.System || (item.entry.LeftOut == SealedSystem) != boot {
				continue
			}

			disk := diskOf(item.entry.Source)
			if !disks[disk] {
				disks[disk] = true
				capacity := item.point.Capacity
				item.entry.Capacity = &capacity
			}
		}
	}
}

// diskOf names the disk of a volume's source: /dev/disk3s5 and /dev/disk3s7
// are both disk3. A source of another form is its own disk.
func diskOf(source string) string {
	name, ok := strings.CutPrefix(source, "/dev/disk")
	if !ok {
		return source
	}

	digits := 0
	for digits < len(name) && name[digits] >= '0' && name[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return source
	}

	return "disk" + name[:digits]
}
