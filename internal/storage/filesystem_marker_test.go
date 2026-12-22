// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// aliasDisk is a marker disk on which two directories are one directory,
// as a bind mount of a root at a second mount point makes them, and every
// directory is the top of a mount.
type aliasDisk struct {
	markers map[string]string
	inode   map[string]uint64
	devices map[string]uint64
	// opened lists every directory ReadTop opened.
	opened []string
	// gone lists directories that no longer exist.
	gone map[string]bool
}

func (disk *aliasDisk) top(directory string) storage.TopMarker {
	top := storage.TopMarker{Directory: directory, Marker: filepath.Join(directory, localfs.MarkerName), Location: mounts.Location{Point: directory}, Device: 1 + disk.devices[directory], Inode: disk.inode[directory]}
	if id, ok := disk.markers[directory]; ok {
		top.State = storage.MarkerNamed
		top.ID = id
	}
	return top
}

func (disk *aliasDisk) ReadTop(_ context.Context, directory string) (storage.TopMarker, error) {
	disk.opened = append(disk.opened, directory)
	if disk.gone[directory] {
		return storage.TopMarker{Directory: directory}, storage.ErrDirectoryUnreachable
	}
	return disk.top(directory), nil
}

func (disk *aliasDisk) CreateMarker(_ context.Context, directory, _, id string) (storage.TopMarker, error) {
	if _, ok := disk.markers[directory]; ok {
		return disk.top(directory), storage.ErrMarkerExists
	}
	disk.markers[directory] = id
	for other, inode := range disk.inode {
		if inode == disk.inode[directory] {
			disk.markers[other] = id
		}
	}
	return disk.top(directory), nil
}

func (disk *aliasDisk) SyncMarker(_ context.Context, directory, id string) error {
	if disk.markers[directory] != id {
		return storage.ErrMarkerChanged
	}
	return nil
}

func (disk *aliasDisk) OpenTop(_ context.Context, directory string) (storage.OpenedTop, error) {
	return &aliasOpened{top: disk.top(directory)}, nil
}

func (*aliasDisk) OpenReadTop(context.Context, string) (*os.File, storage.TopMarker, error) {
	return nil, storage.TopMarker{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
}

// aliasOpened is a top of an aliasDisk held open.
type aliasOpened struct {
	top storage.TopMarker
}

func (opened *aliasOpened) Marker() storage.TopMarker {
	return opened.top
}

func (opened *aliasOpened) Close() error {
	return nil
}

// TestASwappedVolumeIsCaughtBeforeAnythingIsPublished checks a Filesystem
// that expects its marker before a read and again before a publish: a
// volume on another device at the second check is not reachable.
func TestASwappedVolumeIsCaughtBeforeAnythingIsPublished(t *testing.T) {
	ctx := context.Background()
	service, disk := markerDiskService(t)
	original, alias := nativeFixturePath(t, "/original"), nativeFixturePath(t, "/alias")
	disk.inode[original], disk.inode[alias] = 7, 7
	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: original, MountOnly: true, WriteMarker: true})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()

	first, err := service.CheckReachable(ctx, id)
	if err != nil || !first.Checked {
		t.Fatalf("first check = (%+v, %v)", first, err)
	}
	if err := service.RecheckReachable(ctx, first); err != nil {
		t.Fatalf("second check on the same volume = %v", err)
	}
	disk.devices[original] = 9
	err = service.RecheckReachable(ctx, first)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeFilesystemNotReachable {
		t.Fatalf("second check on another volume = %v, want FILESYSTEM_NOT_REACHABLE", err)
	}

	delete(disk.markers, original)
	delete(disk.markers, alias)
	_, err = service.CheckReachable(ctx, id)
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeFilesystemNotReachable {
		t.Fatalf("check with the marker gone = %v, want FILESYSTEM_NOT_REACHABLE", err)
	}
}

// markerDiskService is a service over a fresh record and an aliasDisk.
func markerDiskService(t *testing.T) (*storage.Service, *aliasDisk) {
	t.Helper()
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))

	return markerDiskServiceOver(t, store)
}

// markerDiskServiceOver is markerDiskService over repository.
func markerDiskServiceOver(t *testing.T, repository storage.Repository) (*storage.Service, *aliasDisk) {
	t.Helper()
	disk := newAliasDisk()
	service := markerServiceOver(t, repository, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: disk})

	return service, disk
}

// newAliasDisk is an aliasDisk that holds no marker, on which /original and
// /alias are one directory.
func newAliasDisk() *aliasDisk {
	return &aliasDisk{markers: map[string]string{}, inode: map[string]uint64{"/original": 7, "/alias": 7}, devices: map[string]uint64{}, gone: map[string]bool{}}
}

// markerNow is the fixed clock of a marker service whose test does not
// need time to pass.
func markerNow() time.Time {
	return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
}

// markerServiceOver is a service over repository reading machine, with
// aliasInspectorOf as its inspector, the test's own machine's name as its
// host name, and now as its clock.
func markerServiceOver(t *testing.T, repository storage.Repository, now func() time.Time, machine storage.Machine) *storage.Service {
	t.Helper()
	machine.Files = aliasInspectorOf{}
	machine.Hostname = func() (string, error) { return testOwnMachine.Name, nil }
	service := teststorage.New(repository, machine, storage.Readers{}, now, rand.Reader)
	if store, ok := repository.(*storesqlite.Store); ok {
		testStores.Store(service, store)
	}

	return service
}

// localAndShareTops is a mount table whose / is local and whose /share is a
// network mount.
func localAndShareTops(context.Context) ([]mounts.Top, error) {
	return []mounts.Top{{Point: "/", Kind: mounts.KindLocal}, {Point: "/share", Kind: mounts.KindNetwork}}, nil
}

// aliasInspectorOf takes every absolute locator as an existing directory,
// and /original and /alias as one directory, as a bind mount of the one at
// the other makes them.
type aliasInspectorOf struct{}

func (aliasInspectorOf) InspectFilesystem(locator string) (storage.FilesystemRegistration, error) {
	return storage.FilesystemRegistration{DeclaredLocator: locator, CurrentLocator: locator}, nil
}

func (aliasInspectorOf) SameDirectory(registration storage.FilesystemRegistration, locator string) bool {
	pair := map[string]bool{"file:///original": true, "file:///alias": true}
	return pair[registration.CurrentLocator] && pair[locator]
}

func (aliasInspectorOf) LookAtPath(_ context.Context, _, path string) (string, error) {
	return path, nil
}

// TestTheMarkerReportGivesTheCheckOfARead reports each Filesystem of this
// machine that expects a marker as the check before a read judges it,
// leaves one on a network mount unchecked and unopened whatever its letter
// case, and leaves out one that expects no marker and one of another
// machine.
func TestTheMarkerReportGivesTheCheckOfARead(t *testing.T) {
	ctx := context.Background()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(ctx, t, database)
	disk := newAliasDisk()
	service := markerServiceOver(t, store, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: disk, MountTops: nativeFixtureMountTops(t)})
	ids := map[string]string{}
	for _, place := range []string{"/ok", "/missing", "/other", "/gone", "/Share/data"} {
		added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, place), MountOnly: true, WriteMarker: true})
		if err != nil {
			t.Fatal(err)
		}
		ids[place] = added.Resource.ID().String()
	}
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, "/plain"), MountOnly: true}); err != nil {
		t.Fatal(err)
	}
	remote := insertOtherMachineFilesystem(t, database, "lab-data", "lab", nativeFixtureURI(nativeFixturePath(t, "/missing")))
	delete(disk.markers, nativeFixturePath(t, "/missing"))
	disk.markers[nativeFixturePath(t, "/other")] = "fs_04000000000000000000"
	disk.gone[nativeFixturePath(t, "/gone")] = true
	disk.opened = nil

	report, err := service.MachineMarkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, opened := range disk.opened {
		if strings.EqualFold(opened, nativeFixturePath(t, "/share/data")) {
			t.Fatalf("the report opened %s on a network mount", opened)
		}
	}
	if len(report.Unchecked) != 1 || report.Unchecked[0].Filesystem.ID != ids["/Share/data"] || report.Unchecked[0].Kind != mounts.KindNetwork {
		t.Fatalf("unchecked = %+v, want the place on the network mount", report.Unchecked)
	}

	reported := map[string]storage.UnreachableFilesystem{}
	for _, item := range report.NotReachable {
		reported[item.Filesystem.ID] = item
	}
	if len(reported) != 3 {
		t.Fatalf("not reachable = %+v, want /missing, /other and /gone only", report.NotReachable)
	}
	if _, listed := reported[remote.String()]; listed {
		t.Fatal("a Filesystem of another machine is in the report")
	}
	for _, place := range []string{"/missing", "/other", "/gone"} {
		id, err := extid.ParseStorageID(ids[place])
		if err != nil {
			t.Fatal(err)
		}
		_, checkErr := service.CheckReachable(ctx, id)
		var portable *apierr.Error
		if !errors.As(checkErr, &portable) {
			t.Fatalf("check of %s = %v, want not reachable", place, checkErr)
		}
		item := reported[ids[place]]
		if string(item.Reason) != portable.Details()["reason"] {
			t.Fatalf("%s reported %s, the check gives %v", place, item.Reason, portable.Details()["reason"])
		}
		if place == "/other" && (item.MarkerID == nil || *item.MarkerID != "fs_04000000000000000000") {
			t.Fatalf("/other reported %+v, want the marker's ID", item)
		}
	}
}
