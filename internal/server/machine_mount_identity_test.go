// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"maps"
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
			matched := recordedMounts(entries, places, tc.windows)
			if tc.want && !maps.Equal(matched, map[string]apiv1.StorageID{tc.reported: id}) {
				t.Fatalf("matched = %v, want %q mapped to %s", matched, tc.reported, id)
			}
			if !tc.want && matched[tc.reported] != "" {
				t.Fatalf("matched = %v, want no entry at %q", matched, tc.reported)
			}
		})
	}
}
