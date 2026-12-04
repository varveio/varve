// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestVerifiedMarkerUsesLiveVolumeIdentity(t *testing.T) {
	root := t.TempDir()
	writeMarkerFile(t, root, markerFilesystemID)
	disk := MarkerDisk{Locate: topsAt(root)}
	opened, err := disk.OpenTop(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	top := opened.Marker()
	if top.State != storage.MarkerNamed || top.ID != markerFilesystemID {
		t.Fatalf("marker = %+v, want named marker %s", top, markerFilesystemID)
	}

	if err := os.WriteFile(filepath.Join(root, "entry"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := opened.(*openedTop).file
	entry, err := (liveLook{}).statAt(dir, "entry")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Device == 0 || top.Device != entry.Device {
		t.Fatalf("verified marker device = %d, live entry device = %d", top.Device, entry.Device)
	}

	rootInfo, err := (liveLook{}).stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rootInfo.Inode == 0 || top.Inode != rootInfo.Inode {
		t.Fatalf("verified marker top inode = %d, live root inode = %d", top.Inode, rootInfo.Inode)
	}
}
