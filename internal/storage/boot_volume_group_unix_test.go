// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package storage_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/teststorage"
)

func slashOr(data string) func(context.Context, string) (mounts.Location, error) {
	return func(ctx context.Context, directory string) (mounts.Location, error) {
		if directory == data || strings.HasPrefix(directory, data+"/") {
			return mountTable{data}.locate(ctx, directory)
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/")}, nil
	}
}

func portableDetails(t *testing.T, err error, code apierr.Code) map[string]any {
	t.Helper()
	assertCode(t, err, code)
	var portable *apierr.Error
	errors.As(err, &portable)
	return portable.Details()
}

func TestAddingTheDataVolumeRecordsItsGroupAndARepeatRecordsItAgain(t *testing.T) {
	ctx := context.Background()
	disk, data, short := macDisk(t)
	machine := mountedMachine(everyFolderIsATop)
	machine.BootDisk = disk
	service := testServiceWith(t, machine, storage.Readers{})

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	group := added.Resource.Filesystem.BootVolumeGroup
	want := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: short, FilesystemPath: "Users"}}}
	if !reflect.DeepEqual(group, want) {
		t.Fatalf("group = %+v, want %+v", group, want)
	}

	disk.firmlinks = append(disk.firmlinks, mounts.Firmlink{Source: short + "2", Target: "Users2"})
	again, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if again.Created || again.Resource.ID() != added.Resource.ID() || len(again.Resource.Filesystem.BootVolumeGroup.Firmlinks) != 2 {
		t.Fatalf("repeat = %+v, want the same Filesystem with the new firmlink", again)
	}

	disk.err = &mounts.FirmlinkError{MachinePath: short, Reason: "it could not be inspected", Err: errors.New("I/O")}
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true})
	if details := portableDetails(t, err, apierr.CodeUnavailable); details["machine_path"] != short {
		t.Fatalf("details = %v, want the machine path", details)
	}
	kept, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil || len(kept[0].BootVolumeGroup.Firmlinks) != 2 {
		t.Fatalf("after a failed inspection, Filesystems = (%+v, %v), want the stored group kept", kept, err)
	}

	disk.err = &mounts.FirmlinkError{MachinePath: short, Reason: "hidden", Conflict: true}
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true})
	portableDetails(t, err, apierr.CodeFilesystemConflict)
}

func TestTheSealedSystemIsNotAdded(t *testing.T) {
	ctx := context.Background()
	disk, data, _ := macDisk(t)
	machine := mountedMachine(slashOr(data))
	machine.BootDisk = disk
	service := testServiceWith(t, machine, storage.Readers{})

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/", MountOnly: true})
	details := portableDetails(t, err, apierr.CodeInvalidRequest)
	if details["option"] != "locator" || details["data_volume"] != data {
		t.Fatalf("details = %v, want the Data volume named", details)
	}

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir()})
	portableDetails(t, err, apierr.CodeInvalidRequest)
	assertNothingCreated(t, service)
}

func TestTwoFilesystemsAreNeverAtOnePlace(t *testing.T) {
	ctx := context.Background()
	disk, data, short := macDisk(t)
	machine := mountedMachine(everyFolderIsATop)
	machine.BootDisk = disk
	service := testServiceWith(t, machine, storage.Readers{})

	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true}); err != nil {
		t.Fatal(err)
	}
	long, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: filepath.Join(data, "Users", "me", "proj"), MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: filepath.Join(short, "me", "proj"), MountOnly: true})
	if details := portableDetails(t, err, apierr.CodeFilesystemConflict); details["existing_id"] != long.Resource.ID().String() {
		t.Fatalf("details = %v, want the Filesystem at the other spelling named", details)
	}
}

func TestAGroupThatWouldPutTwoFilesystemsAtOnePlaceIsRefused(t *testing.T) {
	ctx := context.Background()
	disk, data, short := macDisk(t)
	service := testServiceWith(t, mountedMachine(everyFolderIsATop), storage.Readers{})

	for index, directory := range []string{data, filepath.Join(data, "Users", "me", "proj"), filepath.Join(short, "me", "proj")} {
		slug := fmt.Sprintf("place-%d", index)
		if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true, Slug: &slug}); err != nil {
			t.Fatal(err)
		}
	}

	// A second service over the same record reads the boot disk the first,
	// which recorded the three without a group, did not.
	machine := mountedMachine(everyFolderIsATop)
	machine.Files = localfs.Inspector{}
	machine.BootDisk = disk
	booted := teststorage.New(storeOf(t, service), machine, storage.Readers{}, nil, nil)

	_, err := booted.AddFilesystem(ctx, storage.NewFilesystem{Folder: data, MountOnly: true})
	portableDetails(t, err, apierr.CodeFilesystemConflict)
	page, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, filesystem := range page {
		if filesystem.BootVolumeGroup != nil {
			t.Fatalf("%s has a group, want the stored one (none) kept", filesystem.CurrentLocator)
		}
	}
}

// TestARefusedRepeatWritesNothing repeats the Data volume's add where its
// own marker is found but not yet expected, and the firmlinks cannot be
// inspected: the add is refused and the Filesystem is left as it was.
func TestARefusedRepeatWritesNothing(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	markers := newAliasDisk()
	disk := &bootDisk{data: "/data", firmlinks: []mounts.Firmlink{{Source: "/Users", Target: "Users"}}}
	service := markerServiceOver(t, store, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: markers, BootDisk: disk})

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/data", MountOnly: true})
	if err != nil || added.Resource.Filesystem.MarkerExpected {
		t.Fatalf("add = (%+v, %v), want a Filesystem that does not expect its marker", added, err)
	}
	markers.markers["/data"] = added.Resource.ID().String()
	disk.err = &mounts.FirmlinkError{MachinePath: "/Users", Reason: "it could not be inspected", Err: errors.New("I/O")}

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/data", MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	kept, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil || !reflect.DeepEqual(kept[0], *added.Resource.Filesystem) {
		t.Fatalf("after a refused repeat, Filesystem = (%+v, %v), want it unchanged", kept, err)
	}
}

// caseInsensitiveDisk is a case-insensitive volume: two locators that differ
// only in case are one directory, and the mount lookup finds every spelling
// of data at the top of the volume at data, whose ID is mounted.
type caseInsensitiveDisk struct {
	data    string
	mounted string
}

func (caseInsensitiveDisk) InspectFilesystem(locator string) (storage.FilesystemRegistration, error) {
	return storage.FilesystemRegistration{DeclaredLocator: locator, CurrentLocator: locator}, nil
}

func (caseInsensitiveDisk) SameDirectory(registration storage.FilesystemRegistration, locator string) bool {
	return strings.EqualFold(registration.CurrentLocator, locator)
}

func (caseInsensitiveDisk) LookAtPath(_ context.Context, _, path string) (string, error) {
	return path, nil
}

func (disk *caseInsensitiveDisk) locate(_ context.Context, directory string) (mounts.Location, error) {
	if strings.EqualFold(directory, disk.data) {
		return mounts.Location{Point: disk.data, Mount: disk.mounted}, nil
	}
	if len(directory) > len(disk.data) && strings.EqualFold(directory[:len(disk.data)+1], disk.data+"/") {
		return mounts.Location{Point: disk.data, Path: directory[len(disk.data)+1:], Mount: disk.mounted}, nil
	}
	return mounts.Location{Point: directory, Mount: "other"}, nil
}

// caseInsensitiveService is a service over a fresh record on a Mac whose
// Data volume, at /System/Volumes/Data with the ID 1000005:1a, is on a
// case-insensitive disk, and whose marker disk is the one markers gives
// for that volume.
func caseInsensitiveService(t *testing.T, markers func(*caseInsensitiveDisk) storage.MarkerDisk) (*storage.Service, *storesqlite.Store, *caseInsensitiveDisk, *bootDisk) {
	t.Helper()
	store := openTestStore(context.Background(), t, filepath.Join(t.TempDir(), "varve.db"))
	volume := &caseInsensitiveDisk{data: "/System/Volumes/Data", mounted: "1000005:1a"}
	disk := &bootDisk{data: volume.data, id: volume.mounted, firmlinks: []mounts.Firmlink{{Source: "/Users", Target: "Users"}}}
	machine := storage.Machine{
		Files:    volume,
		Locate:   volume.locate,
		Markers:  markers(volume),
		BootDisk: disk,
		Hostname: func() (string, error) { return testOwnMachine.Name, nil },
	}
	service := teststorage.New(store, machine, storage.Readers{}, nil, nil)
	testStores.Store(service, store)

	return service, store, volume, disk
}

// agreeingMarkers is a marker disk with no marker whose tops agree with the
// mount lookup of volume.
func agreeingMarkers(volume *caseInsensitiveDisk) storage.MarkerDisk {
	return locatedDisk{aliasDisk: &aliasDisk{}, locate: volume.locate}
}

// swappingMarkers is a marker disk with no marker whose every top is on the
// volume volume.mounted names.
func swappingMarkers(volume *caseInsensitiveDisk) storage.MarkerDisk {
	return swappingMountDisk{aliasDisk: &aliasDisk{}, mounted: &volume.mounted}
}

// TestTheDataVolumeIsAddedOnlyByItsMountPointsSpelling adds the boot Data
// volume by another case of its mount point: the add is refused, naming the
// spelling to use, and nothing is recorded; the mount point's own spelling
// is added with its group.
func TestTheDataVolumeIsAddedOnlyByItsMountPointsSpelling(t *testing.T) {
	ctx := context.Background()
	service, _, _, _ := caseInsensitiveService(t, swappingMarkers)
	slug := "boot-data"

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/system/volumes/data"})
	if details := portableDetails(t, err, apierr.CodeInvalidRequest); details["data_volume"] != "/System/Volumes/Data" {
		t.Fatalf("details = %v, want the mount point's spelling named", details)
	}
	assertNothingCreated(t, service)

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/System/Volumes/Data"})
	if err != nil || added.Resource.Filesystem.BootVolumeGroup == nil {
		t.Fatalf("add of the mount point = (%+v, %v), want its group", added.Resource.Filesystem.BootVolumeGroup, err)
	}
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/system/volumes/data"})
	assertCode(t, err, apierr.CodeInvalidRequest)
}

// TestTheDataVolumeIsMovedToOnlyByItsMountPointsSpelling moves a Filesystem
// to another case of the boot Data volume's mount point: the move is
// refused as the add of that folder is, naming the spelling to use, and the
// Filesystem stays where it was.
func TestTheDataVolumeIsMovedToOnlyByItsMountPointsSpelling(t *testing.T) {
	ctx := context.Background()
	service, store, _, _ := caseInsensitiveService(t, agreeingMarkers)
	slug := "disk"
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/Volumes/disk", MountOnly: true}); err != nil {
		t.Fatal(err)
	}
	before, err := store.ListFilesystems(ctx)
	if err != nil {
		t.Fatal(err)
	}

	spelling := "/system/volumes/data"
	_, added := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: spelling, MountOnly: true})
	_, moved := service.UpdateStorage(ctx, storage.StorageRef{Slug: slug}, storage.StorageUpdate{Filesystem: &storage.FilesystemUpdate{Path: &spelling}})
	if details := portableDetails(t, moved, apierr.CodeInvalidRequest); details["data_volume"] != "/System/Volumes/Data" {
		t.Fatalf("details = %v, want the mount point's spelling named", details)
	}
	if added == nil || moved.Error() != added.Error() {
		t.Fatalf("move refused with %v, want the add's refusal %v", moved, added)
	}

	after, err := store.ListFilesystems(ctx)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("after a refused move, Filesystems = (%+v, %v), want them unchanged", after, err)
	}
}

// TestTheDataVolumeIsMovedToByItsMountPointsSpelling moves a Filesystem to
// the boot Data volume's mount point as the mount table spells it: the move
// is taken, with the volume's group, within a short deadline, so a check
// that waits on the update's own transaction fails here instead of hanging.
func TestTheDataVolumeIsMovedToByItsMountPointsSpelling(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	service, _, _, _ := caseInsensitiveService(t, agreeingMarkers)
	slug := "disk"
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/Volumes/disk", MountOnly: true}); err != nil {
		t.Fatal(err)
	}

	target := "/System/Volumes/Data"
	moved, err := service.UpdateStorage(ctx, storage.StorageRef{Slug: slug}, storage.StorageUpdate{Filesystem: &storage.FilesystemUpdate{Path: &target}})
	if err != nil {
		t.Fatalf("move to %s: %v", target, err)
	}
	if moved.Filesystem.CurrentLocator != "file:///System/Volumes/Data" || moved.Filesystem.BootVolumeGroup == nil {
		t.Fatalf("moved Filesystem = (%s, %+v), want it at the mount point with its group", moved.Filesystem.CurrentLocator, moved.Filesystem.BootVolumeGroup)
	}
}

// TestAFilesystemIsMovedOffTheBootDataVolume moves the Filesystem recorded
// at the boot Data volume to an ordinary mount: the move is taken, without
// a group, within a short deadline, so a check that waits on the update's
// own transaction fails here instead of hanging.
func TestAFilesystemIsMovedOffTheBootDataVolume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	service, _, _, _ := caseInsensitiveService(t, agreeingMarkers)
	slug := "boot-data"
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/System/Volumes/Data", MountOnly: true}); err != nil {
		t.Fatal(err)
	}

	target := "/Volumes/disk"
	moved, err := service.UpdateStorage(ctx, storage.StorageRef{Slug: slug}, storage.StorageUpdate{Filesystem: &storage.FilesystemUpdate{Path: &target}})
	if err != nil {
		t.Fatalf("move to %s: %v", target, err)
	}
	if moved.Filesystem.CurrentLocator != "file:///Volumes/disk" || moved.Filesystem.BootVolumeGroup != nil {
		t.Fatalf("moved Filesystem = (%s, %+v), want it at %s without a group", moved.Filesystem.CurrentLocator, moved.Filesystem.BootVolumeGroup, target)
	}
}

// TestADataVolumeStoredUnderAnotherCaseIsRefusedOnRepeat repeats the add of
// a Data volume recorded under another case before the rule: the repeat is
// refused and the record is left as it was; and where the lookup finds
// another volume at the Data volume's mount point, it is UNAVAILABLE.
func TestADataVolumeStoredUnderAnotherCaseIsRefusedOnRepeat(t *testing.T) {
	ctx := context.Background()
	service, store, volume, _ := caseInsensitiveService(t, agreeingMarkers)
	recorded := storage.FilesystemRecord{ID: extid.Payload{7}, DeclaredLocator: "file:///system/volumes/data", CurrentLocator: "file:///system/volumes/data", BootVolumeGroup: &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{}}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	addRecordedVolume(t, ctx, store, recorded)
	before, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/system/volumes/data", MountOnly: true})
	assertCode(t, err, apierr.CodeInvalidRequest)
	volume.mounted = "1000009:1a"
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/system/volumes/data", MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	after, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("after refused repeats, Filesystems = (%+v, %v), want them unchanged", after, err)
	}
}

// TestARepeatWithAnUnchangedGroupStillRefusesAMovedFilesystem moves the Data
// volume's Filesystem while an add_mount repeat verifies a group that has
// not changed: the repeat is refused before it registers anything.
func TestARepeatWithAnUnchangedGroupStillRefusesAMovedFilesystem(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	disk := &bootDisk{data: "/data", firmlinks: []mounts.Firmlink{{Source: "/Users", Target: "Users"}}}
	machine := mountedMachine(func(_ context.Context, directory string) (mounts.Location, error) {
		if rest, below := strings.CutPrefix(directory, "/data/"); below {
			return mounts.Location{Point: "/data", Path: rest}, nil
		}
		return mounts.Location{Point: directory}, nil
	})
	machine.BootDisk = disk
	service := markerServiceOver(t, store, markerNow, machine)

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/data", MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()
	disk.verifying = func() {
		_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, added.Resource.Filesystem.UpdatedAt, func(resource storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			resource.Filesystem.DeclaredLocator = "file:///elsewhere"
			resource.Filesystem.CurrentLocator = "file:///elsewhere"
			resource.Filesystem.MarkerExpected = true
			return resource, nil
		}, storage.UpdateStorageOptions{})
		if err != nil {
			t.Error(err)
		}
	}

	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/data/projects/new"})
	assertCode(t, err, apierr.CodeFilesystemConflict)
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "projects/new"); err == nil {
		t.Fatal("a refused repeat registered its path in the moved Filesystem")
	}
}

// TestAddMountNeverReachesTheDataVolumeUnderAnotherSpelling adds the boot
// Data volume with add_mount by another case of its mount point, and then,
// with a Data Filesystem recorded under another case and another volume at
// the Data volume's mount point, adds a folder there: the first is refused
// naming the spelling to use and the second is UNAVAILABLE, and neither
// writes a Filesystem, a group or a registration.
func TestAddMountNeverReachesTheDataVolumeUnderAnotherSpelling(t *testing.T) {
	ctx := context.Background()
	service, store, volume, _ := caseInsensitiveService(t, agreeingMarkers)

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/system/volumes/data"})
	if details := portableDetails(t, err, apierr.CodeInvalidRequest); details["data_volume"] != "/System/Volumes/Data" {
		t.Fatalf("details = %v, want the mount point's spelling named", details)
	}
	assertNothingCreated(t, service)

	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	recorded := storage.FilesystemRecord{ID: extid.Payload{7}, DeclaredLocator: "file:///system/volumes/data", CurrentLocator: "file:///system/volumes/data", BootVolumeGroup: group, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	addRecordedVolume(t, ctx, store, recorded)
	volume.mounted = "1000009:1a"
	_, err = service.AddFilesystem(ctx, storage.NewFilesystem{Folder: "/System/Volumes/Data/projects/new"})
	assertCode(t, err, apierr.CodeUnavailable)
	kept, err := store.GetFilesystemByID(ctx, recorded.ID)
	if err != nil || !reflect.DeepEqual(kept.BootVolumeGroup, group) {
		t.Fatalf("recorded Filesystem = (%+v, %v), want its group kept", kept.BootVolumeGroup, err)
	}
	if _, err := store.GetRegisteredPath(ctx, extid.StorageOrMachineID{ID: extid.ID{Type: extid.Filesystem, Payload: recorded.ID}}, "projects/new"); err == nil {
		t.Fatal("a refused add_mount registered its path")
	}
}

// TestAnAliasNeverReturnsAGroupUnderAnotherSpelling adds a Filesystem
// holding the boot volume group through another case of its locator after
// the mount table stops listing a Data volume: the add is refused naming the
// recorded spelling, whose repeat then records the group again.
func TestAnAliasNeverReturnsAGroupUnderAnotherSpelling(t *testing.T) {
	ctx := context.Background()
	service, _, _, disk := caseInsensitiveService(t, swappingMarkers)
	slug := "boot-data"
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/System/Volumes/Data"}); err != nil {
		t.Fatal(err)
	}
	disk.data, disk.id = "", ""

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/system/volumes/data"})
	if details := portableDetails(t, err, apierr.CodeInvalidRequest); details["data_volume"] != "/System/Volumes/Data" {
		t.Fatalf("details = %v, want the recorded spelling named", details)
	}
	again, err := service.AddFilesystem(ctx, storage.NewFilesystem{Slug: &slug, Folder: "/System/Volumes/Data"})
	if err != nil || again.Resource.Filesystem.BootVolumeGroup != nil {
		t.Fatalf("repeat at the recorded spelling = (%+v, %v), want the group recorded again, now none", again.Resource.Filesystem.BootVolumeGroup, err)
	}
}

// TestTwoIdenticalAddsAtOnceReturnOneFilesystem commits a second add of the
// same locator after the first has looked for an existing Filesystem and
// before it inserts: the first returns the Filesystem the second added.
