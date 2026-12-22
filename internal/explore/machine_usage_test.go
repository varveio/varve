// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// TestMachineTreePlacesAMacsVolumes places a Mac's Filesystems in its tree:
// the boot Data volume is the root, a path through a firmlink starts where
// the machine shows it, and of /workspaces and the Data volume's
// workspaces, which start at one path, the one at /workspaces counts when
// both have a usable listing, and otherwise the one that has.
func TestMachineTreePlacesAMacsVolumes(t *testing.T) {
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	locators := []string{"/System/Volumes/Data/workspaces", "/workspaces", "/Users/u/project", "/System/Volumes/Data"}
	var filesystems []storage.FilesystemRecord
	var places []storagepath.MachineFilesystem
	for index, locator := range locators {
		value, err := extid.NewPayload(time.Unix(int64(index), 0), bytes.NewReader(make([]byte, 16)))
		if err != nil {
			t.Fatal(err)
		}
		record := storage.FilesystemRecord{ID: value, CurrentLocator: "file://" + locator}
		if locator == "/System/Volumes/Data" {
			record.BootVolumeGroup = group
		}
		filesystems = append(filesystems, record)
		places = append(places, storage.MachineFilesystem(locator, record.BootVolumeGroup))
	}

	mounts := placeInTree(filesystems, storagepath.NewMachine(places))
	var got []string
	for _, mount := range mounts {
		got = append(got, mount.Filesystem.CurrentLocator+" at "+mount.Path)
	}
	want := []string{
		"file:///System/Volumes/Data at ",
		"file:///Users/u/project at Users/u/project",
		"file:///workspaces at workspaces",
		"file:///System/Volumes/Data/workspaces at workspaces",
	}
	if len(got) != len(want) {
		t.Fatalf("placed %q, want %q", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("placed %q, want %q", got, want)
		}
	}

	// Both usable: the Filesystem at /workspaces as the machine shows it
	// counts, and the Data volume's is at the same place.
	taking := takingPart(mounts, "workspaces")
	counted, uncounted := CountMounts(taking, make([]MountOmission, len(taking)))
	if len(counted) != 2 || taking[counted[1]].Filesystem.CurrentLocator != "file:///workspaces" {
		t.Fatalf("counted %v of %+v, want the root and /workspaces", counted, taking)
	}
	if len(uncounted) != 1 || uncounted[0].Reason != MountSamePlace || uncounted[0].Mount.Filesystem.CurrentLocator != "file:///System/Volumes/Data/workspaces" {
		t.Fatalf("uncounted %+v, want the Data volume's workspaces at the same place", uncounted)
	}

	// /workspaces has no inventory: the Data volume's usable listing counts,
	// and /workspaces is uncounted for its own reason.
	reasons := make([]MountOmission, len(taking))
	reasons[1] = MountNoInventory
	counted, uncounted = CountMounts(taking, reasons)
	if len(counted) != 2 || taking[counted[1]].Filesystem.CurrentLocator != "file:///System/Volumes/Data/workspaces" {
		t.Fatalf("counted %v of %+v, want the root and the Data volume's workspaces", counted, taking)
	}
	if len(uncounted) != 1 || uncounted[0].Reason != MountNoInventory || uncounted[0].Mount.Filesystem.CurrentLocator != "file:///workspaces" {
		t.Fatalf("uncounted %+v, want /workspaces with no inventory", uncounted)
	}
}

// TestMachineUsageTakesWholeComponents keeps, for a usage of /data, the
// root and the Filesystem mounted at /data, and not the one at /data2,
// whose path only begins with the same letters.
func TestMachineUsageTakesWholeComponents(t *testing.T) {
	mounts := []UsageMount{{Path: ""}, {Path: "data"}, {Path: "data2"}}
	var got []string
	for _, mount := range takingPart(mounts, "data") {
		got = append(got, "/"+mount.Path)
	}
	if want := []string{"/", "/data"}; !slices.Equal(got, want) {
		t.Fatalf("mounts taking part in /data = %q, want %q", got, want)
	}
}
