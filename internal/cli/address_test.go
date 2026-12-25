// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// addressFixture is a Mac whose Data volume and a disk mounted inside it
// have no slug, a Linux machine's disk at / that has none either, and a
// Windows machine's disk that has none.
func addressFixture() (mac, linux, pc apiv1.Machine, filesystems []apiv1.Storage) {
	mac = apiv1.Machine{ID: "mch_d6jc2rofctc5g3p2m7f0", Slug: "mac"}
	linux = apiv1.Machine{ID: "mch_d6jc2rofctc5g3p2m7e0", Slug: "box"}
	pc = apiv1.Machine{ID: "mch_d6jc2rofctc5g3p2m7d0", Slug: "pc"}
	filesystems = []apiv1.Storage{
		{ID: "fs_d6jc2s8fctc5g3p2m7g0", Kind: apiv1.StorageKindFilesystem, Settings: filesystemSettingsFixture(apiv1.FilesystemSettings{
			MachineID: mac.ID, Path: "/System/Volumes/Data",
			BootVolumeGroup: &apiv1.BootVolumeGroup{Firmlinks: []apiv1.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}},
		})},
		{ID: "fs_d6jc2s8fctc5g3p2m7h0", Kind: apiv1.StorageKindFilesystem, Settings: filesystemSettingsFixture(apiv1.FilesystemSettings{MachineID: mac.ID, Path: "/System/Volumes/Data/mnt/Données A"})},
		{ID: "fs_d6jc2s8fctc5g3p2m7i0", Kind: apiv1.StorageKindFilesystem, Settings: filesystemSettingsFixture(apiv1.FilesystemSettings{MachineID: linux.ID, Path: "/"})},
		{ID: "fs_d6jc2s8fctc5g3p2m7j0", Kind: apiv1.StorageKindFilesystem, Settings: filesystemSettingsFixture(apiv1.FilesystemSettings{MachineID: pc.ID, Path: `D:\`})},
	}

	return mac, linux, pc, filesystems
}

// TestAddressOfAFilesystemWithoutASlug prints each path of a Filesystem
// that has no slug as its machine's path that places back in it: the Data
// volume's root as its mount, a child through its firmlink, a path inside
// a nested disk's mount point after the ID, a path of a disk at / and of a
// Windows drive in that machine's spelling.
func TestAddressOfAFilesystemWithoutASlug(t *testing.T) {
	mac, linux, pc, filesystems := addressFixture()
	at := func(index int, machine apiv1.Machine, path string) string {
		return resolved{storage: filesystems[index], machine: &machine, filesystems: filesystems}.at(path)
	}

	for _, c := range []struct{ got, want string }{
		{at(0, mac, ""), "mac:/System/Volumes/Data"},
		{at(0, mac, "Users/dana/a b"), "mac:/Users/dana/a b"},
		{at(0, mac, "Library"), "mac:/System/Volumes/Data/Library"},
		{at(0, mac, "mnt/Données A/x"), "fs_d6jc2s8fctc5g3p2m7g0:mnt/Données A/x"},
		{at(1, mac, ""), "mac:/System/Volumes/Data/mnt/Données A"},
		{at(1, mac, "x"), "mac:/System/Volumes/Data/mnt/Données A/x"},
		{at(2, linux, ""), "box:/"},
		{at(2, linux, `home/a\b`), `box:/home/a\b`},
		{at(3, pc, "data/x"), `pc:D:\data\x`},
		{resolved{storage: filesystems[0]}.at("Users"), "fs_d6jc2s8fctc5g3p2m7g0:Users"},
	} {
		if c.got != c.want {
			t.Errorf("address = %q, want %q", c.got, c.want)
		}
	}

	if label := (resolved{storage: filesystems[0], machine: &mac}).label(); label != "mac:/System/Volumes/Data" {
		t.Errorf("label = %q, want the root's address", label)
	}
	named := filesystems[0]
	named.Slug = new("data")
	if got := (resolved{storage: named, machine: &mac, filesystems: filesystems}).at("Users"); got != "data:Users" {
		t.Errorf("a Filesystem with a slug = %q, want data:Users", got)
	}
}

// TestStorageOperandTakesAFilesystemRoot sends the ID of the Filesystem
// whose root machine:/path names, and refuses a path inside one, and a
// word with a scheme.
func TestStorageOperandTakesAFilesystemRoot(t *testing.T) {
	mac, _, _, filesystems := addressFixture()
	s := &session{app: &app{host: thisHost()}, machines: map[string]apiv1.Machine{"mac": mac, mac.ID: mac}, filesystems: &filesystems}

	for _, word := range []string{"mac:/System/Volumes/Data", "mac:/System/Volumes/Data/", "mch_d6jc2rofctc5g3p2m7f0:/System/Volumes/Data"} {
		operand, err := parseOperand(thisHost(), operandStorage, word)
		if err != nil {
			t.Fatalf("parseOperand(%q) = %v", word, err)
		}
		if id, err := s.storageName(t.Context(), operand); err != nil || id != filesystems[0].ID {
			t.Errorf("storageName(%q) = %q, %v; want %s", word, id, err, filesystems[0].ID)
		}
	}

	for _, word := range []string{"mac:/Users/dana", "mac:/System/Volumes/Data/Library"} {
		_, err := s.storageName(t.Context(), word)
		if !isCode(err, apierr.CodeInvalidRequest) {
			t.Errorf("storageName(%q) = %v, want INVALID_REQUEST", word, err)
		}
	}
	if _, err := parseOperand(thisHost(), operandStorage, "https://h/x"); err == nil {
		t.Error("parseOperand(https://h/x) took a word with a scheme")
	}
	if name, err := s.storageName(t.Context(), "work"); err != nil || name != "work" {
		t.Errorf("storageName(work) = %q, %v; want it as typed", name, err)
	}
}
