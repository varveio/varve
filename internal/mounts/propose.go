// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package mounts reads this machine's mounts. It proposes which mounts to
// add as Filesystems, read from the mount table: the proposal scans no tree,
// opens no directory and registers nothing, and it inspects a mount point only
// when the mount is local storage, a folder shared from a host, or memory, so
// a dead network or FUSE mount cannot hang it. And it finds the mount one
// directory is on (Locate), opening only that directory.
package mounts

import (
	"path"
	"slices"
	"strings"
)

// Mount is one entry of the mount table.
type Mount struct {
	// ID and ParentID are the mount table's mount ID and the ID of the mount
	// it is mounted on; zero when the platform gives none.
	ID       int
	ParentID int

	// Point is the absolute mount point.
	Point string

	// Root is the subtree of the source mounted at Point; "/" mounts it whole.
	Root string

	// Device is the mount table's major:minor. It tells apart two mounts of
	// the same source name, such as two tmpfs mounts; it is not the device
	// number stat reports, which differs on btrfs.
	Device string

	// Type is the filesystem type and Source the mounted source, as the mount
	// table gives them.
	Type   string
	Source string

	// Options are the superblock options, comma-separated, as the mount
	// table gives them.
	Options string

	// ReadOnly reports a mount that is read-only now: on Linux "ro" in the
	// mount's own options or its superblock's, on macOS MNT_RDONLY.
	ReadOnly bool

	// Name is a display name for the mount, such as a volume's name; empty
	// when the platform gives none, as on Linux.
	Name string
}

// Kind says what a mount is.
type Kind string

// The kinds of mount a proposal lists.
const (
	KindLocal     Kind = "local"
	KindHostShare Kind = "host_share"
	KindNetwork   Kind = "network"
	KindMemory    Kind = "memory"
	KindFUSE      Kind = "fuse"
)

// Suggestion says whether a proposal suggests adding a mount.
type Suggestion string

// The suggestions of a proposal.
const (
	// Ticked mounts are suggested for adding.
	Ticked Suggestion = "ticked"

	// Unticked mounts are listed but not suggested.
	Unticked Suggestion = "unticked"

	// Hidden mounts are listed only on request.
	Hidden Suggestion = "hidden"
)

// LeftOut says what an entry's root deliberately leaves out of its disk.
type LeftOut string

// SealedSystem is a Mac's sealed, read-only system volume, left out of the
// boot disk's entry, which is its Data volume.
const SealedSystem LeftOut = "sealed_system"

// Capacity is the space statfs reports for a mount point.
type Capacity struct {
	TotalBytes     uint64
	FreeBytes      uint64
	AvailableBytes uint64
}

// Point is what stat and statfs report for one mount point.
type Point struct {
	// Device is the device number stat reports, the one a walk compares.
	Device    uint64
	Directory bool
	Capacity  Capacity
}

// Inspector reports one mount point. Propose calls it only for local
// storage, host shares and memory; a mount it fails for is not listed.
type Inspector func(path string) (Point, error)

// Entry is one mount of the proposal.
type Entry struct {
	Mount
	Kind       Kind
	Suggestion Suggestion

	// System marks a mount the proposal keeps out of its tree: one that is
	// not anyone's storage, a kernel filesystem or one under a system folder
	// such as /dev or /run; a second mount of a source and subtree another
	// entry already lists; or on a Mac a volume Finder does not show. It is
	// never suggested, counted, given a capacity or the parent of another
	// entry; a report lists it only where a Filesystem is recorded.
	System bool

	// CountedIn is the path of the entry whose walk already counts this
	// one, because both are on one device; empty when none does.
	CountedIn string

	// Under is the path of the nearest entry whose tree holds this one;
	// empty at the top.
	Under string

	// MountsLeftOut counts the entries directly under this one that its walk
	// leaves out, because they are on another device.
	MountsLeftOut int

	// ContainerRoot marks a container's overlay root, which is lost when the
	// container is rebuilt.
	ContainerRoot bool

	// DockerVolume is the name of the Docker volume mounted here; empty when
	// the mount is not a named Docker volume.
	DockerVolume string

	// LeftOut says what the entry's root deliberately leaves out of its disk;
	// empty when nothing is.
	LeftOut LeftOut

	// Capacity is set only for a block device mounted whole, or on a Mac
	// for the first local entry of each disk.
	Capacity *Capacity

	// MarkerSuggestion says whether adding the entry should write its
	// marker: Ticked for a volume that can show up somewhere else, Unticked
	// for another entry that can take one, and empty for an entry a marker
	// would not suit.
	MarkerSuggestion Suggestion
}

// visiblePoint is a mount point no later mount covers, whether or not it is
// listed, with its device when it was inspected.
type visiblePoint struct {
	tree      string
	inspected bool
	device    uint64
}

// candidate is a listable mount with what inspecting it found.
type candidate struct {
	entry Entry

	// tree is the path that places the entry in the tree: its mount point,
	// or on a Mac the spelling of that point inside the Data volume.
	tree string

	inspected bool
	point     Point
}

// Propose classifies a parsed mount table. Its result is ordered by path,
// each entry before the entries under it, and leaves out the mounts a later
// mount covers. Two mounts of the same source and subtree are one entry, at
// the first path, and the later ones are System entries; a System entry
// takes the place of no other.
func Propose(table []Mount, inspect Inspector) []Entry {
	shown := uncovered(table)
	candidates := listable(shown, inspect)
	points := visiblePoints(shown, candidates)
	sortByTree(candidates)
	markDuplicates(candidates)

	placeInTree(candidates, points)
	suggest(candidates)

	return entriesOf(candidates)
}

// sortByTree orders candidates by tree path, so each precedes the
// candidates beneath it.
func sortByTree(candidates []candidate) {
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return comparePaths(a.tree, b.tree)
	})
}

// entriesOf returns the candidates' entries in order.
func entriesOf(candidates []candidate) []Entry {
	entries := make([]Entry, len(candidates))
	for index, item := range candidates {
		entries[index] = item.entry
	}

	return entries
}

// visiblePoints pairs each uncovered mount point with what inspecting its
// listed mount found, if it was inspected.
func visiblePoints(table []Mount, candidates []candidate) []visiblePoint {
	inspected := make(map[string]Point, len(candidates))
	for _, item := range candidates {
		if item.inspected && !item.entry.System {
			inspected[item.entry.Point] = item.point
		}
	}

	points := make([]visiblePoint, 0, len(table))
	for _, mount := range table {
		point, ok := inspected[mount.Point]
		points = append(points, visiblePoint{tree: mount.Point, inspected: ok, device: point.Device})
	}

	return points
}

// listable marks the System mounts and inspects the others that may be
// inspected.
func listable(table []Mount, inspect Inspector) []candidate {
	result := make([]candidate, 0, len(table))
	for _, mount := range table {
		entry := Entry{Mount: mount, Kind: kindOf(mount), System: systemMount(mount), DockerVolume: dockerVolumeName(mount.Root)}
		item := candidate{entry: entry, tree: mount.Point}
		if !entry.System && inspectable(entry.Kind) {
			point, err := inspect(mount.Point)
			if err != nil || !point.Directory || point.Capacity.TotalBytes == 0 {
				continue
			}
			item.inspected = true
			item.point = point
		}
		result = append(result, item)
	}

	return result
}

// dockerVolumeName returns NAME for a mounted subtree of the form
// <anything>/docker/volumes/NAME/_data, which Docker mounts for a named
// volume. An anonymous volume's name, 64 hexadecimal digits, is no name.
func dockerVolumeName(root string) string {
	volume, ok := strings.CutSuffix(root, "/_data")
	if !ok {
		return ""
	}

	name := path.Base(volume)
	if !strings.HasSuffix(path.Dir(volume), "/docker/volumes") || anonymousVolume(name) {
		return ""
	}

	return name
}

// anonymousVolume reports a name of 64 hexadecimal digits, which Docker
// gives a volume nobody named.
func anonymousVolume(name string) bool {
	if len(name) != 64 {
		return false
	}

	return !strings.ContainsFunc(name, func(character rune) bool {
		return !strings.ContainsRune("0123456789abcdef", character)
	})
}

// markDuplicates marks System each sorted candidate that mounts the same
// source and subtree as an earlier one and leaves it uninspected: the first
// stays the entry, and a report can still list a later one where a
// Filesystem is recorded.
func markDuplicates(candidates []candidate) {
	type identity struct {
		device string
		source string
		root   string
	}

	seen := make(map[identity]bool, len(candidates))
	for index := range candidates {
		item := &candidates[index]
		if item.entry.System {
			continue
		}

		key := identity{device: item.entry.Device, source: item.entry.Source, root: item.entry.Root}
		if seen[key] {
			item.entry.System = true
			item.inspected = false
			continue
		}
		seen[key] = true
	}
}

// placeInTree sets each entry's Under and CountedIn and each parent's
// MountsLeftOut by tree path. The candidates are sorted so a parent precedes
// its children; points are every visible mount point, listed or not. A System
// entry gets its Under and nothing else: it is no parent, and no parent
// counts it.
func placeInTree(candidates []candidate, points []visiblePoint) {
	var stack []int
	for index := range candidates {
		item := &candidates[index]
		for len(stack) > 0 && !within(candidates[stack[len(stack)-1]].tree, item.tree) {
			stack = stack[:len(stack)-1]
		}

		if len(stack) > 0 {
			parent := &candidates[stack[len(stack)-1]]
			item.entry.Under = parent.entry.Point
			if countedIn(*parent, *item, points) {
				item.entry.CountedIn = parent.entry.Point
			} else if !item.entry.System {
				parent.entry.MountsLeftOut++
			}
		}
		if !item.entry.System {
			stack = append(stack, index)
		}
	}
}

// countedIn reports whether the parent's walk reaches the item: the item and
// every visible mount point between them are known to be on the parent's
// device, since the walk stops wherever the device changes.
func countedIn(parent, item candidate, points []visiblePoint) bool {
	if !parent.inspected || !item.inspected || item.point.Device != parent.point.Device {
		return false
	}

	for _, between := range points {
		if !within(parent.tree, between.tree) || !within(between.tree, item.tree) {
			continue
		}
		if !between.inspected || between.device != parent.point.Device {
			return false
		}
	}

	return true
}

// suggest sets each entry's Suggestion, ContainerRoot, MarkerSuggestion and
// Capacity.
func suggest(candidates []candidate) {
	inContainer := false
	for _, item := range candidates {
		if item.entry.Point == "/" && item.entry.Type == "overlay" {
			inContainer = true
		}
	}

	for index := range candidates {
		entry := &candidates[index].entry
		entry.ContainerRoot = inContainer && entry.Point == "/"
		entry.Suggestion = suggestion(*entry, inContainer)
		entry.MarkerSuggestion = markerSuggestion(*entry, removableLinux(*entry))
		if candidates[index].inspected && entry.Kind == KindLocal && entry.Root == "/" && strings.HasPrefix(entry.Source, "/dev/") {
			capacity := candidates[index].point.Capacity
			entry.Capacity = &capacity
		}
	}
}

// suggestion ticks non-removable local storage that no other entry counts and, inside a
// container, a host share directly under the root. A System entry is never
// suggested.
func suggestion(entry Entry, inContainer bool) Suggestion {
	if entry.System {
		return Unticked
	}
	if hidden(entry.Mount) {
		return Hidden
	}

	switch entry.Kind {
	case KindLocal:
		if entry.CountedIn == "" && !removableLinux(entry) {
			return Ticked
		}
	case KindHostShare:
		if inContainer && entry.Under == "/" && entry.CountedIn == "" {
			return Ticked
		}
	}

	return Unticked
}

// markerSuggestion judges from the mount table alone whether adding the
// entry should write its marker. A read-only mount, memory, a container's
// root, whose marker a rebuild loses, and a Mac's boot entry take none. A
// volume that can show up somewhere else is ticked: a folder shared from a
// host, a network share, or a local volume the platform's rule calls
// removable. Anything else that is writable is unticked, and a Docker volume
// always is, wherever it is mounted: tools empty one that holds a build or a
// cache, marker and all.
func markerSuggestion(entry Entry, removable bool) Suggestion {
	if entry.ReadOnly || entry.Kind == KindMemory || entry.ContainerRoot || entry.LeftOut == SealedSystem {
		return ""
	}
	if entry.DockerVolume != "" {
		return Unticked
	}
	if entry.Kind == KindHostShare || entry.Kind == KindNetwork || removable {
		return Ticked
	}

	return Unticked
}

// removableLinux reports a local mount where a desktop mounts a removable
// drive: under /media or /run/media.
func removableLinux(entry Entry) bool {
	return entry.Kind == KindLocal && (within("/media", entry.Point) || within("/run/media", entry.Point))
}

// pseudoTypes are kernel filesystems that hold no one's storage.
var pseudoTypes = map[string]bool{
	"anon_inodefs": true,
	"autofs":       true,
	"bdev":         true,
	"binder":       true,
	"binfmt_misc":  true,
	"bpf":          true,
	"cgroup":       true,
	"cgroup2":      true,
	"configfs":     true,
	"cpuset":       true,
	"debugfs":      true,
	"devpts":       true,
	"devtmpfs":     true,
	"efivarfs":     true,
	"fusectl":      true,
	"hugetlbfs":    true,
	"mqueue":       true,
	"nfsd":         true,
	"nsfs":         true,
	"pipefs":       true,
	"proc":         true,
	"pstore":       true,
	"ramfs":        true,
	"resctrl":      true,
	"rootfs":       true,
	"rpc_pipefs":   true,
	"securityfs":   true,
	"selinuxfs":    true,
	"smackfs":      true,
	"sockfs":       true,
	"sysfs":        true,
	"tracefs":      true,
}

// systemTrees are System mounts, and so is anything under them.
var systemTrees = []string{
	"/proc",
	"/sys",
	"/dev",
	"/run",
	"/snap",
	"/var/lib/docker",
	"/var/lib/containerd",
	"/var/lib/containers",
}

// networkTypes are filesystems served over a network.
var networkTypes = map[string]bool{
	"afs":       true,
	"beegfs":    true,
	"ceph":      true,
	"cifs":      true,
	"coda":      true,
	"glusterfs": true,
	"gpfs":      true,
	"lustre":    true,
	"ncpfs":     true,
	"nfs":       true,
	"nfs4":      true,
	"smb3":      true,
	"smbfs":     true,
}

// systemMount reports a mount that is not anyone's storage. The root never
// is one, whatever its type.
func systemMount(mount Mount) bool {
	if mount.Point == "/" {
		return false
	}
	if pseudoTypes[mount.Type] {
		return true
	}
	if inTree("/run/media", mount.Point) {
		return false
	}

	return slices.ContainsFunc(systemTrees, func(tree string) bool {
		return inTree(tree, mount.Point)
	})
}

// hidden reports a mount listed only on request: boot files, the EFI
// partition, loop devices and squashfs images.
func hidden(mount Mount) bool {
	return inTree("/boot", mount.Point) ||
		inTree("/efi", mount.Point) ||
		strings.HasPrefix(mount.Source, "/dev/loop") ||
		mount.Type == "squashfs"
}

// kindOf classifies a mount by its type. The root is local storage unless
// its type says it is remote.
func kindOf(mount Mount) Kind {
	switch {
	case networkTypes[mount.Type]:
		return KindNetwork
	case mount.Type == "fuse" || mount.Type == "fuseblk" || strings.HasPrefix(mount.Type, "fuse."):
		return KindFUSE
	case mount.Type == "9p" && !localTransport(mount.Options):
		return KindNetwork
	case mount.Point == "/":
		return KindLocal
	case mount.Type == "virtiofs" || mount.Type == "9p":
		return KindHostShare
	case mount.Type == "tmpfs":
		return KindMemory
	}

	return KindLocal
}

// localTransport reports a 9p mount whose transport is a hypervisor's,
// virtio or xen; any other transport, or none named, may reach a server
// over a network.
func localTransport(options string) bool {
	for option := range strings.SplitSeq(options, ",") {
		if option == "trans=virtio" || option == "trans=xen" {
			return true
		}
	}

	return false
}

// inspectable reports whether a mount point of this kind may be stat'ed: a
// network or FUSE mount may hang.
func inspectable(kind Kind) bool {
	return kind != KindNetwork && kind != KindFUSE
}

// inTree reports whether path is tree or lies beneath it.
func inTree(tree, path string) bool {
	return path == tree || within(tree, path)
}

// within reports whether path lies strictly beneath parent, component-wise.
func within(parent, path string) bool {
	if parent == "/" {
		return path != "/" && strings.HasPrefix(path, "/")
	}

	return strings.HasPrefix(path, parent+"/")
}

// comparePaths orders paths component by component, so a path sorts
// directly before the paths beneath it.
func comparePaths(a, b string) int {
	return slices.Compare(components(a), components(b))
}

func components(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}
