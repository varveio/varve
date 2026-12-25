// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// writingDisk is an aliasDisk whose marker creation and sync can fail,
// whose creation can let another writer go first, and on which a
// directory can stop being the top of a mount.
type writingDisk struct {
	*aliasDisk
	// createFail, when set, is what CreateMarker answers, creating nothing.
	createFail error
	// beforeCreate, when set, runs as CreateMarker starts.
	beforeCreate func(directory string)
	// syncFail, when set, is what SyncMarker answers.
	syncFail error
	// creates lists every directory CreateMarker was asked for.
	creates []string
	// synced lists every directory SyncMarker was asked for.
	synced []string
	// inside lists directories that are inside a mount, not its top.
	inside map[string]bool
}

func (disk *writingDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	top, err := disk.aliasDisk.ReadTop(ctx, directory)
	if disk.inside[directory] {
		top.Location = mounts.Location{Point: filepath.Dir(directory), Path: filepath.Base(directory)}
	}
	return top, err
}

func (disk *writingDisk) CreateMarker(ctx context.Context, directory, mount, id string) (storage.TopMarker, error) {
	disk.creates = append(disk.creates, directory)
	if disk.beforeCreate != nil {
		disk.beforeCreate(directory)
	}
	if disk.createFail != nil {
		return disk.top(directory), disk.createFail
	}
	return disk.aliasDisk.CreateMarker(ctx, directory, mount, id)
}

func (disk *writingDisk) SyncMarker(ctx context.Context, directory, id string) error {
	disk.synced = append(disk.synced, directory)
	if disk.syncFail != nil {
		return disk.syncFail
	}
	return disk.aliasDisk.SyncMarker(ctx, directory, id)
}

// markerWriteFixture is a service over a fresh record and a writingDisk,
// with the Filesystem work added at /one, requiring no marker, and the
// Filesystem other at /two.
type markerWriteFixture struct {
	service  *storage.Service
	store    *storesqlite.Store
	database string
	disk     *writingDisk
	one, two string
	work     extid.StorageID
	other    extid.StorageID
}

func newMarkerWriteFixture(t *testing.T) markerWriteFixture {
	t.Helper()
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(ctx, t, database)
	disk := &writingDisk{aliasDisk: newAliasDisk(), inside: map[string]bool{}}
	// A clock a second later at each reading, so that a write moves
	// updated_at.
	var ticks atomic.Int64
	now := func() time.Time {
		return markerNow().Add(time.Duration(ticks.Add(1)) * time.Second)
	}
	service := markerServiceOver(t, store, now, storage.Machine{Locate: everyFolderIsATop, Markers: disk})
	fixture := markerWriteFixture{service: service, store: store, database: database, disk: disk,
		one: nativeFixturePath(t, "/one"), two: nativeFixturePath(t, "/two")}
	disk.inode[fixture.one], disk.inode[fixture.two] = 1, 2

	for _, add := range []struct {
		slug, folder string
		id           *extid.StorageID
	}{{"work", fixture.one, &fixture.work}, {"other", fixture.two, &fixture.other}} {
		added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: add.folder, MountOnly: true, Slug: &add.slug})
		if err != nil {
			t.Fatal(err)
		}
		*add.id = added.Resource.ID()
	}
	return fixture
}

// write is WriteStorageMarker of work.
func (fixture markerWriteFixture) write(t *testing.T, force bool) (storage.Resource, storage.MarkerWrite, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return fixture.service.WriteStorageMarker(ctx, storage.StorageRef{ID: &fixture.work}, force)
}

// machineOf is the ID of the machine the Filesystem id is recorded on.
func (fixture markerWriteFixture) machineOf(t *testing.T, id extid.StorageID) string {
	t.Helper()
	resource, err := fixture.store.GetResource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return extid.NewMachineID(resource.Filesystem.Machine.ID).String()
}

// stored is work as the record holds it.
func (fixture markerWriteFixture) stored(t *testing.T) storage.FilesystemRecord {
	t.Helper()
	resource, err := fixture.store.GetResource(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	return *resource.Filesystem
}

// TestWriteStorageMarker writes a Filesystem's marker at its place, finds
// its own there, and refuses in the order WriteStorageMarker gives.
func TestWriteStorageMarker(t *testing.T) {
	const unknown = "fs_d6jc2s8fctc5g3p2m7g0"
	notWritable := func(fixture markerWriteFixture) map[string]any {
		return map[string]any{"reason": "not_writable", "marker_path": filepath.Join(fixture.one, storage.MarkerFileName), "marker_id": nil, "found_path": fixture.one}
	}
	for _, test := range []struct {
		name string
		// arrange readies the disk and the record before the write.
		arrange func(t *testing.T, fixture markerWriteFixture)
		force   bool
		// outcome is the write's outcome when it succeeds.
		outcome storage.MarkerWriteOutcome
		code    apierr.Code
		details func(t *testing.T, fixture markerWriteFixture) map[string]any
		// marker is what the top of work's place holds after the write.
		marker string
	}{
		{name: "WritesWhereThereIsNone", outcome: storage.MarkerWritten, marker: "work"},
		{name: "FindsItsOwn", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.markers[fixture.one] = fixture.work.String()
		}, outcome: storage.MarkerPresent, marker: "work"},
		{name: "ACreateThatFails", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.createFail = syscall.EACCES
		}, code: apierr.CodeMarkerConflict, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return notWritable(fixture)
		}},
		{name: "ItsOwnThatCannotBeSynced", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.markers[fixture.one] = fixture.work.String()
			fixture.disk.syncFail = syscall.EIO
		}, code: apierr.CodeMarkerConflict, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return notWritable(fixture)
		}, marker: "work"},
		{name: "ItsOwnPublishedFirstAndUnsynced", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.beforeCreate = func(directory string) { fixture.disk.markers[directory] = fixture.work.String() }
			fixture.disk.syncFail = syscall.EIO
		}, code: apierr.CodeMarkerConflict, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return notWritable(fixture)
		}, marker: "work"},
		{name: "AnotherRecordedFilesystemsPublishedFirst", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.beforeCreate = func(directory string) { fixture.disk.markers[directory] = fixture.other.String() }
		}, code: apierr.CodeMarkerConflict, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return map[string]any{"reason": "recorded_elsewhere", "marker_path": filepath.Join(fixture.one, storage.MarkerFileName),
				"marker_id": fixture.other.String(), "found_path": fixture.one, "storage_id": fixture.other.String(), "slug": "other",
				"machine_id": fixture.machineOf(t, fixture.other), "recorded_path": fixture.two}
		}, marker: "other"},
		{name: "RequiredAndMissing", arrange: func(t *testing.T, fixture markerWriteFixture) {
			requireMarker(t, fixture)
		}, code: apierr.CodeStorageUnreachable, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return map[string]any{"storage_id": fixture.work.String(), "reason": "marker_missing"}
		}},
		{name: "RequiredAndMissingForced", arrange: func(t *testing.T, fixture markerWriteFixture) {
			requireMarker(t, fixture)
		}, force: true, outcome: storage.MarkerWritten, marker: "work"},
		{name: "ForcedNeverReplacesAMarker", arrange: func(t *testing.T, fixture markerWriteFixture) {
			requireMarker(t, fixture)
			fixture.disk.markers[fixture.one] = unknown
		}, force: true, code: apierr.CodeMarkerConflict, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return map[string]any{"reason": "unknown_id", "marker_path": filepath.Join(fixture.one, storage.MarkerFileName), "marker_id": unknown, "found_path": fixture.one}
		}, marker: unknown},
		{name: "NotAMount", arrange: func(t *testing.T, fixture markerWriteFixture) {
			fixture.disk.inside[fixture.one] = true
		}, code: apierr.CodeStorageUnreachable, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return map[string]any{"storage_id": fixture.work.String(), "reason": "not_a_mount"}
		}},
		{name: "OnAnotherMachine", arrange: func(t *testing.T, fixture markerWriteFixture) {
			moveToMachine(t, fixture.database, fixture.work.Payload, "rig")
		}, force: true, code: apierr.CodeOnOtherMachine, details: func(t *testing.T, fixture markerWriteFixture) map[string]any {
			return map[string]any{"machine_id": fixture.machineOf(t, fixture.work), "storage_id": fixture.work.String()}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newMarkerWriteFixture(t)
			if test.arrange != nil {
				test.arrange(t, fixture)
			}
			before := fixture.stored(t)
			fixture.disk.opened = nil

			resource, write, err := fixture.write(t, test.force)
			if test.details != nil {
				wantRefusal(t, "a marker write", err, test.code, test.details(t, fixture))
				if after := fixture.stored(t); !reflect.DeepEqual(after, before) {
					t.Errorf("a refused write left %+v, want the Filesystem as it was, %+v", after, before)
				}
			} else {
				want := storage.MarkerWrite{Path: filepath.Join(fixture.one, storage.MarkerFileName), Outcome: test.outcome}
				if err != nil || !reflect.DeepEqual(write, want) {
					t.Fatalf("write = %+v, %v, want %+v", write, err, want)
				}
				if after := fixture.stored(t); !resource.Filesystem.MarkerExpected || !after.MarkerExpected {
					t.Errorf("a Filesystem whose marker is %s does not require it", test.outcome)
				}
			}

			names := map[string]string{"": "", fixture.work.String(): "work", fixture.other.String(): "other", unknown: unknown}
			if got := names[fixture.disk.markers[fixture.one]]; got != test.marker {
				t.Errorf("marker at its place names %q, want %q", got, test.marker)
			}
			if test.code == apierr.CodeOnOtherMachine && len(fixture.disk.opened) != 0 {
				t.Errorf("the disk was read for a Filesystem of another machine: %q", fixture.disk.opened)
			}
		})
	}
}

// requireMarker writes work's marker and removes it again, leaving a
// Filesystem that requires a marker its place does not hold.
func requireMarker(t *testing.T, fixture markerWriteFixture) {
	t.Helper()
	if _, _, err := fixture.write(t, false); err != nil {
		t.Fatal(err)
	}
	delete(fixture.disk.markers, fixture.one)
}

// TestAWrittenMarkerIsRepeatedAsPresent writes a Filesystem's marker and
// writes it again: the second answers it present and leaves the Filesystem
// as the first recorded it.
func TestAWrittenMarkerIsRepeatedAsPresent(t *testing.T) {
	fixture := newMarkerWriteFixture(t)
	written, _, err := fixture.write(t, false)
	if err != nil {
		t.Fatal(err)
	}
	again, write, err := fixture.write(t, false)
	if err != nil || write.Outcome != storage.MarkerPresent {
		t.Fatalf("again = %+v, %v, want present", write, err)
	}
	if !reflect.DeepEqual(again, written) {
		t.Errorf("again = %+v, want %+v", again.Filesystem, written.Filesystem)
	}
}

// TestWriteStorageMarkerOfABucket refuses a Bucket, which has no marker,
// before any disk is read.
func TestWriteStorageMarkerOfABucket(t *testing.T) {
	fixture := newMarkerWriteFixture(t)
	bucket, _, err := fixture.service.AddBucket(t.Context(), storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Options: map[string]string{"region": "eu-west-1"}})
	if err != nil {
		t.Fatal(err)
	}
	id := bucket.ID()
	fixture.disk.opened = nil

	_, _, err = fixture.service.WriteStorageMarker(t.Context(), storage.StorageRef{ID: &id}, true)
	wantRefusal(t, "a Bucket's marker write", err, apierr.CodeInvalidRequest, map[string]any{})
	if len(fixture.disk.opened) != 0 {
		t.Errorf("the disk was read for a Bucket: %q", fixture.disk.opened)
	}
}
