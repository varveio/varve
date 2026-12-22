// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// bootDisk stands in for a Mac's boot disk: its Data volume's mount point,
// "" for none, and its volume ID; the firmlinks it verifies or the error it
// gives; and verifying, when set, runs while they are verified.
type bootDisk struct {
	data      string
	id        string
	firmlinks []mounts.Firmlink
	err       error
	verifying func()
}

func (disk *bootDisk) DataVolume(context.Context) (mounts.DataVolume, error) {
	return mounts.DataVolume{Point: disk.data, ID: disk.id}, nil
}

func (disk *bootDisk) Firmlinks(_ context.Context, data mounts.DataVolume) ([]mounts.Firmlink, error) {
	if data != (mounts.DataVolume{Point: disk.data, ID: disk.id}) {
		return nil, errors.New("verified another volume")
	}
	if disk.verifying != nil {
		disk.verifying()
	}
	return disk.firmlinks, disk.err
}

// macDisk lays out a fake Mac in a temporary directory: data is the Data
// volume, and short a folder of the sealed system whose firmlink leads to
// data's Users.
func macDisk(t *testing.T) (disk *bootDisk, data, short string) {
	t.Helper()
	top := realDirectory(t)
	data = mkdir(t, filepath.Join(top, "data"))
	mkdir(t, filepath.Join(data, "Users", "me", "proj"))
	short = mkdir(t, filepath.Join(top, "Users"))
	mkdir(t, filepath.Join(short, "me", "proj"))

	return &bootDisk{data: data, firmlinks: []mounts.Firmlink{{Source: short, Target: "Users"}}}, data, short
}

// everyFolderIsATop answers every mount lookup with the folder as a mount's
// top.
func everyFolderIsATop(_ context.Context, directory string) (mounts.Location, error) {
	return mounts.Location{Point: directory}, nil
}

// slashOr answers a mount lookup with the top of data for a folder in it,
// and / for any other folder.
func TestAnotherFilesystemHasNoGroup(t *testing.T) {
	ctx := context.Background()
	disk, _, _ := macDisk(t)
	machine := mountedMachine(everyFolderIsATop)
	machine.BootDisk = disk
	service := testServiceWith(t, machine, storage.Readers{})

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: realDirectory(t), MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if added.Resource.Filesystem.BootVolumeGroup != nil {
		t.Fatalf("group = %+v, want none", added.Resource.Filesystem.BootVolumeGroup)
	}
}

// TestTwoIdenticalAddsAtOnceReturnOneFilesystem commits a second add of the
// same locator after the first has looked for an existing Filesystem and
// before it inserts: the first returns the Filesystem the second added.
func TestTwoIdenticalAddsAtOnceReturnOneFilesystem(t *testing.T) {
	ctx := context.Background()
	directory := realDirectory(t)
	var service *storage.Service
	var concurrent *storage.FilesystemAdded
	lookups := 0
	service = testServiceWith(t, mountedMachine(func(ctx context.Context, directory string) (mounts.Location, error) {
		lookups++
		// The first add's second lookup is the check just before its insert.
		if lookups == 2 {
			added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
			if err != nil {
				t.Errorf("the concurrent add: %v", err)
			}
			concurrent = &added
		}
		return mounts.Location{Point: directory}, nil
	}), storage.Readers{})

	first, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	if err != nil {
		t.Fatalf("the first add = %v, want the Filesystem the concurrent add created", err)
	}
	if concurrent == nil || !concurrent.Created || first.Created || first.Resource.ID() != concurrent.Resource.ID() {
		t.Fatalf("first = %+v, concurrent = %+v, want one Filesystem created once", first, concurrent)
	}
}

func addRecordedVolume(t *testing.T, ctx context.Context, store *storesqlite.Store, record storage.FilesystemRecord) {
	t.Helper()
	added, err := store.AddFilesystem(ctx, storage.FilesystemAddition{
		Record:  record,
		Own:     testOwnMachine,
		Now:     record.UpdatedAt,
		Judge:   func(*storage.Resource, storage.FilesystemByID) (bool, error) { return false, nil },
		Recheck: func(context.Context) error { return nil },
	})
	if err != nil || !added.Created {
		t.Fatalf("add recorded volume = (%+v, %v), want a new Filesystem", added, err)
	}
}

// swappingMountDisk is a marker disk whose every top reports the mount
// mounted names, so a test can swap the volume between two looks.
type swappingMountDisk struct {
	*aliasDisk
	mounted *string
}

func (disk swappingMountDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	top, err := disk.aliasDisk.ReadTop(ctx, directory)
	top.Location.Mount = *disk.mounted
	return top, err
}

func (disk swappingMountDisk) OpenTop(ctx context.Context, directory string) (storage.OpenedTop, error) {
	opened, err := disk.aliasDisk.OpenTop(ctx, directory)
	if err != nil {
		return nil, err
	}
	held := opened.(*aliasOpened)
	held.top.Location.Mount = *disk.mounted
	return held, nil
}

// TestAddMountWritesNothingWhenTheVolumeIsSwappedAfterItsLookup records a
// Data Filesystem under another case, no longer reachable there, whose
// marker is at the Data volume's mount point, then swaps another volume in
// there right after add_mount's one lookup: the add is refused with UNAVAILABLE, and the recorded
// Filesystem keeps its place and group and gets no registration.
func TestAddMountWritesNothingWhenTheVolumeIsSwappedAfterItsLookup(t *testing.T) {
	ctx := context.Background()
	// The mock keeps the Mac Data volume layout and firmlinks. Its
	// absolute I/O paths use the host spelling accepted by AddFilesystem.
	data := nativeFixturePath(t, "/System/Volumes/Data")
	projects := filepath.Join(data, "projects")
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	markers := newAliasDisk()
	mounted := "1000005:1a"
	service := markerServiceOver(t, store, markerNow, storage.Machine{
		Locate: func(_ context.Context, directory string) (mounts.Location, error) {
			location := mounts.Location{Point: directory, Mount: mounted}
			if rest, below := strings.CutPrefix(directory, data+string(filepath.Separator)); below {
				location = mounts.Location{Point: data, Path: filepath.ToSlash(rest), Mount: mounted}
			}
			// Another volume is mounted at the Data volume's mount point
			// once the first lookup has answered.
			mounted = "1000009:1a"
			return location, nil
		},
		Markers:  swappingMountDisk{aliasDisk: markers, mounted: &mounted},
		BootDisk: &bootDisk{data: data, id: "1000005:1a", firmlinks: []mounts.Firmlink{{Source: "/Users", Target: "Users"}}},
	})

	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	legacyLocator := nativeFixtureURI(nativeFixturePath(t, "/system/volumes/data"))
	legacy := storage.FilesystemRecord{ID: extid.Payload{7}, DeclaredLocator: legacyLocator, CurrentLocator: legacyLocator, BootVolumeGroup: group, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	addRecordedVolume(t, ctx, store, legacy)
	markers.markers[data] = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: legacy.ID}}.String()
	markers.gone[nativeFixturePath(t, "/system/volumes/data")] = true

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: filepath.Join(projects, "new")})
	assertCode(t, err, apierr.CodeUnavailable)
	kept, err := store.GetFilesystemByID(ctx, legacy.ID)
	if err != nil || kept.CurrentLocator != legacy.CurrentLocator || !reflect.DeepEqual(kept.BootVolumeGroup, group) {
		t.Fatalf("recorded Filesystem = (%+v, %v), want it at its place with its group", kept, err)
	}
	if _, err := store.GetRegisteredPath(ctx, extid.StorageOrMachineID{ID: extid.ID{Type: extid.Filesystem, Payload: legacy.ID}}, "projects/new"); err == nil {
		t.Fatal("a refused add_mount registered its path")
	}
}

// TestAddMountReuseWritesNothingWhenAMountAppearsDuringVerification mounts
// a volume at /System/Volumes/Data/projects while an add_mount of a folder
// in it, reusing the Data volume's Filesystem, verifies the firmlinks: the
// add is refused with UNAVAILABLE and the outer Filesystem gets no
// registration.
func TestAddMountReuseWritesNothingWhenAMountAppearsDuringVerification(t *testing.T) {
	ctx := context.Background()
	// The mock keeps the Mac Data volume layout and firmlinks. Its
	// absolute I/O paths use the host spelling accepted by AddFilesystem.
	data := nativeFixturePath(t, "/System/Volumes/Data")
	projects := filepath.Join(data, "projects")
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	disk := &bootDisk{data: data, firmlinks: []mounts.Firmlink{{Source: "/Users", Target: "Users"}}}
	nested := false
	machine := mountedMachine(func(_ context.Context, directory string) (mounts.Location, error) {
		if rest, below := strings.CutPrefix(directory, projects+string(filepath.Separator)); below && nested {
			return mounts.Location{Point: projects, Path: filepath.ToSlash(rest), Mount: "nested"}, nil
		}
		if rest, below := strings.CutPrefix(directory, data+string(filepath.Separator)); below {
			return mounts.Location{Point: data, Path: filepath.ToSlash(rest)}, nil
		}
		return mounts.Location{Point: directory}, nil
	})
	machine.BootDisk = disk
	service := markerServiceOver(t, store, markerNow, machine)

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true, Slug: stringPointer("boot-data")})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()
	disk.verifying = func() { nested = true }

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: filepath.Join(projects, "new")})
	assertCode(t, err, apierr.CodeUnavailable)
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "projects/new"); err == nil {
		t.Fatal("a refused add_mount registered its path in the outer Filesystem")
	}
}
