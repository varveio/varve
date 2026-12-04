// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocateInFindsTheMountALookupReaches(t *testing.T) {
	data, err := os.ReadFile("testdata/mountinfo.devcontainer")
	if err != nil {
		t.Fatal(err)
	}
	// Two mounts at /mnt/data, the later covering the earlier, and a mount
	// at /mnt/old/inner covered at its ancestor by a later mount at /mnt/old.
	extra := "900 763 0:200 / /mnt/data rw - ext4 /dev/sdb1 rw\n" +
		"901 763 0:201 / /mnt/data rw - ext4 /dev/sdc1 rw\n" +
		"902 763 0:202 / /mnt/old/inner rw - ext4 /dev/sdd1 rw\n" +
		"903 763 0:203 / /mnt/old rw - ext4 /dev/sde1 rw\n"
	table, err := ParseMountinfo(string(data) + extra)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name      string
		directory string
		wantID    int
		wantPoint string
		wantPath  string
	}{
		{name: "inside a mount", directory: "/data/resident/projects/a", wantID: 775, wantPoint: "/data/resident", wantPath: "projects/a"},
		{name: "top of a mount", directory: "/data/resident/.packages", wantID: 782, wantPoint: "/data/resident/.packages", wantPath: ""},
		{name: "a mount of a mount", directory: "/projects/example-tools/node_modules/x", wantID: 778, wantPoint: "/projects/example-tools/node_modules", wantPath: "x"},
		{name: "covered at its mount point", directory: "/mnt/data/runs", wantID: 901, wantPoint: "/mnt/data", wantPath: "runs"},
		{name: "covered at an ancestor", directory: "/mnt/old/inner", wantID: 903, wantPoint: "/mnt/old", wantPath: "inner"},
		{name: "the root", directory: "/", wantID: 763, wantPoint: "/", wantPath: ""},
		{name: "a folder of the root", directory: "/srv/data", wantID: 763, wantPoint: "/", wantPath: "srv/data"},
		{name: "a sibling sharing a prefix", directory: "/data/residentx", wantID: 763, wantPoint: "/", wantPath: "data/residentx"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mount, relative, ok := locateIn(table, test.directory)
			if !ok {
				t.Fatal("no mount found")
			}
			if mount.ID != test.wantID || mount.Point != test.wantPoint || relative != test.wantPath {
				t.Fatalf("locateIn(%q) = %d %q %q, want %d %q %q", test.directory, mount.ID, mount.Point, relative, test.wantID, test.wantPoint, test.wantPath)
			}
		})
	}
}

func TestPathOnVolumeSpellsAFirmlinkedFolderOnTheDataVolume(t *testing.T) {
	firmlinks := ParseFirmlinkPairs("/AppleInternal\tAppleInternal\n/Applications\tApplications\n/Volumes\tVolumes\n")

	for _, test := range []struct {
		name      string
		point     string
		directory string
		want      string
		wantOK    bool
	}{
		{name: "the reached volume contains it", point: "/Volumes/Media", directory: "/Volumes/Media/runs", want: "runs", wantOK: true},
		{name: "through a firmlink", point: "/System/Volumes/Data", directory: "/Applications/alice/proj", want: "Applications/alice/proj", wantOK: true},
		{name: "a firmlink itself", point: "/System/Volumes/Data", directory: "/Applications", want: "Applications", wantOK: true},
		{name: "by its own spelling", point: "/System/Volumes/Data", directory: "/System/Volumes/Data/Applications/alice", want: "Applications/alice", wantOK: true},
		{name: "neither", point: "/System/Volumes/Data", directory: "/opt/tool", wantOK: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := pathOnVolume(test.point, test.directory, firmlinks)
			if ok != test.wantOK || got != test.want {
				t.Fatalf("pathOnVolume = %q %v, want %q %v", got, ok, test.want, test.wantOK)
			}
		})
	}
}

func TestLocateConfirmsATemporaryFolder(t *testing.T) {
	if !Supported {
		t.Skip("this platform has no mount lookup")
	}
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	opened, err := os.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	location, err := Locate(t.Context(), opened, directory)
	if err != nil {
		t.Fatal(err)
	}
	if location.Top() || location.Mount == "" {
		t.Fatalf("a fresh temporary folder = %+v, want a folder inside an identified mount", location)
	}

	// The opened directory decides: another directory's descriptor under
	// this path is not confirmed.
	other, err := os.Open("/proc")
	if err != nil {
		t.Skip("no /proc to open")
	}
	defer other.Close()
	if _, err := Locate(t.Context(), other, directory); !errors.Is(err, ErrUnverified) {
		t.Fatalf("Locate with another mount's directory = %v, want ErrUnverified", err)
	}
}

// TestLocateOnVolumeDecidesByIdentity refuses a spelling that names
// another directory, or no directory of the volume.
func TestLocateOnVolumeDecidesByIdentity(t *testing.T) {
	firmlinks := ParseFirmlinkPairs("/Applications\tApplications\n")
	opened := map[string]bool{}
	same := func(spelling string) bool { return opened[spelling] }

	asTyped := func(directory string) (string, error) { return directory, nil }

	if _, err := locateOnVolume("/Volumes/Media", "/Volumes/Media/runs", firmlinks, asTyped, func(string) bool { return false }); !errors.Is(err, ErrUnverified) {
		t.Fatalf("a spelling that names no directory of the volume = %v, want ErrUnverified", err)
	}

	opened = map[string]bool{"/System/Volumes/Data/Applications/alice": true}
	if relative, err := locateOnVolume("/System/Volumes/Data", "/Applications/alice", firmlinks, asTyped, same); err != nil || relative != "Applications/alice" {
		t.Fatalf("a firmlinked folder = %q %v, want Applications/alice", relative, err)
	}
	opened = map[string]bool{}
	if _, err := locateOnVolume("/System/Volumes/Data", "/Applications/alice", firmlinks, asTyped, same); !errors.Is(err, ErrUnverified) {
		t.Fatalf("a firmlink spelling that names another directory = %v, want ErrUnverified", err)
	}
}

// TestLocateOnVolumeTakesTheDiskSpelling types a folder in another case on
// a case-insensitive volume, at the firmlink or the volume's top and lower
// down, and finds it in the disk's spelling (docs/concepts/targets.md). The
// fake volume answers as macOS does: F_GETPATH reports the disk's spelling,
// and lstat finds a folder in any case.
func TestLocateOnVolumeTakesTheDiskSpelling(t *testing.T) {
	firmlinks := ParseFirmlinkPairs("/Library\tLibrary\n")
	folders := []string{"/Library/Studio/Proj", "/Volumes/Media"}
	onVolume := []string{"/System/Volumes/Data/Library/Studio/Proj", "/Volumes/Media"}

	// reportedPath stands in for F_GETPATH on the folder opened at typed.
	reportedPath := func(typed string) (string, error) {
		for _, folder := range folders {
			if strings.EqualFold(folder, typed) {
				return folder, nil
			}
		}
		return "", fs.ErrNotExist
	}
	same := func(spelling string) bool {
		for _, folder := range onVolume {
			if strings.EqualFold(folder, spelling) {
				return true
			}
		}
		return false
	}

	for _, test := range []struct {
		name  string
		point string
		typed string
		want  string
	}{
		{name: "another case at the firmlink", point: "/System/Volumes/Data", typed: "/library/studio/proj", want: "Library/Studio/Proj"},
		{name: "another case lower down", point: "/System/Volumes/Data", typed: "/Library/studio/proj", want: "Library/Studio/Proj"},
		{name: "another case at the volume's top", point: "/Volumes/Media", typed: "/volumes/media", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			relative, err := locateOnVolume(test.point, test.typed, firmlinks, reportedPath, same)
			if err != nil || relative != test.want {
				t.Fatalf("%s = %q %v, want %q", test.typed, relative, err, test.want)
			}
		})
	}
}
