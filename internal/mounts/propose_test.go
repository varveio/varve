// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestProposeDevcontainer checks the acceptance list of the measured
// devcontainer: device numbers are the ones stat reported on it.
func TestProposeDevcontainer(t *testing.T) {
	data, err := os.ReadFile("testdata/mountinfo.devcontainer")
	if err != nil {
		t.Fatal(err)
	}
	table, err := ParseMountinfo(string(data))
	if err != nil {
		t.Fatal(err)
	}

	directories := map[string]uint64{
		"/":                                               102,
		"/data/resident":                                  42,
		"/data/resident/.packages":                        42,
		"/data/resident/.cache/runtime":                   42,
		"/data/resident/.workspace-state":                 42,
		"/data/resident/.plugins":                         42,
		"/projects/example-tools/node_modules":            42,
		"/projects/example-suite/portal/node_modules":     42,
		"/projects/example-suite/gallery/ui/node_modules": 42,
		"/projects/example-suite/engine/compiler/output":  42,
		"/projects":                                       36,
		"/data/resident/.auth":                            36,
		"/data/resident/.config/assets":                   36,
		"/data/resident/.config/forge":                    36,
	}
	files := []string{"/etc/resolv.conf", "/etc/hosts", "/etc/hostname", "/usr/sbin/docker-init"}
	inspect := func(path string) (Point, error) {
		if device, ok := directories[path]; ok {
			return Point{Device: device, Directory: true, Capacity: Capacity{TotalBytes: 1 << 30}}, nil
		}
		if slices.Contains(files, path) {
			return Point{Device: 42}, nil
		}
		t.Fatalf("inspected %s", path)
		return Point{}, nil
	}

	assertEntries(t, Propose(table, inspect), []string{
		"/ local ticked under= counted= left=2 container",
		"/data/resident local ticked under=/ counted= left=3 docker=example_home",
		"/data/resident/.auth host_share unticked under=/data/resident counted= left=0",
		"/data/resident/.cache/runtime local unticked under=/data/resident counted=/data/resident left=0 docker=example_runtime-cache",
		"/data/resident/.config/assets host_share unticked under=/data/resident counted= left=0",
		"/data/resident/.config/forge host_share unticked under=/data/resident counted= left=0",
		"/data/resident/.packages local unticked under=/data/resident counted=/data/resident left=0 docker=example_package-cache",
		"/data/resident/.plugins local unticked under=/data/resident counted=/data/resident left=0 docker=example_plugin-cache",
		"/data/resident/.workspace-state local unticked under=/data/resident counted=/data/resident left=0 docker=example_editor-state",
		"/projects host_share ticked under=/ counted= left=4",
		"/projects/example-suite/engine/compiler/output local ticked under=/projects counted= left=0 docker=example_compiler-output",
		"/projects/example-suite/gallery/ui/node_modules local ticked under=/projects counted= left=0 docker=example_gallery-modules",
		"/projects/example-suite/portal/node_modules local ticked under=/projects counted= left=0 docker=example_portal-modules",
		"/projects/example-tools/node_modules local ticked under=/projects counted= left=0 docker=example_tools-modules",
	})

	// The container's own files take no marker, since a rebuild loses it; a
	// read-only host share takes none either. A Docker volume is offered one,
	// unticked, since tools empty a build or cache volume, marker and all.
	assertMarkers(t, Propose(table, inspect), map[string]Suggestion{
		"/":                                               "",
		"/data/resident":                                  Unticked,
		"/data/resident/.auth":                            "",
		"/data/resident/.cache/runtime":                   Unticked,
		"/data/resident/.config/assets":                   Ticked,
		"/data/resident/.config/forge":                    Ticked,
		"/data/resident/.packages":                        Unticked,
		"/data/resident/.plugins":                         Unticked,
		"/data/resident/.workspace-state":                 Unticked,
		"/projects":                                       Ticked,
		"/projects/example-suite/engine/compiler/output":  Unticked,
		"/projects/example-suite/gallery/ui/node_modules": Unticked,
		"/projects/example-suite/portal/node_modules":     Unticked,
		"/projects/example-tools/node_modules":            Unticked,
	})
}

// TestProposeDesktopMarkers checks the marker suggestion of a desktop's
// mount table: a machine's own disks are unticked, memory and read-only
// mounts take none, whether "ro" is in the mount's own options (/mnt/backup)
// or only its superblock's (/mnt/archive), and only a local mount under
// /run/media or /media counts as a removable drive; a FUSE mount or a Docker
// volume there stays unticked.
func TestProposeDesktopMarkers(t *testing.T) {
	data, err := os.ReadFile("testdata/mountinfo.desktop")
	if err != nil {
		t.Fatal(err)
	}
	table, err := ParseMountinfo(string(data))
	if err != nil {
		t.Fatal(err)
	}

	devices := map[string]uint64{"/": 1, "/boot/efi": 2, "/home": 3, "/tmp": 4, "/run/media/me/USB": 5, "/mnt/iso": 6, "/mnt/backup": 7, "/mnt/archive": 8, "/media/cache": 9}
	inspect := func(path string) (Point, error) {
		device, ok := devices[path]
		if !ok {
			t.Fatalf("inspected %s", path)
		}
		return Point{Device: device, Directory: true, Capacity: Capacity{TotalBytes: 1 << 30}}, nil
	}

	assertMarkers(t, Propose(table, inspect), map[string]Suggestion{
		"/":                 Unticked,
		"/boot/efi":         Unticked,
		"/home":             Unticked,
		"/media/cache":      Unticked,
		"/media/me/remote":  Unticked,
		"/mnt/archive":      "",
		"/mnt/backup":       "",
		"/mnt/iso":          "",
		"/mnt/nas":          Ticked,
		"/run/media/me/USB": Ticked,
		"/tmp":              "",
	})
}

// TestProposeRules covers the rules the devcontainer does not reach.
func TestProposeRules(t *testing.T) {
	disk := Capacity{TotalBytes: 100, FreeBytes: 40, AvailableBytes: 30}
	tests := []struct {
		name    string
		table   []Mount
		devices map[string]uint64
		want    []string
	}{
		{
			name: "whole block devices on two devices",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/home", Root: "/", Device: "8:2", Type: "ext4", Source: "/dev/sda2"},
			},
			devices: map[string]uint64{"/": 1, "/home": 2},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/home local ticked under=/ counted= left=0 capacity",
			},
		},
		{
			name: "a local disk mounted as removable media is unticked",
			table: []Mount{
				{Point: "/media/me/USB", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
			},
			devices: map[string]uint64{"/media/me/USB": 2},
			want: []string{
				"/media/me/USB local unticked under= counted= left=0 capacity",
			},
		},
		{
			name: "a same-device bind mount is counted in its parent",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/data", Root: "/srv/data", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
			},
			devices: map[string]uint64{"/": 1, "/data": 1},
			want: []string{
				"/ local ticked under= counted= left=0 capacity",
				"/data local unticked under=/ counted=/ left=0",
			},
		},
		{
			name: "a network mount is listed and never inspected",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/mnt/nfs", Root: "/", Device: "0:50", Type: "nfs4", Source: "server:/export"},
			},
			devices: map[string]uint64{"/": 1},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/mnt/nfs network unticked under=/ counted= left=0",
			},
		},
		{
			name: "boot files are hidden",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/boot", Root: "/", Device: "8:2", Type: "ext4", Source: "/dev/sda2"},
				{Point: "/boot/efi", Root: "/", Device: "8:3", Type: "vfat", Source: "/dev/sda3"},
			},
			devices: map[string]uint64{"/": 1, "/boot": 2, "/boot/efi": 3},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/boot local hidden under=/ counted= left=1 capacity",
				"/boot/efi local hidden under=/boot counted= left=0 capacity",
			},
		},
		{
			name: "two mounts of one source and subtree are one entry",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/mnt/b", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
				{Point: "/mnt/a", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
			},
			devices: map[string]uint64{"/": 1, "/mnt/a": 2, "/mnt/b": 2},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/mnt/a local ticked under=/ counted= left=0 capacity",
			},
		},
		{
			name: "a mount covered by a later mount over its parent is never inspected",
			table: []Mount{
				{ID: 1, ParentID: 99, Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{ID: 2, ParentID: 1, Point: "/mnt/data", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
				{ID: 3, ParentID: 1, Point: "/mnt", Root: "/", Device: "0:50", Type: "nfs4", Source: "server:/export"},
			},
			devices: map[string]uint64{"/": 1},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/mnt network unticked under=/ counted= left=0",
			},
		},
		{
			name: "an older mount moved over a parent keeps its earlier row and still covers",
			table: []Mount{
				{ID: 1, ParentID: 99, Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{ID: 3, ParentID: 1, Point: "/mnt", Root: "/", Device: "0:50", Type: "nfs4", Source: "server:/export"},
				{ID: 2, ParentID: 1, Point: "/mnt/data", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
			},
			devices: map[string]uint64{"/": 1},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/mnt network unticked under=/ counted= left=0",
			},
		},
		{
			name: "a mount stacked over another hides it and its children",
			table: []Mount{
				{ID: 1, ParentID: 99, Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{ID: 2, ParentID: 1, Point: "/mnt", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
				{ID: 3, ParentID: 2, Point: "/mnt/data", Root: "/", Device: "8:33", Type: "ext4", Source: "/dev/sdc1"},
				{ID: 4, ParentID: 2, Point: "/mnt", Root: "/", Device: "0:50", Type: "nfs4", Source: "server:/export"},
			},
			devices: map[string]uint64{"/": 1},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/mnt network unticked under=/ counted= left=0",
			},
		},
		{
			name: "a mount stacked at / does not hide the root a process resolves",
			table: []Mount{
				{ID: 1, ParentID: 99, Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{ID: 2, ParentID: 1, Point: "/home", Root: "/", Device: "8:2", Type: "ext4", Source: "/dev/sda2"},
				{ID: 3, ParentID: 1, Point: "/", Root: "/", Device: "0:40", Type: "tmpfs", Source: "tmpfs"},
				{ID: 4, ParentID: 3, Point: "/scratch", Root: "/", Device: "8:3", Type: "ext4", Source: "/dev/sda3"},
			},
			devices: map[string]uint64{"/": 1, "/home": 2},
			want: []string{
				"/ local ticked under= counted= left=1 capacity",
				"/home local ticked under=/ counted= left=0 capacity",
			},
		},
		{
			name: "a network root is never inspected",
			table: []Mount{
				{Point: "/", Root: "/", Device: "0:50", Type: "nfs4", Source: "server:/root"},
			},
			want: []string{
				"/ network unticked under= counted= left=0",
			},
		},
		{
			name: "a FUSE root is never inspected",
			table: []Mount{
				{Point: "/", Root: "/", Device: "0:51", Type: "fuse.sshfs", Source: "server:/"},
			},
			want: []string{
				"/ fuse unticked under= counted= left=0",
			},
		},
		{
			name: "9p is a host share only over virtio",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/mnt/vm", Root: "/", Device: "0:60", Type: "9p", Source: "share", Options: "rw,trans=virtio"},
				{Point: "/mnt/remote", Root: "/", Device: "0:61", Type: "9p", Source: "server", Options: "rw,trans=tcp,port=564"},
			},
			devices: map[string]uint64{"/": 1, "/mnt/vm": 2},
			want: []string{
				"/ local ticked under= counted= left=2 capacity",
				"/mnt/remote network unticked under=/ counted= left=0",
				"/mnt/vm host_share unticked under=/ counted= left=0",
			},
		},
		{
			name: "a mount on another device between parent and entry stops the count",
			table: []Mount{
				{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
				{Point: "/a", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
				{Point: "/mnt", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
				{Point: "/mnt/data", Root: "/srv/data", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
			},
			devices: map[string]uint64{"/": 1, "/a": 2, "/mnt": 2, "/mnt/data": 1},
			want: []string{
				"/ local ticked under= counted= left=2 capacity",
				"/a local ticked under=/ counted= left=0 capacity",
				"/mnt/data local ticked under=/ counted= left=0",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			inspect := func(path string) (Point, error) {
				device, ok := test.devices[path]
				if !ok {
					t.Fatalf("inspected %s", path)
				}
				return Point{Device: device, Directory: true, Capacity: disk}, nil
			}
			assertEntries(t, Propose(test.table, inspect), test.want)
		})
	}
}

// TestProposeMarksSystemMounts checks that a mount under a system folder or
// of a kernel type is kept, marked System and never inspected, and that it
// changes nothing for the other entries: no parent counts it, it is the
// parent of none, and it hides no duplicate.
func TestProposeMarksSystemMounts(t *testing.T) {
	table := []Mount{
		{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
		{Point: "/dev", Root: "/", Device: "0:5", Type: "devtmpfs", Source: "udev"},
		{Point: "/dev/shm", Root: "/", Device: "0:26", Type: "tmpfs", Source: "tmpfs"},
		{Point: "/run", Root: "/", Device: "0:25", Type: "tmpfs", Source: "tmpfs"},
		{Point: "/run/media/me/USB", Root: "/", Device: "8:33", Type: "ext4", Source: "/dev/sdc1"},
		{Point: "/run/mnt/disk", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
		{Point: "/srv/shm", Root: "/", Device: "0:26", Type: "tmpfs", Source: "tmpfs"},
	}
	devices := map[string]uint64{"/": 1, "/run/media/me/USB": 3, "/srv/shm": 26}
	inspect := func(path string) (Point, error) {
		device, ok := devices[path]
		if !ok {
			t.Fatalf("inspected %s", path)
		}
		return Point{Device: device, Directory: true, Capacity: Capacity{TotalBytes: 1 << 30}}, nil
	}

	var got []string
	for _, entry := range Propose(table, inspect) {
		line := fmt.Sprintf("%s %s %s under=%s counted=%s left=%d", entry.Point, entry.Kind, entry.Suggestion, entry.Under, entry.CountedIn, entry.MountsLeftOut)
		if entry.System {
			line += " system"
		}
		if entry.Capacity != nil {
			line += " capacity"
		}
		got = append(got, line)
	}
	want := []string{
		"/ local ticked under= counted= left=2 capacity",
		"/dev local unticked under=/ counted= left=0 system",
		"/dev/shm memory unticked under=/ counted= left=0 system",
		"/run memory unticked under=/ counted= left=0 system",
		"/run/media/me/USB local unticked under=/ counted= left=0 capacity",
		"/run/mnt/disk local unticked under=/ counted= left=0 system",
		"/srv/shm memory unticked under=/ counted= left=0",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDockerVolumeName(t *testing.T) {
	anonymous := strings.Repeat("0123456789abcdef", 4)
	tests := map[string]string{
		"/docker/volumes/example_runtime-cache/_data":     "example_runtime-cache",
		"/var/lib/docker/volumes/cache/_data":             "cache",
		"/docker/volumes/" + anonymous + "/_data":         "",
		"/docker/containers/c0ffee0123ab/hosts":           "",
		"/docker/volumes/example_runtime-cache/_data/sub": "",
		"/srv/volumes/example_runtime-cache/_data":        "",
	}
	for root, want := range tests {
		if got := dockerVolumeName(root); got != want {
			t.Errorf("dockerVolumeName(%q) = %q, want %q", root, got, want)
		}
	}
}

func TestParseMountinfoDecodesEscapes(t *testing.T) {
	table, err := ParseMountinfo(`36 25 8:1 /my\040files /mnt/my\040disk rw shared:1 - ext4 /dev/sda1 rw` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Mount{ID: 36, ParentID: 25, Point: "/mnt/my disk", Root: "/my files", Device: "8:1", Type: "ext4", Source: "/dev/sda1", Options: "rw"}
	if len(table) != 1 || table[0] != want {
		t.Fatalf("table = %+v, want %+v", table, want)
	}

	table, err = ParseMountinfo("36 25 8:1 / /mnt/my\u00a0disk rw - ext4 /dev/sda1 rw\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(table) != 1 || table[0].Point != "/mnt/my\u00a0disk" {
		t.Fatalf("a no-break space split the mount point: %+v", table)
	}

	if _, err := ParseMountinfo("36 25 8:1 / /mnt rw\n"); err == nil {
		t.Fatal("parsed an entry without a separator")
	}
}

// listedEntries leaves out the System entries, which a report lists only
// where a Filesystem is recorded; TestProposeMarksSystemMounts checks them.
func listedEntries(entries []Entry) []Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(entry Entry) bool {
		return entry.System
	})
}

func assertEntries(t *testing.T, entries []Entry, want []string) {
	t.Helper()

	entries = listedEntries(entries)
	got := make([]string, len(entries))
	for index, entry := range entries {
		got[index] = fmt.Sprintf("%s %s %s under=%s counted=%s left=%d", entry.Point, entry.Kind, entry.Suggestion, entry.Under, entry.CountedIn, entry.MountsLeftOut)
		if entry.ContainerRoot {
			got[index] += " container"
		}
		if entry.Name != "" {
			got[index] += " name=" + entry.Name
		}
		if entry.DockerVolume != "" {
			got[index] += " docker=" + entry.DockerVolume
		}
		if entry.LeftOut != "" {
			got[index] += " " + string(entry.LeftOut)
		}
		if entry.Capacity != nil {
			got[index] += " capacity"
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("proposal:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// assertMarkers checks the marker suggestion of every entry, by path.
func assertMarkers(t *testing.T, entries []Entry, want map[string]Suggestion) {
	t.Helper()

	got := make(map[string]Suggestion, len(entries))
	for _, entry := range listedEntries(entries) {
		got[entry.Point] = entry.MarkerSuggestion
	}
	if !maps.Equal(got, want) {
		t.Fatalf("marker suggestions = %v, want %v", got, want)
	}
}
