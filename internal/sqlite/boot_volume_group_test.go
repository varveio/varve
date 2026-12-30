// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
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

// The schema refuses a group without its members, and the code one with a
// firmlink that is none.
func TestAStoredGroupWithoutItsShapeIsRefused(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	id := testFilesystem(t, store)
	for _, value := range []string{`{"root":"/","firmlinks":[{"machine_path":"/","filesystem_path":"a"}]}`, `{"root":"/","firmlinks":[{"machine_path":"/b","filesystem_path":"b"},{"machine_path":"/a","filesystem_path":"a"}]}`} {
		if _, err := store.db.Exec(`UPDATE storages SET boot_volume_group = ? WHERE storage_id = ?`, value, id.Payload[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetFilesystemByID(ctx, id.Payload); err == nil {
			t.Errorf("%s was read", value)
		}
	}
}
