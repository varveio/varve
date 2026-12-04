// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/testtemp"
)

// bootAddition adds the Filesystem id at locator with group, its judge
// accepting what is recorded there and answering ownMarker.
func bootAddition(id byte, locator string, group *storage.BootVolumeGroup, ownMarker bool, now time.Time) storage.FilesystemAddition {
	slug := fmt.Sprintf("fs-%d", id)
	record := storage.FilesystemRecord{ID: extid.Payload{id}, Slug: &slug, DeclaredLocator: locator, CurrentLocator: locator, BootVolumeGroup: group, CreatedAt: now, UpdatedAt: now}

	return storage.FilesystemAddition{
		Record: record,
		Own:    testOwnMachine,
		Now:    now,
		Judge: func(*storage.Resource, storage.FilesystemByID) (bool, error) {
			return ownMarker, nil
		},
		Recheck: func(context.Context) error { return nil },
	}
}

func TestABootVolumeGroupIsStoredAndReadBack(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}, {MachinePath: "/usr/local", FilesystemPath: "usr/local"}}}
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)

	added, err := store.AddFilesystem(ctx, bootAddition(1, "file:///System/Volumes/Data", group, false, now))
	if err != nil {
		t.Fatal(err)
	}
	if stored := added.Resource.Filesystem; !reflect.DeepEqual(stored.BootVolumeGroup, group) {
		t.Fatalf("group = %+v, want %+v", stored.BootVolumeGroup, group)
	}

	later := now.Add(time.Hour)
	same, err := store.AddFilesystem(ctx, bootAddition(2, "file:///System/Volumes/Data", group, false, later))
	if err != nil || same.Created || !same.Resource.Filesystem.UpdatedAt.Equal(now) {
		t.Fatalf("an unchanged group = (%+v, %v), want the repeat to write nothing", same, err)
	}
	cleared, err := store.AddFilesystem(ctx, bootAddition(2, "file:///System/Volumes/Data", nil, true, later))
	if err != nil {
		t.Fatal(err)
	}
	if record := cleared.Resource.Filesystem; record.ID != (extid.Payload{1}) || record.BootVolumeGroup != nil || !record.MarkerExpected || !record.UpdatedAt.Equal(later) {
		t.Fatalf("a cleared group = %+v", record)
	}
}

// TestARepeatedAddWritesNothingOnAFilesystemThatMoved moves a Filesystem
// away from a place and adds at that place again: the add finds nothing
// recorded there, and the moved Filesystem keeps what the move wrote.
func TestARepeatedAddWritesNothingOnAFilesystemThatMoved(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	added, err := store.AddFilesystem(ctx, bootAddition(1, "file:///System/Volumes/Data", nil, false, now))
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()
	movedAt := now.Add(time.Minute)
	_, err = store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, movedAt, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.DeclaredLocator = "file:///Volumes/Elsewhere"
		current.Filesystem.CurrentLocator = "file:///Volumes/Elsewhere"
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	repeat := bootAddition(2, "file:///System/Volumes/Data", group, true, now.Add(time.Hour))
	var judged *storage.Resource
	repeat.Judge = func(recorded *storage.Resource, _ storage.FilesystemByID) (bool, error) {
		judged = recorded
		return true, nil
	}
	again, err := store.AddFilesystem(ctx, repeat)
	if err != nil || judged != nil || !again.Created || again.Resource.ID().Payload != (extid.Payload{2}) {
		t.Fatalf("the add at the old place = (%+v, %v), judged %+v, want a new Filesystem", again, err, judged)
	}
	moved, err := store.GetFilesystemByID(ctx, id.Payload)
	if err != nil || moved.BootVolumeGroup != nil || moved.MarkerExpected || !moved.UpdatedAt.Equal(movedAt) {
		t.Fatalf("moved Filesystem = (%+v, %v), want it untouched", moved, err)
	}
}

func TestOneBootVolumeGroupPerMachine(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{}}
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := store.AddFilesystem(ctx, bootAddition(1, "file:///System/Volumes/Data", group, false, now)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.AddFilesystem(ctx, bootAddition(2, "file:///Volumes/Other/System/Volumes/Data", group, false, now)); err == nil {
		t.Fatal("a second group on one machine was stored")
	}
	if _, err := store.GetFilesystemByID(ctx, extid.Payload{2}); !errors.Is(err, storage.ErrFilesystemNotFound) {
		t.Fatalf("the refused Filesystem = %v, want it not stored", err)
	}
}

func TestAPlacementCheckSeesTheOtherFilesystemsAndRefusesTheWrite(t *testing.T) {
	work := testtemp.NewDisk(t)
	srv := testtemp.NewDisk(t)

	store := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := store.AddFilesystem(ctx, bootAddition(1, work.Address.String(), nil, false, now)); err != nil {
		t.Fatal(err)
	}

	refused := errors.New("refused")
	var seen []storage.FilesystemPlace
	addition := bootAddition(2, srv.Address.String(), nil, false, now)
	addition.Check = func(others []storage.FilesystemPlace) error {
		seen = others
		return refused
	}
	_, err := store.AddFilesystem(ctx, addition)
	if !errors.Is(err, refused) || len(seen) != 1 || seen[0].Locator != work.Address.String() {
		t.Fatalf("err = %v, seen %+v, want the check to see %q and refuse", err, seen, work.Address.String())
	}
	if _, err := store.GetFilesystemByID(ctx, extid.Payload{2}); !errors.Is(err, storage.ErrFilesystemNotFound) {
		t.Fatalf("the refused Filesystem = %v, want it not stored", err)
	}
}

// TestAFirstAddRefusedAfterItsInsertLeavesNothing fails the add's folder
// registration, after the machine, the Filesystem and its root are written:
// the add answers the failure and the record holds none of them.
func TestAFirstAddRefusedAfterItsInsertLeavesNothing(t *testing.T) {
	locator := testtemp.NewDisk(t).Address
	store := testStore(t)
	ctx := context.Background()
	injectInsertFailure(t, store, "runs/boom")
	addition := bootAddition(1, locator.String(), nil, false, time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC))
	addition.Folder = "runs/boom"

	_, err := store.AddFilesystem(ctx, addition)
	if !isConstraint(err) || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if _, err := store.GetFilesystemByID(ctx, extid.Payload{1}); !errors.Is(err, storage.ErrFilesystemNotFound) {
		t.Fatalf("the refused Filesystem = %v, want it not stored", err)
	}
	if machine, err := store.GetRecordMachine(ctx); machine != nil || err != nil {
		t.Fatalf("record machine = (%+v, %v), want none", machine, err)
	}
}

func TestAStoredGroupWithoutItsShapeIsRefused(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	id := testFilesystem(t, store)
	for _, value := range []string{`{"root":"/x","firmlinks":[]}`, `{"root":"/"}`, `{"root":"/","firmlinks":[{"machine_path":"/","filesystem_path":"a"}]}`, `{"root":"/","firmlinks":[{"machine_path":"/b","filesystem_path":"b"},{"machine_path":"/a","filesystem_path":"a"}]}`} {
		if _, err := store.db.Exec(`UPDATE storage_resources SET boot_volume_group = ? WHERE storage_id = ?`, value, id.Payload[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetFilesystemByID(ctx, id.Payload); err == nil {
			t.Errorf("%s was read", value)
		}
	}
}
