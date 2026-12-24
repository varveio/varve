// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mountreport

import (
	"maps"
	"math"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

func TestMountPointIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		windows  bool
		stored   string
		reported string
		want     bool
	}{
		{name: "drive", windows: true, stored: `d:\`, reported: `D:\`, want: true},
		{name: "mounted folder", windows: true, stored: `d:\Mounts\Disk`, reported: `D:\mounts\disk`, want: true},
		{name: "volume path", windows: true, stored: `\\?\volume{abcd}\`, reported: `\\?\Volume{ABCD}\`, want: true},
		{name: "separators and terminal slash", windows: true, stored: `d:/Mounts/Disk/`, reported: `D:\mounts\disk`, want: true},
		{name: "different drives", windows: true, stored: `d:\`, reported: `E:\`},
		{name: "POSIX same spelling", stored: "/mnt/Disk", reported: "/mnt/Disk", want: true},
		{name: "POSIX different case", stored: "/mnt/Disk", reported: "/mnt/disk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "fs_test"
			places := map[string]apiv1.StorageID{storagepath.MountKey(tc.stored, tc.windows): id}
			entries := []mounts.Entry{{Mount: mounts.Mount{Point: tc.reported}}}
			matched := recorded(entries, places, tc.windows)
			if tc.want && !maps.Equal(matched, map[string]apiv1.StorageID{tc.reported: id}) {
				t.Fatalf("matched = %v, want %q mapped to %s", matched, tc.reported, id)
			}
			if !tc.want && matched[tc.reported] != "" {
				t.Fatalf("matched = %v, want no entry at %q", matched, tc.reported)
			}
		})
	}
}

func TestMountSpaceAboveInt64IsUnknown(t *testing.T) {
	entry := mounts.Entry{
		Mount:      mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"},
		Kind:       mounts.KindLocal,
		Suggestion: mounts.Ticked,
		Capacity:   &mounts.Capacity{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: 300},
	}
	mount, err := fromEntry(entry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := (apiv1.Space{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: 300}); mount.Space == nil || *mount.Space != want {
		t.Fatalf("space = %+v, want %+v", mount.Space, want)
	}

	for _, capacity := range []mounts.Capacity{
		{TotalBytes: math.MaxInt64 + 1, FreeBytes: 400, AvailableBytes: 300},
		{TotalBytes: math.MaxUint64, FreeBytes: math.MaxUint64, AvailableBytes: math.MaxUint64},
		{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: math.MaxInt64 + 1},
	} {
		entry.Capacity = &capacity
		mount, err := fromEntry(entry, nil)
		if err != nil {
			t.Fatal(err)
		}
		if mount.Space != nil {
			t.Errorf("capacity %+v: space = %+v, want unknown", capacity, *mount.Space)
		}
	}
}
