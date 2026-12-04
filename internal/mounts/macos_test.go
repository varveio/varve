// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
)

// macCapture is the part of a Mac's captured mount table the tests read.
type macCapture struct {
	Mounts []struct {
		On             string   `json:"on"`
		From           string   `json:"from"`
		Fstype         string   `json:"fstype"`
		Flags          []string `json:"flags"`
		ExtRootDataVol bool     `json:"ext_root_data_vol"`
		Bsize          uint64   `json:"bsize"`
		Blocks         uint64   `json:"blocks"`
		Bfree          uint64   `json:"bfree"`
		Bavail         uint64   `json:"bavail"`
		Stat           *struct {
			Dev  uint64 `json:"dev"`
			Mode string `json:"mode"`
		} `json:"stat"`
	} `json:"mounts"`
	Firmlinks     []string `json:"firmlinks"`
	VolumesFolder []struct {
		Path          string `json:"path"`
		SymlinkTarget string `json:"symlink_target"`
	} `json:"volumes_folder"`
}

// TestProposeMacOSCapture checks the proposal for a Mac's real mount table
// (macOS 26, Apple silicon). Device numbers and modes are the ones lstat
// reported on it.
func TestProposeMacOSCapture(t *testing.T) {
	data, err := os.ReadFile("testdata/getfsstat.macos.json")
	if err != nil {
		t.Fatal(err)
	}
	var capture macCapture
	if err := json.Unmarshal(data, &capture); err != nil {
		t.Fatal(err)
	}

	var table []Volume
	points := make(map[string]Point)
	for _, item := range capture.Mounts {
		volume := Volume{
			Point:  item.On,
			Source: item.From,
			Type:   item.Fstype,
			Flags: VolumeFlags{
				Local:       slices.Contains(item.Flags, "LOCAL"),
				Removable:   slices.Contains(item.Flags, "REMOVABLE"),
				Root:        slices.Contains(item.Flags, "ROOTFS"),
				DontBrowse:  slices.Contains(item.Flags, "DONTBROWSE"),
				Automounted: slices.Contains(item.Flags, "AUTOMOUNTED"),
				Data:        item.ExtRootDataVol,
				ReadOnly:    slices.Contains(item.Flags, "RDONLY"),
			},
			Capacity: Capacity{
				TotalBytes:     item.Blocks * item.Bsize,
				FreeBytes:      item.Bfree * item.Bsize,
				AvailableBytes: item.Bavail * item.Bsize,
			},
		}
		table = append(table, volume)
		if item.Stat != nil && volume.Flags.Local && !volume.Flags.Automounted {
			points[item.On] = Point{Device: item.Stat.Dev, Directory: strings.HasPrefix(item.Stat.Mode, "d")}
		}
	}

	links := make(map[string]string)
	for _, item := range capture.VolumesFolder {
		if item.SymlinkTarget != "" {
			links[path.Base(item.Path)] = item.SymlinkTarget
		}
	}

	inspect := func(path string) (Point, error) {
		point, ok := points[path]
		if !ok {
			t.Fatalf("inspected %s, which is not a local volume", path)
		}
		return point, nil
	}

	entries := ProposeMacOS(table, ParseFirmlinks(strings.Join(capture.Firmlinks, "\n")+"\n"), links, inspect)
	assertEntries(t, entries, []string{
		"/System/Volumes/Data local ticked under= counted= left=1 name=Macintosh HD sealed_system capacity",
		"/Applications/alice/ExampleVM network unticked under=/System/Volumes/Data counted= left=0",
		"/projects local ticked under= counted= left=0",
	})

	// The boot entry takes no marker; a separate local volume and the VM's
	// network share are ticked.
	assertMarkers(t, entries, map[string]Suggestion{
		"/System/Volumes/Data":          "",
		"/Applications/alice/ExampleVM": Ticked,
		"/projects":                     Ticked,
	})

	if free := entries[0].Capacity.FreeBytes; free != 26122717*4096 {
		t.Fatalf("boot entry free bytes = %d, want the Data volume's", free)
	}
}

// TestProposeMacOSRules covers what the captured Mac lacks. The external
// drive is built from the flags such a volume carries, not from a capture.
func TestProposeMacOSRules(t *testing.T) {
	disk := Capacity{TotalBytes: 100, FreeBytes: 40, AvailableBytes: 30}
	local := VolumeFlags{Local: true}
	removable := VolumeFlags{Local: true, Removable: true}

	tests := []struct {
		name    string
		table   []Volume
		devices map[string]uint64
		want    []string
		// markers, when set, are the expected marker suggestions by path.
		markers map[string]Suggestion
	}{
		{
			name: "Data and fixed internal disks are ticked",
			table: []Volume{
				{Point: "/", Source: "/dev/disk3s1s1", Type: "apfs", Flags: VolumeFlags{Local: true, Root: true}, Capacity: disk},
				{Point: "/System/Volumes/Data", Source: "/dev/disk3s5", Type: "apfs", Flags: VolumeFlags{Local: true, DontBrowse: true, Data: true}, Capacity: disk},
				{Point: "/Volumes/Archive", Source: "/dev/disk6s1", Type: "apfs", Flags: local, Capacity: disk},
				{Point: "/Volumes/Image", Source: "/dev/disk5s1", Type: "apfs", Flags: removable, Capacity: disk},
				{Point: "/Volumes/Media", Source: "/dev/disk4s1", Type: "apfs", Flags: removable, Capacity: disk},
				{Point: "/Volumes/Other", Source: "disk3", Type: "apfs", Flags: local, Capacity: disk},
				{Point: "/workspaces", Source: "/dev/disk3s7", Type: "apfs", Flags: local, Capacity: disk},
			},
			devices: map[string]uint64{
				"/System/Volumes/Data": 1,
				"/Volumes/Archive":     6,
				"/Volumes/Image":       3,
				"/Volumes/Media":       2,
				"/Volumes/Other":       4,
				"/workspaces":          5,
			},
			want: []string{
				"/System/Volumes/Data local ticked under= counted= left=4 name=Macintosh HD sealed_system capacity",
				"/Volumes/Archive local ticked under=/System/Volumes/Data counted= left=0 name=Archive capacity",
				"/Volumes/Image local unticked under=/System/Volumes/Data counted= left=0 name=Image capacity",
				"/Volumes/Media local unticked under=/System/Volumes/Data counted= left=0 name=Media capacity",
				"/Volumes/Other local unticked under=/System/Volumes/Data counted= left=0 name=Other",
				"/workspaces local ticked under= counted= left=0",
			},
		},
		{
			name: "the boot entry keeps its disk's capacity from a volume that sorts before it",
			table: []Volume{
				{Point: "/", Source: "/dev/disk3s1s1", Type: "apfs", Flags: VolumeFlags{Local: true, Root: true}, Capacity: disk},
				{Point: "/System/Volumes/Data", Source: "/dev/disk3s5", Type: "apfs", Flags: VolumeFlags{Local: true, DontBrowse: true, Data: true}, Capacity: disk},
				{Point: "/Archive", Source: "/dev/disk3s8", Type: "apfs", Flags: local, Capacity: disk},
			},
			devices: map[string]uint64{"/System/Volumes/Data": 1, "/Archive": 2},
			want: []string{
				"/Archive local ticked under= counted= left=0",
				"/System/Volumes/Data local ticked under= counted= left=0 name=Macintosh HD sealed_system capacity",
			},
		},
		{
			name: "a FUSE volume flagged local is never inspected",
			table: []Volume{
				{Point: "/", Source: "/dev/disk3s1s1", Type: "apfs", Flags: VolumeFlags{Local: true, Root: true}, Capacity: disk},
				{Point: "/System/Volumes/Data", Source: "/dev/disk3s5", Type: "apfs", Flags: VolumeFlags{Local: true, DontBrowse: true, Data: true}, Capacity: disk},
				{Point: "/Volumes/Remote", Source: "server:/", Type: "macfuse", Flags: local, Capacity: disk},
			},
			devices: map[string]uint64{"/System/Volumes/Data": 1},
			want: []string{
				"/System/Volumes/Data local ticked under= counted= left=1 name=Macintosh HD sealed_system capacity",
				"/Volumes/Remote fuse unticked under=/System/Volumes/Data counted= left=0",
			},
		},
		{
			name: "a read-only volume is listed and takes no marker",
			table: []Volume{
				{Point: "/", Source: "/dev/disk3s1s1", Type: "apfs", Flags: VolumeFlags{Local: true, Root: true}, Capacity: disk},
				{Point: "/System/Volumes/Data", Source: "/dev/disk3s5", Type: "apfs", Flags: VolumeFlags{Local: true, DontBrowse: true, Data: true}, Capacity: disk},
				{Point: "/Volumes/Installer", Source: "/dev/disk5s1", Type: "hfs", Flags: VolumeFlags{Local: true, Removable: true, ReadOnly: true}, Capacity: disk},
				{Point: "/Volumes/Media", Source: "/dev/disk4s1", Type: "apfs", Flags: removable, Capacity: disk},
			},
			devices: map[string]uint64{"/System/Volumes/Data": 1, "/Volumes/Installer": 2, "/Volumes/Media": 3},
			want: []string{
				"/System/Volumes/Data local ticked under= counted= left=2 name=Macintosh HD sealed_system capacity",
				"/Volumes/Installer local unticked under=/System/Volumes/Data counted= left=0 name=Installer capacity",
				"/Volumes/Media local unticked under=/System/Volumes/Data counted= left=0 name=Media capacity",
			},
			markers: map[string]Suggestion{"/System/Volumes/Data": "", "/Volumes/Media": Ticked, "/Volumes/Installer": ""},
		},
		{
			name: "without a Data volume a fixed root is offered ticked",
			table: []Volume{
				{Point: "/", Source: "/dev/disk1s1", Type: "apfs", Flags: VolumeFlags{Local: true, Root: true}, Capacity: disk},
			},
			devices: map[string]uint64{"/": 1},
			want: []string{
				"/ local ticked under= counted= left=0 capacity",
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
				return Point{Device: device, Directory: true}, nil
			}
			links := map[string]string{"Macintosh HD": "/"}
			entries := ProposeMacOS(test.table, []string{"/Users", "/Volumes"}, links, inspect)
			assertEntries(t, entries, test.want)
			if test.markers != nil {
				assertMarkers(t, entries, test.markers)
			}
		})
	}
}

func TestReadsVolumesFolder(t *testing.T) {
	data := Volume{Point: "/System/Volumes/Data", Type: "apfs", Flags: VolumeFlags{Local: true, Data: true}}
	tests := []struct {
		name   string
		volume Volume
		want   bool
	}{
		{name: "an external drive", volume: Volume{Point: "/Volumes/Media", Type: "apfs", Flags: VolumeFlags{Local: true}}, want: true},
		{name: "a volume at /Volumes", volume: Volume{Point: "/Volumes", Type: "apfs", Flags: VolumeFlags{Local: true}}, want: false},
		{name: "a network share inside it", volume: Volume{Point: "/Volumes/share", Type: "smbfs"}, want: true},
		{name: "a FUSE volume inside it", volume: Volume{Point: "/Volumes/Remote", Type: "macfuse", Flags: VolumeFlags{Local: true}}, want: true},
		{name: "a network share elsewhere", volume: Volume{Point: "/opt/alice/share", Type: "nfs"}, want: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := readsVolumesFolder([]Volume{data, test.volume}); got != test.want {
				t.Fatalf("readsVolumesFolder = %v, want %v", got, test.want)
			}
		})
	}
}

// TestSymlinkNames reads Darwin directory records built byte by byte: the
// layout is Darwin's, so no Mac is needed.
func TestSymlinkNames(t *testing.T) {
	record := func(name string, kind byte) []byte {
		length := (direntName + len(name) + 1 + 7) &^ 7
		data := make([]byte, length)
		binary.LittleEndian.PutUint64(data, 42)
		binary.LittleEndian.PutUint16(data[direntReclen:], uint16(length))
		binary.LittleEndian.PutUint16(data[direntNamlen:], uint16(len(name)))
		data[direntType] = kind
		copy(data[direntName:], name)
		return data
	}

	var buffer []byte
	buffer = append(buffer, record(".", 4)...)
	buffer = append(buffer, record("Macintosh HD", direntSymlink)...)
	buffer = append(buffer, record("Media", 4)...)
	buffer = append(buffer, record("Unknown", 0)...)
	buffer = append(buffer, record("Old", direntSymlink)...)

	if got, want := symlinkNames(buffer), []string{"Macintosh HD", "Old"}; !slices.Equal(got, want) {
		t.Fatalf("symlinkNames = %q, want %q", got, want)
	}
	if got := symlinkNames(buffer[:30]); len(got) != 0 {
		t.Fatalf("a truncated record gave %q", got)
	}
}
